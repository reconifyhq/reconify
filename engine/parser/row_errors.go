//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"errors"
	"fmt"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// RowError reports one data row whose configured date, amount, or financial
// column could not be parsed. It is an input problem, not an engine fault:
// the CLI maps it to the ROW_PARSE_ERROR diagnostic, and a source with
// parser.on_row_error: skip leaves the row out instead of failing.
type RowError struct {
	// Source is the configured source name.
	Source string
	// File is the input path as opened.
	File string
	// Row is the 1-based physical row (the header is row 1); for JSON inputs
	// it is the 1-based object number.
	Row int
	// Sheet is the XLSX worksheet; empty for other formats.
	Sheet string
	// Column is the configured column that failed. A split amount names both
	// columns as "debit_col,credit_col".
	Column string
	// Value is the raw cell value.
	Value string
	// Reason describes the failure, for example `amount column "Amount" is empty`.
	Reason string
	// Err is the underlying parse error, if any.
	Err error
}

func (e *RowError) Error() string {
	return fmt.Sprintf("%s: row %d: source %q: %s", e.File, e.Row, e.Source, e.Reason)
}

func (e *RowError) Unwrap() error { return e.Err }

// rowSkips applies a source's on_row_error policy during one read of one
// file and keeps what was skipped for RecordInputStats.
type rowSkips struct {
	skip  bool
	count int
	rows  []SkippedRow
}

func newRowSkips(cfg config.ParserCfg) *rowSkips {
	return &rowSkips{skip: cfg.SkipRowErrors()}
}

// handle returns nil when err is a *RowError and the source skips bad rows,
// recording the row. Any other error, or any error under the default fail
// policy, is returned unchanged. sheet names the XLSX worksheet of the row.
func (s *rowSkips) handle(err error, sheet string) error {
	var rowErr *RowError
	if !errors.As(err, &rowErr) {
		return err
	}
	rowErr.Sheet = sheet
	if !s.skip {
		return err
	}
	s.count++
	if len(s.rows) < MaxSkippedRowsListed {
		s.rows = append(s.rows, SkippedRow{
			Row:    rowErr.Row,
			Sheet:  sheet,
			Column: rowErr.Column,
			Value:  rowErr.Value,
			Reason: rowErr.Reason,
		})
	}
	return nil
}

// RecordValidator checks raw delimited records the way the parser would
// normalize them, applying the source's on_row_error policy. Partitioned
// staging uses it so rows that fail to parse are never written to spill
// files, and are reported against their original row numbers.
type RecordValidator struct {
	headers    []string
	normalizer *rowNormalizer
	skips      *rowSkips
}

// NewRecordValidator returns a validator for records of filePath read under
// headers. It returns nil when cfg does not skip bad rows: without skipping,
// the later parse of the staged rows reports the first bad row itself.
func NewRecordValidator(sourceName, filePath string, cfg config.ParserCfg, headers []string) *RecordValidator {
	if !cfg.SkipRowErrors() {
		return nil
	}
	cfg.SkipRaw = true
	return &RecordValidator{
		headers:    headers,
		normalizer: newRowNormalizer(sourceName, filePath, cfg),
		skips:      newRowSkips(cfg),
	}
}

// Keep reports whether record, the dataRow-th data row (1-based, header not
// counted), parses. A row that fails with a *RowError is recorded as skipped
// and Keep returns false; any other failure is returned as an error. A nil
// validator keeps every row.
func (v *RecordValidator) Keep(record []string, dataRow int) (bool, error) {
	if v == nil {
		return true, nil
	}
	if _, err := v.normalizer.fromRecord(v.headers, record, dataRow, dataRow+1); err != nil {
		if err := v.skips.handle(err, ""); err != nil {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

// Skipped returns the number of skipped rows and the listed ones.
func (v *RecordValidator) Skipped() (int, []SkippedRow) {
	if v == nil {
		return 0, nil
	}
	return v.skips.count, v.skips.rows
}
