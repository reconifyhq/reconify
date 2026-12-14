package parser

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/reconifyhq/reconify/config"
)

// CSVInput reads records from a delimited source file with the context's
// InputLimits applied. Callers outside the parser that read a source CSV
// directly (partition staging, resource estimation) use it so they cannot
// bypass the limits the parser enforces.
type CSVInput struct {
	reader *csv.Reader
	file   *os.File
	guard  *csvGuard
	// skipped is the number of lines above the header (parser.header_row
	// minus one). They are discarded before the reader sees any byte, so
	// Line adds them back.
	skipped int
}

// OpenCSV opens a comma-separated filePath for record-by-record reading.
// sourceName may be empty when the file is read without a source mapping.
// MaxInputBytes is checked before the file is opened; row, column, cell, and
// record limits are enforced while bytes are read, before encoding/csv
// buffers an oversized record.
//
// TrimLeadingSpace defaults to true, matching the parser.
func OpenCSV(ctx context.Context, sourceName, filePath string) (*CSVInput, error) {
	return OpenDelimited(ctx, sourceName, filePath, ',')
}

// OpenDelimited is OpenCSV for a file separated by delim, one of ',', ';',
// '\t', or '|'. TrimLeadingSpace defaults to true except for tab, where
// encoding/csv would treat empty fields as leading space and drop them.
func OpenDelimited(ctx context.Context, sourceName, filePath string, delim rune) (*CSVInput, error) {
	return OpenDelimitedAt(ctx, sourceName, filePath, delim, 1)
}

// OpenSource opens the delimited source file the way the parser reads it:
// with cfg's delimiter (see ResolveDelimiter) and header row.
func OpenSource(ctx context.Context, sourceName, filePath string, cfg config.ParserCfg) (*CSVInput, error) {
	delim, err := ResolveDelimiter(filePath, cfg)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filePath, err)
	}
	return OpenDelimitedAt(ctx, sourceName, filePath, delim, cfg.ResolvedHeaderRow())
}

// OpenDelimitedAt is OpenDelimited for a file whose header is on line
// headerRow (1-based). The lines above it are discarded as raw text, before
// encoding/csv or the limit guard sees them, so a title line with a stray
// quote or a different number of fields cannot fail the read. A discarded
// line longer than MaxRowBytes is still a limit breach. The first Read
// returns the header; Line keeps reporting physical lines.
func OpenDelimitedAt(ctx context.Context, sourceName, filePath string, delim rune, headerRow int) (*CSVInput, error) {
	if !supportedDelimiter(delim) {
		return nil, fmt.Errorf("unsupported delimiter %q", string(delim))
	}
	limits := LimitsFromContext(ctx)
	if err := checkInputSize(limits, sourceName, filePath); err != nil {
		return nil, err
	}
	f, err := os.Open(filePath) // #nosec G304 -- parser input paths are explicit CLI/config/user-selected files.
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", filePath, err)
	}
	trim := trimLeadingSpace(delim)
	in := &CSVInput{file: f}
	var src io.Reader = f
	if headerRow > 1 {
		br := bufio.NewReaderSize(f, 64<<10)
		if err := skipLines(br, headerRow-1, limits, sourceName, filePath); err != nil {
			_ = f.Close()
			return nil, err
		}
		in.skipped = headerRow - 1
		src = br
	}
	if limits.streaming() {
		in.guard = &csvGuard{r: src, limits: limits, source: sourceName, file: filePath, delim: byte(delim), trim: trim} // #nosec G115 -- supportedDelimiter admits only ASCII delimiters.
		src = in.guard
	}
	// encoding/csv uses a *bufio.Reader of at least 4 KiB as-is, so the guard
	// sees each byte once, as the buffer is filled.
	in.reader = csv.NewReader(bufio.NewReaderSize(src, 1<<20))
	in.reader.Comma = delim
	in.reader.TrimLeadingSpace = trim
	return in, nil
}

func supportedDelimiter(delim rune) bool {
	for _, candidate := range delimiterCandidates {
		if delim == candidate {
			return true
		}
	}
	return false
}

// SetTrimLeadingSpace overrides the reader's TrimLeadingSpace setting.
func (in *CSVInput) SetTrimLeadingSpace(trim bool) {
	in.reader.TrimLeadingSpace = trim
	if in.guard != nil {
		in.guard.trim = trim
	}
}

// Read returns the next record. The first call returns the header. A limit
// breach is returned as *LimitError even when encoding/csv would otherwise
// report the truncated record as a parse error.
func (in *CSVInput) Read() ([]string, error) {
	record, err := in.reader.Read()
	if err != nil {
		if in.guard != nil && in.guard.err != nil {
			return nil, in.guard.err
		}
		return nil, err
	}
	// The guard counts rows, fields, and decoded field bytes exactly, so no
	// post-decode check is needed here.
	return record, nil
}

// Line returns the 1-based line where the record last returned by Read
// starts. Quoted fields spanning lines and skipped blank lines make it
// differ from the record's position.
func (in *CSVInput) Line() int {
	line, _ := in.reader.FieldPos(0)
	return line + in.skipped
}

