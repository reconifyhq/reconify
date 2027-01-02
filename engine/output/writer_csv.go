//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"encoding/csv"
	"io"
	"strconv"
	"time"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// ---------------------------------------------------------------------------
// CSVWriter — fixed schema, one row per event. O(1) memory. Versioned contract.
//
// Column order:
//
//	type, left_id, left_date, left_amount_minor, left_ref, left_name, left_currency,
//	right_id, right_date, right_amount_minor, right_ref, right_name, right_currency,
//	diff_minor, days_diff,
//	source, reference, dup_count,
//	total_left, total_right, matched, unmatched_left, unmatched_right,
//	amount_diff_count, timing_diff_count, duplicate_count, match_rate_pct,
//	matched_amount_left, matched_amount_right, unmatched_amount_left,
//	unmatched_amount_right, amount_diff_total, total_discrepancy, reconciled_rate_pct,
//	financial_field, financial_actual, financial_expected, financial_diff_minor, financial_status,
//	left_file, left_sheet, left_row, left_line,
//	right_file, right_sheet, right_row, right_line,
//	rows_skipped, skipped_column, skipped_value, skipped_reason,
//	balance_opening_minor, balance_movement_minor, balance_closing_minor,
//	balance_computed_closing_minor, balance_difference_minor, balance_status,
//	balance_reason,
//	group_key, left_count, right_count, left_ids, right_ids,
//	left_total_minor, right_total_minor, group_reason, alternative_count,
//	rows_rounded, rounded_column, rounded_value, rows_without_currency
//
// Unused columns for a given event type are empty string. When summary.inputs
// lists rows skipped under parser.on_row_error: skip or skip_blank_amount,
// one skipped_row event per listed row precedes the summary row: source,
// the row's location in the left_* columns for the pair's left source and in
// right_* for a counterpart, and skipped_column/value/reason. The summary
// row's rows_skipped is the total across inputs whenever inputs are reported.
// A cell listed in summary.inputs[].rounded_rows gets a rounded_row event the
// same way, with rounded_column/value. A source with rows that lack a currency
// other rows name gets one empty_currency event: source and
// rows_without_currency. The summary row carries the totals of both counts.
// When summary.balances is reported (parser.balance), one balance event per
// source follows them, before the summary row: source and the balance_*
// columns. A balance that is not known is an empty cell, never 0. A stated
// balance that was rounded gets a rounded_balance event: source, opening or
// closing in rounded_column, and the balance as written in rounded_value.
// Grouped, many-to-many, and subset_sum events (see writer_csv_group.go) use
// the trailing group_* columns to carry every row of the group; those columns
// are empty for every other event type.
// CSVWriter does not implement RunInfoSetter — audit users should use json formats.
// ---------------------------------------------------------------------------

var csvHeader = []string{
	"type",
	"left_id", "left_date", "left_amount_minor", "left_ref", "left_name", "left_currency",
	"right_id", "right_date", "right_amount_minor", "right_ref", "right_name", "right_currency",
	"diff_minor", "days_diff",
	"source", "reference", "dup_count",
	"total_left", "total_right", "matched", "unmatched_left", "unmatched_right",
	"amount_diff_count", "timing_diff_count", "duplicate_count", "match_rate_pct",
	"matched_amount_left", "matched_amount_right", "unmatched_amount_left",
	"unmatched_amount_right", "amount_diff_total", "total_discrepancy", "reconciled_rate_pct",
	"financial_field", "financial_actual", "financial_expected", "financial_diff_minor", "financial_status",
	"left_file", "left_sheet", "left_row", "left_line",
	"right_file", "right_sheet", "right_row", "right_line",
	"rows_skipped", "skipped_column", "skipped_value", "skipped_reason",
	"balance_opening_minor", "balance_movement_minor", "balance_closing_minor",
	"balance_computed_closing_minor", "balance_difference_minor", "balance_status",
	"balance_reason",
	"group_key", "left_count", "right_count", "left_ids", "right_ids",
	"left_total_minor", "right_total_minor", "group_reason", "alternative_count",
	"rows_rounded", "rounded_column", "rounded_value", "rows_without_currency",
}

// Column offsets of the appended location and skipped-row columns.
const (
	csvLeftLocation  = 39
	csvRightLocation = 43
	csvRowsSkipped   = 47
	csvBalance       = 51
	csvGroup         = 58
	csvRowsRounded   = 67
	csvNoCurrency    = 70
)

// fmtOptionalI64 formats a balance that may be unknown: nil is an empty
// cell, so an unknown balance is never read as zero.
func fmtOptionalI64(v *int64) string {
	if v == nil {
		return ""
	}
	return fmtI64(*v)
}

