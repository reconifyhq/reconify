// Package journal validates caller-supplied double-entry journals.
//
// A journal is a set of entries and the lines that post to them. Validate
// checks, for every entry and every currency, that total debit minor units
// equal total credit minor units, and reports structurally invalid records.
// It only reads its input: entries and lines are values, and nothing in the
// returned Report aliases or edits them.
//
// The package carries no accounting policy. Account IDs are opaque strings;
// there is no chart of accounts, account purpose, tenant, or provider
// mapping. Matching journal evidence against provider records is out of
// scope: callers map journal lines to domain.Transaction values and use the
// existing reconciliation passes.
//
// # Records
//
// An Entry needs a non-empty ID, a non-zero OccurredAt, and a non-empty
// Source. A Line needs a non-empty ID that is unique across all lines, the
// ID of an entry present in the input, a non-empty AccountID, a currency
// that is three uppercase ASCII letters (the ISO 4217 alphabetic shape; the
// code is not checked against the ISO list), a Direction of Debit or Credit,
// and an Amount in minor units greater than zero. The direction carries the
// sign, so amounts are never negative. The strict currency shape stops
// "usd" and "USD " from silently forming separate balances.
//
// # Correction links
//
// Reversal and replacement links are caller-supplied evidence, not a
// correction workflow. Entry.Reverses and Entry.Replaces optionally name
// another entry by ID. Validate enforces two rules for each link:
//
//   - the target must be an entry present in the same input
//     (entry_reverses_unknown, entry_replaces_unknown). An unknown target is
//     invalid rather than a warning because a correction whose original
//     cannot be inspected cannot be audited; callers validating a window of
//     a larger journal include the linked originals in the input;
//   - an entry must not link to itself (entry_reverses_self,
//     entry_replaces_self).
//
// A linked entry must balance on its own like any other entry. Validate does
// not check that a reversal mirrors its target's lines, that a target is
// reversed or replaced at most once, or that link chains are acyclic; those
// are correction policies that belong to the caller.
//
// # Results
//
// Report.Results holds one Result per distinct non-empty entry ID, sorted by
// entry ID. Totals are sorted by currency and include every line of the
// entry whose currency, direction, and amount are valid, even when other
// fields of that line are invalid. A currency whose debit or credit total
// overflows int64 is reported as currency_total_overflow and omitted from
// Totals. The status is invalid when any reason other than
// currency_unbalanced applies, unbalanced when only currency_unbalanced
// applies, and balanced otherwise.
//
// Reasons that cannot be attributed to a present entry ID (an entry with no
// ID, a line with no entry ID or an unknown one) are in Report.Reasons.
// Reasons are sorted by code, entry ID, line ID, currency, and position.
//
// # Diagnostics
//
// A Reason holds a machine-readable code and non-sensitive context only:
// entry ID, line ID, a validated currency code, and the record's position in
// the input. Reasons and their String form never contain account IDs,
// sources, raw currency or direction values, amounts, or totals.
package journal

import "time"

// Direction is the side of a journal line.
type Direction string

// Line directions.
const (
	Debit  Direction = "debit"
	Credit Direction = "credit"
)

// Entry is one journal entry. Its lines reference it by ID.
type Entry struct {
	// ID is the caller's stable entry identifier.
	ID string `json:"id"`
	// OccurredAt is when the entry happened in the caller's system.
	OccurredAt time.Time `json:"occurred_at"`
	// Source names the system or process that produced the entry.
	Source string `json:"source"`
	// Reverses optionally names the entry this entry reverses.
	Reverses string `json:"reverses,omitempty"`
	// Replaces optionally names the entry this entry replaces.
	Replaces string `json:"replaces,omitempty"`
}

// Line is one debit or credit posting of an entry.
type Line struct {
	// ID is the caller's stable line identifier, unique across all lines.
	ID string `json:"id"`
	// EntryID is the ID of the entry this line belongs to.
	EntryID string `json:"entry_id"`
	// AccountID is an opaque account identifier.
	AccountID string `json:"account_id"`
	// Currency is a three-letter uppercase currency code.
	Currency  string    `json:"currency"`
	Direction Direction `json:"direction"`
	// Amount is in minor units and must be greater than zero.
	Amount int64 `json:"amount"`
}

// Status is the validation outcome of one entry.
type Status string

// Entry statuses. Invalid takes precedence over unbalanced.
const (
	StatusBalanced   Status = "balanced"
	StatusUnbalanced Status = "unbalanced"
	StatusInvalid    Status = "invalid"
)

// CurrencyTotal is the debit and credit total of one entry in one currency.
type CurrencyTotal struct {
	Currency    string `json:"currency"`
	DebitMinor  int64  `json:"debit_minor"`
	CreditMinor int64  `json:"credit_minor"`
}

// Result is the validation outcome of one entry ID.
type Result struct {
	EntryID string          `json:"entry_id"`
	Status  Status          `json:"status"`
	Totals  []CurrencyTotal `json:"totals"`
	Reasons []Reason        `json:"reasons"`
}

// Report is the outcome of validating a journal.
type Report struct {
	// Results has one element per distinct non-empty entry ID, sorted by ID.
	Results []Result `json:"results"`
	// Reasons lists problems not attributable to a present entry ID.
	Reasons []Reason `json:"reasons"`
}

// Balanced reports whether every entry balanced and no record was invalid.
func (r Report) Balanced() bool {
	if len(r.Reasons) > 0 {
		return false
	}
	for _, result := range r.Results {
		if result.Status != StatusBalanced {
			return false
		}
	}
	return true
}
