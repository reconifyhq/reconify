//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"context"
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
	// BlankAmount is true when the row's amount is blank: the amount column,
	// or both debit and credit columns. parser.skip_blank_amount skips only
	// these rows.
	BlankAmount bool
	// ExtraPrecision is true when on_extra_precision: fail refused an amount
	// with more decimals than the multiplier can hold.
	ExtraPrecision bool
	// Err is the underlying parse error, if any.
	Err error
}

func (e *RowError) Error() string {
	return fmt.Sprintf("%s: row %d: source %q: %s", e.File, e.Row, e.Source, e.Reason)
}

func (e *RowError) Unwrap() error { return e.Err }

// rowSkips applies a source's on_row_error and skip_blank_amount policy
// during one read of one file and keeps what was skipped for
// RecordInputStats.
type rowSkips struct {
	skip      bool
	skipBlank bool
	// file is the input as configured, reported on each skipped row.
	file  string
	count int
	rows  []SkippedRow
}

func newRowSkips(cfg config.ParserCfg, locationFile string) *rowSkips {
	return &rowSkips{skip: cfg.SkipRowErrors(), skipBlank: cfg.SkipBlankAmount, file: locationFile}
}

// handle returns nil when err is a *RowError the source skips, recording the
// row. Any other error, or a row error the policy does not skip, is returned
// unchanged. sheet names the XLSX worksheet of the row.
func (s *rowSkips) handle(err error, sheet string) error {
	var rowErr *RowError
	if !errors.As(err, &rowErr) {
		return err
	}
	rowErr.Sheet = sheet
	if !s.skip && (!s.skipBlank || !rowErr.BlankAmount) {
		return err
	}
	s.count++
	if len(s.rows) < MaxSkippedRowsListed {
		s.rows = append(s.rows, SkippedRow{
			File:   s.file,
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
	headerRow  int
	normalizer *rowNormalizer
	initErr    error
	skips      *rowSkips
	balance    *balanceTally
}

// NewRecordValidator returns a validator for records of filePath read under
// headers. Skipped rows report the file as LocationFile(ctx, filePath). It
// returns nil when cfg neither skips rows nor configures parser.balance: then
// the later parse of the staged rows reports the first bad row itself. With
// parser.balance, kept rows are tallied in file order, which the partitioned
// spill files no longer keep.
func NewRecordValidator(ctx context.Context, sourceName, filePath string, cfg config.ParserCfg, headers []string) *RecordValidator {
	if !cfg.MaySkipRows() && cfg.Balance == nil {
		return nil
	}
	cfg.SkipRaw = true
	normalizer, err := newRowNormalizer(sourceName, filePath, cfg)
	if err != nil {
		return &RecordValidator{initErr: err}
	}
	normalizer.locationFile = LocationFile(ctx, filePath)
	return &RecordValidator{
		headers:    headers,
		headerRow:  cfg.ResolvedHeaderRow(),
		normalizer: normalizer,
		skips:      newRowSkips(cfg, normalizer.locationFile),
		balance:    newBalanceTally(cfg),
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
	if v.initErr != nil {
		return false, v.initErr
	}
	tx, err := v.normalizer.fromRecord(v.headers, record, dataRow, dataRow+v.headerRow)
	if err != nil {
		if err := v.skips.handle(err, ""); err != nil {
			return false, err
		}
		return false, nil
	}
	if err := v.balance.add(tx, v.normalizer); err != nil {
		return false, err
	}
	return true, nil
}

// Balance returns the statement balance tallied over the kept rows; nil
// unless the source configures parser.balance.
func (v *RecordValidator) Balance() *BalanceCount {
	if v == nil || v.initErr != nil {
		return nil
	}
	return v.balance.result()
}

// Quality returns what was noticed about the kept rows. ok is false for a nil
// validator, which looks at no row.
func (v *RecordValidator) Quality() (quality DataQuality, ok bool) {
	if v == nil || v.initErr != nil {
		return DataQuality{}, false
	}
	return v.normalizer.quality, true
}

// Skipped returns the number of skipped rows and the listed ones.
func (v *RecordValidator) Skipped() (int, []SkippedRow) {
	if v == nil || v.initErr != nil {
		return 0, nil
	}
	return v.skips.count, v.skips.rows
}
