package schemas

import _ "embed"

// ProfileSchemaV1 is the stable identifier for the published Engine file
// profile document emitted by `reconify inspect`.
const ProfileSchemaV1 = "reconify.engine.profile.v1"

// Profile is the deterministic, agent-facing description of an input file's
// structure: format, scan bounds, and per-column type inference. It does not
// propose a column mapping or config; see `config infer` (AP-6) for that.
type Profile struct {
	Schema string `json:"schema"`
	File   string `json:"file"`
	Format string `json:"format"`
	// Delimiter is the field separator of a csv-format file: the configured
	// one, or the one detected from the header and first lines. It is omitted
	// for comma-separated files, so a profile without it reads as ",".
	Delimiter string          `json:"delimiter,omitempty" jsonschema:"Field separator of a csv-format file (; or a tab or |). Omitted when the file is comma-separated."`
	Scan      ScanSummary     `json:"scan"`
	Columns   []ColumnProfile `json:"columns"`
}

// ScanSummary describes how much of the file was read to build the profile.
type ScanSummary struct {
	Full        bool `json:"full"`
	RowsScanned int  `json:"rows_scanned"`
	Truncated   bool `json:"truncated"`
}

// ColumnProfile describes one input column's observed shape across the
// scanned rows.
type ColumnProfile struct {
	Name          string          `json:"name"`
	NonEmptyCount int             `json:"non_empty_count"`
	NullCount     int             `json:"null_count"`
	InferredType  string          `json:"inferred_type"`
	Ambiguous     bool            `json:"ambiguous"`
	Candidates    []TypeCandidate `json:"candidates"`
	DateLayout    string          `json:"date_layout,omitempty"`
	// DateLayoutCandidates lists equally supported slash-date layouts that
	// assign different dates to at least one sampled value.
	DateLayoutCandidates []string      `json:"date_layout_candidates,omitempty"`
	AmountFormat         *AmountFormat `json:"amount_format,omitempty"`
	SampleValues         []string      `json:"sample_values,omitempty"`
	// DistinctCount and ValueCounts describe categorical columns (at most 20
	// distinct values with a repeat, or values repeating four times on
	// average; at most 1,000 distinct values; not date-typed), so a caller
	// can propose a parser.filter. ValueCounts lists at most 50
	// trimmed values, most frequent first; DistinctCount is the full number.
	DistinctCount int          `json:"distinct_count,omitempty"`
	ValueCounts   []ValueCount `json:"value_counts,omitempty"`
}

// ValueCount is one distinct trimmed value and its number of occurrences.
type ValueCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// TypeCandidate is one type hypothesis considered for a column, ranked by
// confidence (fraction of non-empty sampled values that matched).
type TypeCandidate struct {
	Type       string  `json:"type"`
	Confidence float64 `json:"confidence"`
}

// AmountFormat describes the numeric convention detected for an amount-typed
// column.
type AmountFormat struct {
	Decimal   string `json:"decimal"`
	Thousands string `json:"thousands,omitempty"`
	// CurrencySymbol is the first currency symbol or ISO 4217 code found in
	// the column, as written ("$", "EUR").
	CurrencySymbol string `json:"currency_symbol,omitempty"`
	// Currency is the ISO 4217 code the column is in, set only when every
	// non-empty value carries the same symbol or code ("$" gives "USD"; a
	// symbol with no single code, such as "¥", is reported as written).
	Currency string `json:"currency,omitempty"`
	// MixedCurrency is true when values carry different symbols or codes.
	// Parsing such a column fails with INPUT_MIXED_CURRENCY.
	MixedCurrency         bool `json:"mixed_currency,omitempty"`
	ParenthesizedNegative bool `json:"parenthesized_negative"`
}

//go:generate go run ../cmd/generate-profile-schema -output reconify.engine.profile.v1.json

// profileSchemaV1 is the checked-in schema served by the CLI.
//
//go:embed reconify.engine.profile.v1.json
var profileSchemaV1 []byte

// ProfileV1 returns a copy of the published profile schema document.
func ProfileV1() []byte {
	return append([]byte(nil), profileSchemaV1...)
}
