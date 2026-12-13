package parser

import (
	"context"
	"fmt"
	"os"
)

// Limit names. Each is the dotted key of the matching field in the
// reconify.yaml `limits` block and the value of LimitError.Limit.
const (
	LimitMaxInputBytes     = "max_input_bytes"
	LimitMaxRows           = "max_rows"
	LimitMaxColumns        = "max_columns"
	LimitMaxCellBytes      = "max_cell_bytes"
	LimitMaxRowBytes       = "max_row_bytes"
	LimitXLSXMaxUnzipBytes = "xlsx.max_unzip_bytes"
	LimitXLSXMaxXMLBytes   = "xlsx.max_xml_bytes"
	LimitXLSXMaxSheets     = "xlsx.max_sheets"
)

// InputLimits bounds the work a single input file can cause before any
// reconciliation logic runs. A zero field means "no limit", so the zero value
// preserves the historical unbounded behaviour.
//
//   - MaxInputBytes: on-disk size of the file, checked before parsing.
//   - MaxRows: data rows (the header row is not counted); for bank
//     statements, entries.
//   - MaxColumns: header columns, fields in any CSV record, keys in any JSON
//     row object, and cells in any XLSX row.
//   - MaxCellBytes: decoded size of any one CSV field, JSON string or scalar
//     value, or XLSX cell; for bank statements, any run of text or one tag as
//     written in the file, and any statement field.
//   - MaxRowBytes: size of one CSV record (including quoted line breaks), one
//     raw JSON row object, or the cells of one XLSX row; for bank statements,
//     one entry as written in the file.
//   - XLSXMaxUnzipBytes: total uncompressed size of an XLSX/XLSM archive.
//   - XLSXMaxXMLBytes: largest worksheet or shared-strings part held in memory;
//     larger parts are extracted to a temporary file instead. It must not
//     exceed XLSXMaxUnzipBytes.
//   - XLSXMaxSheets: worksheets in an XLSX/XLSM workbook.
type InputLimits struct {
	MaxInputBytes     int64
	MaxRows           int64
	MaxColumns        int64
	MaxCellBytes      int64
	MaxRowBytes       int64
	XLSXMaxUnzipBytes int64
	XLSXMaxXMLBytes   int64
	XLSXMaxSheets     int64
}

// IsZero reports whether no limit is set.
func (l InputLimits) IsZero() bool { return l == InputLimits{} }

// streaming reports whether any limit needs a byte-level guard on CSV or JSON
// input. When none is set the parsers keep their original, unguarded path.
func (l InputLimits) streaming() bool {
	return l.MaxRows > 0 || l.MaxColumns > 0 || l.MaxCellBytes > 0 || l.MaxRowBytes > 0
}

type limitsKey struct{}

// WithLimits returns a context whose parser calls enforce limits. Limits travel
// on the context so every reader of a source file (parsing, profiling,
// inference, sample checks, partition staging) applies the same bounds
// without each call site threading them through.
func WithLimits(ctx context.Context, limits InputLimits) context.Context {
	return context.WithValue(ctx, limitsKey{}, limits)
}

// LimitsFromContext returns the limits carried by ctx, or the zero value.
func LimitsFromContext(ctx context.Context) InputLimits {
	if ctx == nil {
		return InputLimits{}
	}
	limits, _ := ctx.Value(limitsKey{}).(InputLimits)
	return limits
}

// LimitError reports that an input file exceeded a configured limit. Reading
// stops at the first breach, so for streaming limits Value is the first value
// observed above Max rather than the file's total.
type LimitError struct {
	// Limit is the config key of the breached limit, e.g. "max_rows".
	Limit string
	// Value is the observed value that exceeded Max.
	Value int64
	// Max is the configured limit.
	Max int64
	// Source is the configured source name, or "" when the file was read
	// without a source mapping (inspect, config infer).
	Source string
	// File is the input path.
	File string
	// Row is the 1-based data row where the breach was detected, or 0 when the
	// limit is not tied to a row.
	Row int64
}

func (e *LimitError) Error() string {
	where := e.File
	if e.Source != "" {
		where = fmt.Sprintf("%s: source %q", e.File, e.Source)
	}
	if e.Row > 0 {
		where = fmt.Sprintf("%s: row %d", where, e.Row)
	}
	return fmt.Sprintf("%s: input limit %s exceeded: %d > %d", where, e.Limit, e.Value, e.Max)
}

// checkInputSize enforces MaxInputBytes before a parser opens the file.
func checkInputSize(limits InputLimits, sourceName, filePath string) error {
	if limits.MaxInputBytes <= 0 {
		return nil
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("open %q: %w", filePath, err)
	}
	if info.Size() > limits.MaxInputBytes {
		return &LimitError{Limit: LimitMaxInputBytes, Value: info.Size(), Max: limits.MaxInputBytes, Source: sourceName, File: filePath}
	}
	return nil
}

// checkRecord enforces column and cell limits on one decoded row. It backs up
// the streaming guards (which bound memory) with an exact post-decode check,
// and is the only cell check for XLSX, whose rows excelize decodes itself.
func checkRecord(limits InputLimits, sourceName, filePath string, row int64, record []string) error {
	if limits.MaxColumns > 0 && int64(len(record)) > limits.MaxColumns {
		return &LimitError{Limit: LimitMaxColumns, Value: int64(len(record)), Max: limits.MaxColumns, Source: sourceName, File: filePath, Row: row}
	}
	if limits.MaxCellBytes <= 0 && limits.MaxRowBytes <= 0 {
		return nil
	}
	var total int64
	for _, cell := range record {
		size := int64(len(cell))
		if limits.MaxCellBytes > 0 && size > limits.MaxCellBytes {
			return &LimitError{Limit: LimitMaxCellBytes, Value: size, Max: limits.MaxCellBytes, Source: sourceName, File: filePath, Row: row}
		}
		total += size
	}
	if limits.MaxRowBytes > 0 && total > limits.MaxRowBytes {
		return &LimitError{Limit: LimitMaxRowBytes, Value: total, Max: limits.MaxRowBytes, Source: sourceName, File: filePath, Row: row}
	}
	return nil
}

// checkRowCount enforces MaxRows for a 1-based data row number.
func checkRowCount(limits InputLimits, sourceName, filePath string, row int64) error {
	if limits.MaxRows > 0 && row > limits.MaxRows {
		return &LimitError{Limit: LimitMaxRows, Value: row, Max: limits.MaxRows, Source: sourceName, File: filePath, Row: row}
	}
	return nil
}