// txLocation fills the file, sheet, row, and line columns starting at col.
func txLocation(row []string, col int, loc Location) {
	row[col] = SanitizeCSVField(loc.File)
	row[col+1] = SanitizeCSVField(loc.Sheet)
	if loc.Row > 0 {
		row[col+2] = fmtInt(loc.Row)
	}
	if loc.Line > 0 {
		row[col+3] = fmtInt(loc.Line)
	}
}

type csvWriter struct {
	w       *csv.Writer
	started bool
}

func newCSVWriter(w io.Writer) *csvWriter {
	return &csvWriter{w: csv.NewWriter(w)}
}

func (c *csvWriter) writeHeader() error {
	if c.started {
		return nil
	}
	c.started = true
	return c.w.Write(csvHeader)
}

// emptyRow returns a slice of empty strings with len == len(csvHeader).
func emptyRow(typ string) []string {
	row := make([]string, len(csvHeader))
	row[0] = typ
	return row
}

func fmtDate(t time.Time) string { return t.Format(time.RFC3339) }
func fmtI64(v int64) string      { return strconv.FormatInt(v, 10) }
func fmtInt(v int) string        { return strconv.Itoa(v) }

func firstTransactionID(txns []Transaction) string {
	if len(txns) == 0 {
		return ""
	}
	return txns[0].ID
}

// SanitizeCSVField prevents spreadsheet formula injection by prefixing cells
// that start with a formula trigger character with a single quote.
func SanitizeCSVField(s string) string {
	if len(s) == 0 {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func txLeft(row []string, tx Transaction) {
	row[1] = tx.ID
	row[2] = fmtDate(tx.Date)
	row[3] = fmtI64(tx.Amount)
	row[4] = SanitizeCSVField(tx.Reference)
	row[5] = SanitizeCSVField(tx.Name)
	row[6] = SanitizeCSVField(tx.Currency)
	txLocation(row, csvLeftLocation, tx.Location)
}

func txRight(row []string, tx Transaction) {
	row[7] = tx.ID
	row[8] = fmtDate(tx.Date)
	row[9] = fmtI64(tx.Amount)
	row[10] = SanitizeCSVField(tx.Reference)
	row[11] = SanitizeCSVField(tx.Name)
	row[12] = SanitizeCSVField(tx.Currency)
	txLocation(row, csvRightLocation, tx.Location)
}

func (c *csvWriter) WriteMatch(pair MatchedPair) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	row := emptyRow("match")
	txLeft(row, pair.Left)
	txRight(row, pair.Right)
	return c.w.Write(row)
}

func (c *csvWriter) WriteAmountDiff(pair AmountDiffPair) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	row := emptyRow("amount_diff")
	txLeft(row, pair.Left)
	txRight(row, pair.Right)
	row[13] = fmtI64(pair.DiffMinor)
	return c.w.Write(row)
}

func (c *csvWriter) WriteTimingDiff(pair TimingDiffPair) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	row := emptyRow("timing_diff")
	txLeft(row, pair.Left)
	txRight(row, pair.Right)
	row[14] = fmtInt(pair.DaysDiff)
	return c.w.Write(row)
}

func (c *csvWriter) WriteUnmatched(tx Transaction, side string) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	typ := "unmatched_" + side
	row := emptyRow(typ)
	if side == "left" {
		txLeft(row, tx)
	} else {
		txRight(row, tx)
	}
	return c.w.Write(row)
}

func (c *csvWriter) WriteDuplicate(group DuplicateGroup) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	row := emptyRow("duplicate")
	row[15] = group.Source
	row[16] = SanitizeCSVField(group.Reference)
	row[17] = fmtInt(len(group.Transactions))
	return c.w.Write(row)
}

