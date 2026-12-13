package journal

import (
	"cmp"
	"strconv"
	"strings"
)

// Code is a machine-readable validation reason.
type Code string

// Entry reason codes. Position is the 1-based index in the entries slice.
const (
	CodeEntryMissingID         Code = "entry_missing_id"
	CodeEntryDuplicateID       Code = "entry_duplicate_id"
	CodeEntryMissingOccurredAt Code = "entry_missing_occurred_at"
	CodeEntryMissingSource     Code = "entry_missing_source"
	CodeEntryReversesUnknown   Code = "entry_reverses_unknown"
	CodeEntryReversesSelf      Code = "entry_reverses_self"
	CodeEntryReplacesUnknown   Code = "entry_replaces_unknown"
	CodeEntryReplacesSelf      Code = "entry_replaces_self"
	// CodeEntryNoLines describes an entry ID that no line references. It has
	// no position.
	CodeEntryNoLines Code = "entry_no_lines"
)

// Line reason codes. Position is the 1-based index in the lines slice.
const (
	CodeLineMissingID        Code = "line_missing_id"
	CodeLineDuplicateID      Code = "line_duplicate_id"
	CodeLineMissingEntryID   Code = "line_missing_entry_id"
	CodeLineUnknownEntry     Code = "line_unknown_entry"
	CodeLineMissingAccountID Code = "line_missing_account_id"
	CodeLineMissingCurrency  Code = "line_missing_currency"
	CodeLineInvalidCurrency  Code = "line_invalid_currency"
	CodeLineInvalidDirection Code = "line_invalid_direction"
	CodeLineNonPositiveAmt   Code = "line_non_positive_amount"
)

// Currency reason codes describe an entry's totals in one currency. They
// carry the currency and no position.
const (
	CodeCurrencyUnbalanced    Code = "currency_unbalanced"
	CodeCurrencyTotalOverflow Code = "currency_total_overflow"
)

// Reason is one validation finding. It never carries account IDs, sources,
// raw field values, or amounts.
type Reason struct {
	Code     Code   `json:"code"`
	EntryID  string `json:"entry_id,omitempty"`
	LineID   string `json:"line_id,omitempty"`
	Currency string `json:"currency,omitempty"`
	// Position is the 1-based index of the record in the entries slice
	// (entry_* codes) or lines slice (line_* codes), and 0 for codes that
	// describe an aggregate.
	Position int `json:"position,omitempty"`
}

// String renders the reason as its code followed by its non-empty context,
// for example `line_invalid_direction entry="E1" line="L2" position=3`. IDs
// are quoted so control characters cannot forge extra fields.
func (r Reason) String() string {
	var b strings.Builder
	b.WriteString(string(r.Code))
	if r.EntryID != "" {
		b.WriteString(" entry=" + strconv.Quote(r.EntryID))
	}
	if r.LineID != "" {
		b.WriteString(" line=" + strconv.Quote(r.LineID))
	}
	if r.Currency != "" {
		b.WriteString(" currency=" + r.Currency)
	}
	if r.Position > 0 {
		b.WriteString(" position=" + strconv.Itoa(r.Position))
	}
	return b.String()
}

func compareReasons(a, b Reason) int {
	return cmp.Or(
		cmp.Compare(a.Code, b.Code),
		cmp.Compare(a.EntryID, b.EntryID),
		cmp.Compare(a.LineID, b.LineID),
		cmp.Compare(a.Currency, b.Currency),
		cmp.Compare(a.Position, b.Position),
	)
}
