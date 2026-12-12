package parser

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
)

// openJSONInput opens a JSON or NDJSON source with MaxInputBytes checked and,
// when streaming limits are set, a jsonGuard between the file and the decoder.
// The returned guard is nil when no streaming limit applies.
func openJSONInput(ctx context.Context, sourceName, filePath string) (*os.File, *bufio.Reader, *jsonGuard, error) {
	limits := LimitsFromContext(ctx)
	if err := checkInputSize(limits, sourceName, filePath); err != nil {
		return nil, nil, nil, err
	}
	f, err := os.Open(filePath) // #nosec G304 -- parser input paths are explicit CLI/config/user-selected files.
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open %q: %w", filePath, err)
	}
	if !limits.streaming() {
		return f, bufio.NewReaderSize(f, 1<<20), nil, nil
	}
	guard := &jsonGuard{r: f, limits: limits, source: sourceName, file: filePath}
	return f, bufio.NewReaderSize(guard, 1<<20), guard, nil
}

// preferLimit returns the guard's limit error when one was recorded, because
// encoding/json reports a reader error mid-value as a syntax error.
func (g *jsonGuard) preferLimit(err error) error {
	if g != nil && g.err != nil && err != nil {
		return g.err
	}
	return err
}

// checkJSONRow applies the exact row, column, and cell checks to one decoded
// object. The guard has already bounded memory; this catches nested values
// whose re-encoded form exceeds MaxCellBytes.
func checkJSONRow(limits InputLimits, sourceName, filePath string, row int64, values map[string]string) error {
	if !limits.streaming() {
		return nil
	}
	if err := checkRowCount(limits, sourceName, filePath, row); err != nil {
		return err
	}
	record := make([]string, 0, len(values))
	for _, v := range values {
		record = append(record, v)
	}
	return checkRecord(limits, sourceName, filePath, row, record)
}

// jsonGuard is a minimal JSON lexer over the raw byte stream. It does not
// validate syntax (encoding/json does that); it tracks just enough structure
// to stop reading when a row count, key count, string or scalar length, or row
// object size exceeds its limit, before the decoder buffers the whole value.
//
// Rows are values at depth 1 of a top-level array, or top-level values for
// NDJSON. String lengths count each escape sequence as one byte, so the
// streaming bound is approximate; checkJSONRow applies the exact bound.
type jsonGuard struct {
	r      io.Reader
	limits InputLimits
	source string
	file   string

	started  bool
	rowDepth int
	depth    int
	inString bool
	escape   bool
	inScalar bool
	run      int64
	inRow    bool
	rowBytes int64
	keys     int64
	rows     int64
	err      error
}

func (g *jsonGuard) Read(p []byte) (int, error) {
	if g.err != nil {
		return 0, g.err
	}
	n, err := g.r.Read(p)
	for i := 0; i < n; i++ {
		if g.err = g.step(p[i]); g.err != nil {
			return i, g.err
		}
	}
	return n, err
}

func (g *jsonGuard) breach(limit string, value, maxValue int64) error {
	return &LimitError{Limit: limit, Value: value, Max: maxValue, Source: g.source, File: g.file, Row: g.rows}
}

func (g *jsonGuard) step(b byte) error {
	if g.inRow {
		g.rowBytes++
		if g.limits.MaxRowBytes > 0 && g.rowBytes > g.limits.MaxRowBytes {
			return g.breach(LimitMaxRowBytes, g.rowBytes, g.limits.MaxRowBytes)
		}
	}

	if g.inString {
		switch {
		case g.escape:
			g.escape = false
			return g.addRunByte()
		case b == '\\':
			g.escape = true
			return nil
		case b == '"':
			g.inString = false
			return nil
		default:
			return g.addRunByte()
		}
	}

	switch b {
	case ' ', '\t', '\n', '\r':
		g.inScalar = false
		return nil
	}
	if !g.started {
		g.started = true
		if b == '[' {
			g.rowDepth = 1
		}
	}

	switch b {
	case '{', '[':
		g.inScalar = false
		if g.depth == g.rowDepth {
			if err := g.startRow(b == '{'); err != nil {
				return err
			}
		}
		g.depth++
	case '}', ']':
		g.inScalar = false
		g.depth--
		if g.inRow && g.depth == g.rowDepth {
			g.inRow = false
		}
	case ',':
		g.inScalar = false
	case ':':
		g.inScalar = false
		if g.inRow && g.depth == g.rowDepth+1 {
			g.keys++
			if g.limits.MaxColumns > 0 && g.keys > g.limits.MaxColumns {
				return g.breach(LimitMaxColumns, g.keys, g.limits.MaxColumns)
			}
		}
	case '"':
		g.inScalar = false
		if g.depth == g.rowDepth {
			if err := g.startRow(false); err != nil {
				return err
			}
		}
		g.inString = true
		g.run = 0
	default:
		if !g.inScalar {
			g.inScalar = true
			g.run = 0
			if g.depth == g.rowDepth {
				if err := g.startRow(false); err != nil {
					return err
				}
			}
		}
		return g.addRunByte()
	}
	return nil
}

// startRow records a new row value. Only object rows are size-tracked; other
// row values are rejected by the parser.
func (g *jsonGuard) startRow(object bool) error {
	g.rows++
	if g.limits.MaxRows > 0 && g.rows > g.limits.MaxRows {
		return g.breach(LimitMaxRows, g.rows, g.limits.MaxRows)
	}
	g.keys = 0
	g.inRow = object
	g.rowBytes = 1
	return nil
}

func (g *jsonGuard) addRunByte() error {
	g.run++
	if g.limits.MaxCellBytes > 0 && g.run > g.limits.MaxCellBytes {
		return g.breach(LimitMaxCellBytes, g.run, g.limits.MaxCellBytes)
	}
	return nil
}
