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
	// WarningBalanceMismatch reports a source whose closing balance differs
	// from its opening balance plus the movement of its rows.
	WarningBalanceMismatch = "balance_mismatch"
)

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