// skipLines discards n lines of br. A file shorter than n lines is left at
// EOF, so the header read that follows reports it.
func skipLines(br *bufio.Reader, n int, limits InputLimits, sourceName, filePath string) error {
	for line := 1; line <= n; line++ {
		var size int64
		for {
			chunk, err := br.ReadSlice('\n')
			size += int64(len(chunk))
			if limits.MaxRowBytes > 0 && size > limits.MaxRowBytes {
				return &LimitError{Limit: LimitMaxRowBytes, Value: size, Max: limits.MaxRowBytes, Source: sourceName, File: filePath}
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("read %q: %w", filePath, err)
			}
			break
		}
	}
	return nil
}

// Close closes the underlying file.
func (in *CSVInput) Close() error { return in.file.Close() }

// IsLimitError reports whether err is, or wraps, a *LimitError.
func IsLimitError(err error) bool {
	var limitErr *LimitError
	return errors.As(err, &limitErr)
}

const (
	csvFieldStart = iota
	csvUnquoted
	csvQuoted
	csvQuoteInQuoted
)

// csvGuard tracks RFC 4180 record structure on the raw byte stream so a limit
// breach stops reading before encoding/csv accumulates the offending record
// in memory. It counts decoded field bytes (an escaped "" counts once), fields
// per record, raw record bytes, and records. Fields are separated by delim.
// When trim is set, leading spaces before a field are not counted because the
// reader trims them.
type csvGuard struct {
	r      io.Reader
	limits InputLimits
	source string
	file   string
	delim  byte
	trim   bool

	inRecord bool
	state    int
	records  int64
	fields   int64
	cell     int64
	rowBytes int64
	err      error
}

func (g *csvGuard) Read(p []byte) (int, error) {
	if g.err != nil {
		return 0, g.err
	}
	n, err := g.r.Read(p)
	for i := 0; i < n; i++ {
		// Fast path: an ordinary byte inside an unquoted field that stays
		// within both byte limits. Everything else goes through step.
		if b := p[i]; g.inRecord && g.state == csvUnquoted && b != g.delim && b != '\n' && b != '\r' &&
			(g.limits.MaxRowBytes == 0 || g.rowBytes < g.limits.MaxRowBytes) &&
			(g.limits.MaxCellBytes == 0 || g.cell < g.limits.MaxCellBytes) {
			g.rowBytes++
			g.cell++
			continue
		}
		if g.err = g.step(p[i]); g.err != nil {
			return i, g.err
		}
	}
	return n, err
}

func (g *csvGuard) row() int64 { return g.records - 1 }

func (g *csvGuard) breach(limit string, value, maxValue int64) error {
	return &LimitError{Limit: limit, Value: value, Max: maxValue, Source: g.source, File: g.file, Row: g.row()}
}

func (g *csvGuard) step(b byte) error {
	if !g.inRecord {
		if b == '\n' || b == '\r' {
			return nil // encoding/csv skips empty lines
		}
		g.inRecord = true
		g.records++
		g.fields = 1
		g.cell = 0
		g.rowBytes = 0
		g.state = csvFieldStart
		if g.limits.MaxRows > 0 && g.row() > g.limits.MaxRows {
			return g.breach(LimitMaxRows, g.row(), g.limits.MaxRows)
		}
	}

	if b != '\n' || g.state == csvQuoted {
		g.rowBytes++
		if g.limits.MaxRowBytes > 0 && g.rowBytes > g.limits.MaxRowBytes {
			return g.breach(LimitMaxRowBytes, g.rowBytes, g.limits.MaxRowBytes)
		}
	}

	switch g.state {
	case csvFieldStart:
		// The delimiter is tested before whitespace: it may be a tab.
		switch {
		case b == '"':
			g.state = csvQuoted
		case b == g.delim:
			return g.nextField()
		case b == '\n':
			g.inRecord = false
		case b == '\r', g.trim && (b == ' ' || b == '\t'):
		default:
			g.state = csvUnquoted
			return g.addCellByte()
		}
	case csvUnquoted:
		switch b {
		case g.delim:
			return g.nextField()
		case '\n':
			g.inRecord = false
		case '\r':
		default:
			return g.addCellByte()
		}
	case csvQuoted:
		if b == '"' {
			g.state = csvQuoteInQuoted
			return nil
		}
		return g.addCellByte()
	case csvQuoteInQuoted:
		switch b {
		case '"':
			g.state = csvQuoted
			return g.addCellByte()
		case g.delim:
			return g.nextField()
		case '\n':
			g.inRecord = false
		case '\r':
		default:
			// Malformed; encoding/csv reports it. Keep counting so the field
			// stays bounded until then.
			g.state = csvUnquoted
			return g.addCellByte()
		}
	}
	return nil
}

func (g *csvGuard) nextField() error {
	g.fields++
	g.cell = 0
	g.state = csvFieldStart
	if g.limits.MaxColumns > 0 && g.fields > g.limits.MaxColumns {
		return g.breach(LimitMaxColumns, g.fields, g.limits.MaxColumns)
	}
	return nil
}

func (g *csvGuard) addCellByte() error {
	g.cell++
	if g.limits.MaxCellBytes > 0 && g.cell > g.limits.MaxCellBytes {
		return g.breach(LimitMaxCellBytes, g.cell, g.limits.MaxCellBytes)
	}
	return nil
}
