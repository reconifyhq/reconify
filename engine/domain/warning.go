package domain

import (
	"fmt"
	"strings"
)

// Warning is a non-fatal condition observed while reconciling. Codes are
// stable, machine-readable domain identifiers; Message is suitable for people.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Warning codes identify the non-fatal reconciliation condition observed.
const (
	WarningUnsupportedGroupedEvents    = "unsupported_grouped_events"
	WarningUnsupportedManyToManyEvents = "unsupported_many_to_many_events"
	WarningUnsupportedSubsetSumEvents  = "unsupported_subset_sum_events"
	WarningTokenBufferPressure         = "token_buffer_pressure"
	WarningCarryBufferPressure         = "carry_buffer_pressure"
	WarningEmptyCurrency               = "empty_currency"
	WarningDeterministicUnsupported    = "deterministic_unsupported"
	// WarningSkippedRows reports rows left out of matching because they
	// failed to parse under parser.on_row_error: skip or skip_blank_amount.
	WarningSkippedRows = "skipped_rows"
	// WarningRoundedRows reports rows with an amount that had more decimals
	// than parser.multiplier can hold and was rounded to minor units.
	WarningRoundedRows = "rounded_rows"
	// WarningRoundedBalance reports a source whose bank statement file states
	// an opening or closing balance with more decimals than parser.multiplier
	// can hold, so the reported balance is a rounded value.
	WarningRoundedBalance = "rounded_balance"
	// WarningBalanceMismatch reports a source whose closing balance differs
	// from its opening balance plus the movement of its rows.
	WarningBalanceMismatch = "balance_mismatch"
)

// DescribesInput reports whether the warning is about the input data, so that
// it belongs in the result: whoever reads the result later needs it, and the
// same inputs always give it. Other warnings are about one run, such as memory
// pressure or an unsupported output format, and only go to the observer.
func (w Warning) DescribesInput() bool {
	switch w.Code {
	case WarningEmptyCurrency, WarningSkippedRows, WarningRoundedRows, WarningRoundedBalance, WarningBalanceMismatch:
		return true
	default:
		return false
	}
}

// WarningObserver is an optional, best-effort observer for library warnings.
// It deliberately does not return an error: observing a warning must not alter
// reconciliation results.
type WarningObserver interface {
	ObserveWarning(Warning)
}

// skippedRowsInMessage is how many skipped rows SkippedRowsMessage names.
const skippedRowsInMessage = 3

// SkippedRowsMessage describes the rows one source skipped, naming the first
// few, for the skipped_rows warning and the parse command.
func SkippedRowsMessage(source string, total int, rows []SkippedRow) string {
	noun := "rows"
	if total == 1 {
		noun = "row"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "source %q: skipped %d %s that failed to parse", source, total, noun)
	for i, row := range rows {
		if i == skippedRowsInMessage {
			break
		}
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		b.WriteString(sep)
		if row.Sheet != "" {
			fmt.Fprintf(&b, "sheet %q ", row.Sheet)
		}
		fmt.Fprintf(&b, "row %d column %q: %s", row.Row, row.Column, row.Reason)
	}
	if named := min(len(rows), skippedRowsInMessage); named < total {
		fmt.Fprintf(&b, "; and %d more", total-named)
	}
	return b.String()
}

// roundedCellsInMessage is how many rounded cells RoundedRowsMessage names.
const roundedCellsInMessage = 3

// RoundedRowsMessage describes the rows of one source with an amount that was
// rounded to minor units, naming the first few cells, for the rounded_rows
// warning and the parse and duplicates commands.
func RoundedRowsMessage(source string, total int, cells []RoundedRow) string {
	noun := "rows"
	if total == 1 {
		noun = "row"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "source %q: rounded amounts in %d %s with more decimals than parser.multiplier can hold", source, total, noun)
	named := map[int]bool{}
	for i, cell := range cells {
		if i == roundedCellsInMessage {
			break
		}
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		b.WriteString(sep)
		if cell.Sheet != "" {
			fmt.Fprintf(&b, "sheet %q ", cell.Sheet)
		}
		fmt.Fprintf(&b, "row %d column %q: %q", cell.Row, cell.Column, cell.Value)
		named[cell.Row] = true
	}
	if len(named) < total {
		fmt.Fprintf(&b, "; and %d more", total-len(named))
	}
	return b.String()
}

// RoundedBalanceMessage describes the stated balances of a source that were
// rounded to minor units, for the rounded_balance warning. It returns "" when
// none was.
func RoundedBalanceMessage(b BalanceSummary) string {
	var parts []string
	if b.OpeningRoundedFrom != "" && b.OpeningMinor != nil {
		parts = append(parts, fmt.Sprintf("opening %q to %d", b.OpeningRoundedFrom, *b.OpeningMinor))
	}
	if b.ClosingRoundedFrom != "" && b.ClosingMinor != nil {
		parts = append(parts, fmt.Sprintf("closing %q to %d", b.ClosingRoundedFrom, *b.ClosingMinor))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("source %q: rounded stated balances with more decimals than parser.multiplier can hold: %s", b.Source, strings.Join(parts, "; "))
}

// BalanceMismatchMessage describes a source whose closing balance differs
// from opening + movement, for the balance_mismatch warning. It returns ""
// unless the balance has status diff.
func BalanceMismatchMessage(b BalanceSummary) string {
	if b.Status != BalanceDiff || b.ClosingMinor == nil || b.ComputedClosingMinor == nil || b.DifferenceMinor == nil {
		return ""
	}
	return fmt.Sprintf("source %q: closing balance %d (%s) differs from opening %d + movement %d of %d rows = %d by %d minor units; rows may be missing, filtered, skipped, or the export truncated",
		b.Source, *b.ClosingMinor, b.ClosingFrom, *b.OpeningMinor, b.MovementMinor, b.Rows, *b.ComputedClosingMinor, *b.DifferenceMinor)
}