func (c *csvWriter) WriteSummary(s Summary) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	skippedTotal, roundedTotal, noCurrencyTotal := 0, 0, 0
	for i, input := range s.Inputs {
		skippedTotal += input.RowsSkipped
		roundedTotal += input.RowsRounded
		noCurrencyTotal += input.RowsWithoutCurrency
		col := csvLeftLocation
		if i > 0 {
			col = csvRightLocation
		}
		for _, skipped := range input.SkippedRows {
			row := emptyRow("skipped_row")
			row[15] = input.Source
			txLocation(row, col, Location{File: skipped.File, Sheet: skipped.Sheet, Row: skipped.Row})
			row[csvRowsSkipped+1] = SanitizeCSVField(skipped.Column)
			row[csvRowsSkipped+2] = SanitizeCSVField(skipped.Value)
			row[csvRowsSkipped+3] = SanitizeCSVField(skipped.Reason)
			if err := c.w.Write(row); err != nil {
				return err
			}
		}
		for _, rounded := range input.RoundedRows {
			row := emptyRow("rounded_row")
			row[15] = input.Source
			txLocation(row, col, Location{File: rounded.File, Sheet: rounded.Sheet, Row: rounded.Row})
			row[csvRowsRounded+1] = SanitizeCSVField(rounded.Column)
			row[csvRowsRounded+2] = SanitizeCSVField(rounded.Value)
			if err := c.w.Write(row); err != nil {
				return err
			}
		}
		if input.RowsWithoutCurrency > 0 {
			row := emptyRow("empty_currency")
			row[15] = input.Source
			row[csvNoCurrency] = fmtInt(input.RowsWithoutCurrency)
			if err := c.w.Write(row); err != nil {
				return err
			}
		}
	}
	for _, balance := range s.Balances {
		row := emptyRow("balance")
		row[15] = balance.Source
		row[csvBalance] = fmtOptionalI64(balance.OpeningMinor)
		row[csvBalance+1] = fmtI64(balance.MovementMinor)
		row[csvBalance+2] = fmtOptionalI64(balance.ClosingMinor)
		row[csvBalance+3] = fmtOptionalI64(balance.ComputedClosingMinor)
		row[csvBalance+4] = fmtOptionalI64(balance.DifferenceMinor)
		row[csvBalance+5] = balance.Status
		row[csvBalance+6] = balance.Reason
		if err := c.w.Write(row); err != nil {
			return err
		}
		for _, rounded := range [][2]string{{"opening", balance.OpeningRoundedFrom}, {"closing", balance.ClosingRoundedFrom}} {
			if rounded[1] == "" {
				continue
			}
			row := emptyRow("rounded_balance")
			row[15] = balance.Source
			row[csvRowsRounded+1] = rounded[0]
			row[csvRowsRounded+2] = SanitizeCSVField(rounded[1])
			if err := c.w.Write(row); err != nil {
				return err
			}
		}
	}
	row := emptyRow("summary")
	if len(s.Inputs) > 0 {
		row[csvRowsSkipped] = fmtInt(skippedTotal)
		row[csvRowsRounded] = fmtInt(roundedTotal)
		row[csvNoCurrency] = fmtInt(noCurrencyTotal)
	}
	row[18] = fmtInt(s.TotalLeft)
	row[19] = fmtInt(s.TotalRight)
	row[20] = fmtInt(s.MatchedCount)
	row[21] = fmtInt(s.UnmatchedLeft)
	row[22] = fmtInt(s.UnmatchedRight)
	row[23] = fmtInt(s.AmountDiffCount)
	row[24] = fmtInt(s.TimingDiffCount)
	row[25] = fmtInt(s.DuplicateCount)
	row[26] = strconv.FormatFloat(s.MatchRatePct, 'f', 2, 64)
	row[27] = fmtI64(s.MatchedAmountLeft)
	row[28] = fmtI64(s.MatchedAmountRight)
	row[29] = fmtI64(s.UnmatchedAmountLeft)
	row[30] = fmtI64(s.UnmatchedAmountRight)
	row[31] = fmtI64(s.AmountDiffTotal)
	row[32] = fmtI64(s.TotalDiscrepancy)
	row[33] = strconv.FormatFloat(s.ReconciledRatePct, 'f', 2, 64)
	return c.w.Write(row)
}

func (c *csvWriter) WriteFinancialEffectMatch(f FinancialEffectFinding) error {
	return c.writeFinancial(f, "financial_effect_match")
}
func (c *csvWriter) WriteFinancialEffectDiff(f FinancialEffectFinding) error {
	return c.writeFinancial(f, "financial_effect_diff")
}
func (c *csvWriter) WriteFinancialUnchecked(f FinancialEffectFinding) error {
	return c.writeFinancial(f, "financial_unchecked")
}
func (c *csvWriter) WriteSettlementMatch(f SettlementFinding) error {
	return c.writeFinancial(f, "settlement_match")
}
func (c *csvWriter) WriteSettlementDiff(f SettlementFinding) error {
	return c.writeFinancial(f, "settlement_diff")
}

func (c *csvWriter) writeFinancial(f FinancialEffectFinding, typ string) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	row := emptyRow(typ)
	txLeft(row, f.Transaction)
	row[15] = SanitizeCSVField(f.Transaction.Source)
	row[34] = SanitizeCSVField(f.Check.Field)
	row[35] = fmtI64(f.Check.Actual)
	row[36] = fmtI64(f.Check.Expected)
	row[37] = fmtI64(f.Check.DiffMinor)
	row[38] = f.Check.Status
	return c.w.Write(row)
}

func (c *csvWriter) Flush() error {
	c.w.Flush()
	return c.w.Error()
}
