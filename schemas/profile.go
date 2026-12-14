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
	Delimiter string `json:"delimiter,omitempty" jsonschema:"Field separator of a csv-format file (; or a tab or |). Omitted when the file is comma-separated."`
	// HeaderRow is the 1-based physical row holding the column names of a
	// csv or xlsx file: the configured one, or the one detected past title
	// lines. It is omitted when the header is row 1.
	HeaderRow int `json:"header_row,omitempty" jsonschema:"1-based physical row of the header of a csv or xlsx file, when it is not row 1 (title lines above the table). Propose it as parser.header_row."`
	// Layout hints how to read a csv or xlsx file: "table" when a date and
	// an amount column sit under the header (one transaction per row, what
	// parse reads), "report" when there are amounts but no date column (a
	// P&L, balance sheet, trial balance, or budget; read it with cells).
	// Omitted when the file holds neither.
	Layout string `json:"layout,omitempty" jsonschema:"table (a header with date and amount columns under it; read with parse) or report (amounts but no date column, such as a P&L or trial balance; read with cells). Omitted when neither."`
	// Sheet is the worksheet profiled in an xlsx/xlsm workbook.
	Sheet string `json:"sheet,omitempty" jsonschema:"Worksheet profiled, for an xlsx or xlsm workbook."`
	// Sheets lists every worksheet of an xlsx/xlsm workbook in tab order.
	Sheets []SheetProfile `json:"sheets,omitempty" jsonschema:"Every worksheet of an xlsx or xlsm workbook, in tab order."`
	// Warnings flag facts a caller should act on before writing a config.
	Warnings []ProfileWarning `json:"warnings,omitempty"`
	Scan     ScanSummary      `json:"scan"`
	Columns  []ColumnProfile  `json:"columns"`
}

// SheetProfile describes one worksheet. Its size comes from the stored sheet
// dimension; HeaderRow and Layout from its first 100 rows.
type SheetProfile struct {
	Name string `json:"name"`
	// Index is the 1-based position of the sheet in the workbook.
	Index   int  `json:"index" jsonschema:"1-based position of the sheet in the workbook."`
	Visible bool `json:"visible" jsonschema:"False for hidden and very hidden sheets."`
	// UsedRange is the stored used range ("A1:H80"); empty for an empty sheet.
	UsedRange string `json:"used_range,omitempty" jsonschema:"Used range as stored in the sheet (A1:H80). Omitted for an empty sheet."`
	// Rows and Columns are the last used row and column, counted from A1.
	Rows    int `json:"rows" jsonschema:"Last used row, counted from row 1."`
	Columns int `json:"columns" jsonschema:"Last used column, counted from column A."`
	// HeaderRow is the detected header row when it is not row 1.
	HeaderRow int    `json:"header_row,omitempty" jsonschema:"Detected header row when it is not row 1."`
	Layout    string `json:"layout,omitempty" jsonschema:"table or report; see the profile layout. Omitted when the sheet holds neither."`
}

// Profile warning codes.
const (
	// ProfileWarningNoTransactionColumns: the profiled sheet has no date or
	// no amount column, and other sheets of the workbook look like
	// transaction tables.
	ProfileWarningNoTransactionColumns = "sheet_without_transactions"
)

// ProfileWarning is one profile finding a caller should act on.
type ProfileWarning struct {
	Code    string `json:"code" jsonschema:"sheet_without_transactions: the profiled sheet has no date or no amount column; sheets lists the sheets that look like transaction tables."`
	Message string `json:"message"`
	// Sheets names the worksheets the warning points to.
	Sheets []string `json:"sheets,omitempty"`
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
	// DateLayoutCandidates lists every date layout that read the same,
	// highest number of values, when more than one did: a column whose days
	// are all 12 or less reads equally as 01/02/2006 (month first) and
	// 02/01/2006 (day first). The column is then ambiguous, and DateLayout is
	// only the first candidate in priority order, not a settled reading.
	DateLayoutCandidates []DateLayoutCandidate `json:"date_layout_candidates,omitempty" jsonschema:"Date layouts that read the same, highest share of values when more than one did (for example 01/02/2006 and 02/01/2006 when every day is 12 or less). The column is then ambiguous and date_layout is only the first of them."`
	AmountFormat         *AmountFormat         `json:"amount_format,omitempty"`
	SampleValues         []string              `json:"sample_values,omitempty"`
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

// DateLayoutCandidate is one Go date layout that read a date column, with
// the fraction of non-empty sampled values it parsed.
type DateLayoutCandidate struct {
	Layout     string  `json:"layout"`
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
