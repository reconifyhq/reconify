// Package domain defines the stable reconciliation data model.
package domain

import "time"

// ResultSchemaV1 is the stable schema identifier for structured reconciliation
// results emitted by the Engine.
const ResultSchemaV1 = "reconify.engine.result.v1"

// Grouping key selectors accepted by Transaction.KeyFor. They mirror the
// config group_by values.
const (
	keyReference     = "reference"
	keyName          = "name"
	keyGroupKey      = "group_key"
	keySettlementKey = "settlement_key"
	keyDate          = "date"
)

// KeyFor returns the transaction's value for a group_by selector: reference,
// name, group_key, settlement_key, or date (the calendar day as YYYY-MM-DD in
// the parsed location). Unknown selectors fall back to reference. A zero date
// yields an empty key so undated rows never form a group.
func (tx Transaction) KeyFor(selector string) string {
	switch selector {
	case keyName:
		return tx.Name
	case keyGroupKey:
		return tx.GroupKey
	case keySettlementKey:
		return tx.SettlementKey
	case keyDate:
		if tx.Date.IsZero() {
			return ""
		}
		return tx.Date.Format("2006-01-02")
	default:
		return tx.Reference
	}
}

// Transaction is a normalized financial record from any source.
type Transaction struct {
	ID        string            `json:"id"`
	Date      time.Time         `json:"date"`
	Amount    int64             `json:"amount"` // always in minor units (e.g. kobo, cents)
	Currency  string            `json:"currency"`
	Reference string            `json:"reference"`
	Name      string            `json:"name"`
	Source    string            `json:"source"` // source name from config
	Raw       map[string]string `json:"raw,omitempty"`
	// GroupKey is the duplicate-detection grouping key, independent of Reference
	// (the matching key). Populated from the parser's group_col, falling back to
	// Reference when group_col is not configured.
	GroupKey string `json:"group_key,omitempty"`
	// SettlementKey identifies the settlement unit (batch, payout, remittance
	// run) the row belongs to. Populated from the parser's settlement_col and
	// empty when it is not configured. It never affects duplicate detection.
	SettlementKey string `json:"settlement_key,omitempty"`
	// Financials contains optional normalized monetary fields keyed by their
	// configured logical names. It is nil for sources without financials.
	Financials      map[string]int64 `json:"financials,omitempty"`
	FinancialChecks []FinancialCheck `json:"financial_checks,omitempty"`
	// Location is where the row was read from. Parsers always set it; it is
	// omitted only for transactions built outside a parser.
	Location Location `json:"location,omitzero"`
}

// Location identifies the physical row a transaction was read from, so a
// reviewer can open the file at that row. The transaction ID stays an opaque
// stable key and must not be parsed for this.
type Location struct {
	// File is the input path as configured or passed on the command line.
	File string `json:"file"`
	// Sheet is the worksheet name for XLSX inputs.
	Sheet string `json:"sheet,omitempty"`
	// Row is the 1-based physical row, counting the header as row 1 for
	// CSV and XLSX. For JSON and NDJSON it is the 1-based object position;
	// for bank statements (OFX, camt.053, MT940) the 1-based entry position.
	Row int `json:"row"`
	// Line is the 1-based CSV line where the record starts, set only when it
	// differs from Row (quoted fields spanning lines, or blank lines). For
	// bank statements it is the line the entry starts on.
	Line int `json:"line,omitempty"`
}

// FinancialCheck is a source-local expectation evaluated during parsing.
type FinancialCheck struct {
	Field          string `json:"field"`
	Actual         int64  `json:"actual"`
	Expected       int64  `json:"expected"`
	DiffMinor      int64  `json:"diff_minor"`
	ToleranceMinor int64  `json:"tolerance_minor"`
	Status         string `json:"status"` // match, diff, unchecked
}

// FinancialEffectFinding carries one independent financial check result.
type FinancialEffectFinding struct {
	Transaction Transaction    `json:"transaction"`
	Check       FinancialCheck `json:"check"`
}

// SettlementFinding reports whether a gross-to-net settlement identity held.
type SettlementFinding = FinancialEffectFinding

// MatchInfo explains how a pass paired rows. It is attached to every match
// and amount/timing difference the engine emits.
type MatchInfo struct {
	// Pass is the pass type that paired the rows; PassIndex is its 0-based
	// position in the pair's pipeline (the implicit pipeline when passes is
	// not configured: reference_one_to_one, then name_tokens_one_to_one when
	// name_mode is tokens).
	Pass      string `json:"pass"`
	PassIndex int    `json:"pass_index"`
	// Keys lists what agreed, in a fixed order: the grouping key
	// ("reference", "name", or "group_key"), then "amount" (within
	// amount_tolerance_minor), "date" (within date_window, or the same day
	// when no window applies), and "currency" (all rows share a non-empty
	// currency).
	Keys []string `json:"keys"`
	// AmountDeltaMinor is left minus right (summed per side for groups);
	// DateDeltaDays is the largest absolute day distance between a left and
	// a right row. Both are 0 when exact.
	AmountDeltaMinor int64 `json:"amount_delta_minor"`
	DateDeltaDays    int   `json:"date_delta_days"`
	// Score is the name-token similarity (0-1) for name_tokens_one_to_one;
	// absent for passes that do not score candidates.
	Score *float64 `json:"score,omitempty"`
}

// MatchedPair is a left+right pair that reconciled cleanly.
type MatchedPair struct {
	Left  Transaction `json:"left"`
	Right Transaction `json:"right"`
	Match *MatchInfo  `json:"match,omitempty"`
}

// AmountDiffPair is a pair where reference matched but the amount differs beyond tolerance.
type AmountDiffPair struct {
	Left      Transaction `json:"left"`
	Right     Transaction `json:"right"`
	DiffMinor int64       `json:"diff_minor"`
	Match     *MatchInfo  `json:"match,omitempty"`
}

// TimingDiffPair is a pair where reference+amount matched but the date is outside the window.
type TimingDiffPair struct {
	Left     Transaction `json:"left"`
	Right    Transaction `json:"right"`
	DaysDiff int         `json:"days_diff"`
	Match    *MatchInfo  `json:"match,omitempty"`
}

// GroupedMatchedPair is a left transaction matched against N right transactions sharing
// the same reference. Used by the one_to_many pass when the sum of right amounts is
// within tolerance and all right dates are within the date window.
type GroupedMatchedPair struct {
	Left   Transaction   `json:"left"`
	Rights []Transaction `json:"rights"`
	Match  *MatchInfo    `json:"match,omitempty"`
}

// GroupedAmountDiffPair is a grouped pair where the sum of right amounts falls outside
// the configured tolerance. DiffMinor = Left.Amount - sum(Rights.Amount).
type GroupedAmountDiffPair struct {
	Left      Transaction   `json:"left"`
	Rights    []Transaction `json:"rights"`
	DiffMinor int64         `json:"diff_minor"`
	Match     *MatchInfo    `json:"match,omitempty"`
}

// GroupedTimingDiffPair is a grouped pair where amounts reconcile within tolerance but
// at least one right date falls outside the date window. DaysDiff is the maximum
// abs(daysBetween) across all rights in the group.
type GroupedTimingDiffPair struct {
	Left     Transaction   `json:"left"`
	Rights   []Transaction `json:"rights"`
	DaysDiff int           `json:"days_diff"`
	Match    *MatchInfo    `json:"match,omitempty"`
}

// ManyToManyMatchedPair is a group-level match where M left transactions reconcile
// against N right transactions sharing the same grouping key.
type ManyToManyMatchedPair struct {
	Lefts  []Transaction `json:"lefts"`
	Rights []Transaction `json:"rights"`
	Match  *MatchInfo    `json:"match,omitempty"`
}

// ManyToManyAmountDiffPair is a group-level match where summed left and right
// amounts differ beyond tolerance. DiffMinor = sum(Lefts.Amount) - sum(Rights.Amount).
type ManyToManyAmountDiffPair struct {
	Lefts     []Transaction `json:"lefts"`
	Rights    []Transaction `json:"rights"`
	DiffMinor int64         `json:"diff_minor"`
	Match     *MatchInfo    `json:"match,omitempty"`
}

// ManyToManyTimingDiffPair is a group-level match where summed amounts reconcile
// within tolerance but at least one cross-side date distance is outside the window.
type ManyToManyTimingDiffPair struct {
	Lefts    []Transaction `json:"lefts"`
	Rights   []Transaction `json:"rights"`
	DaysDiff int           `json:"days_diff"`
	Match    *MatchInfo    `json:"match,omitempty"`
}

// AmbiguousGroupPair identifies competing rows that require manual
// reconciliation. All rows in the group are excluded from further matching.
type AmbiguousGroupPair struct {
	Reference string        `json:"reference"`
	Reason    string        `json:"reason,omitempty"`
	LeftRows  []Transaction `json:"left_rows"`
	Rights    []Transaction `json:"rights"`
}

// SubsetSumMatchedPair is emitted by the subset_sum pass when exactly one subset of
// right-side rows sums to the left row's amount (within tolerance and date window).
// Rights are the specific rows that form the matching subset.
type SubsetSumMatchedPair struct {
	Left   Transaction   `json:"left"`
	Rights []Transaction `json:"rights"`
	Match  *MatchInfo    `json:"match,omitempty"`
}

// SubsetSumAmbiguousPair is emitted by the subset_sum pass when multiple valid subsets
// satisfy the left row's constraints. Alternatives holds up to max_alternatives subsets;
// the right rows they involve are consumed to prevent further conflicting matches.
type SubsetSumAmbiguousPair struct {
	Left         Transaction     `json:"left"`
	Alternatives [][]Transaction `json:"alternatives"`
	// Reason says why the left row was not matched; always
	// "multiple_subsets" today.
	Reason string `json:"reason,omitempty"`
	// AlternativesTruncated is true when more valid subsets exist than the
	// max_alternatives reported in Alternatives.
	AlternativesTruncated bool `json:"alternatives_truncated,omitempty"`
	// AlternativeMatches explains each alternative (amount and date deltas,
	// agreeing keys), index-aligned with Alternatives.
	AlternativeMatches []*MatchInfo `json:"alternative_matches,omitempty"`
}

// SubsetSumSkippedPair is emitted by the subset_sum pass when the search was not
// attempted or aborted. Reason is one of "candidate_limit_exceeded" or "timeout".
// The left row remains unmatched; right-side candidates are not consumed.
type SubsetSumSkippedPair struct {
	Left   Transaction `json:"left"`
	Reason string      `json:"reason"`
}

// DuplicateGroup is a set of transactions in the same source sharing the same reference.
type DuplicateGroup struct {
	Source       string        `json:"source"`
	Reference    string        `json:"reference"`
	Transactions []Transaction `json:"transactions"`
}

// Summary holds aggregate counts, match rate, and monetary totals for a reconciliation run.
type Summary struct {
	// ResultMode is the emission mode applied to this run: "all", "exceptions_only",
	// or "summary_only". Empty means "all" (the default, backward-compatible behavior).
	ResultMode string `json:"result_mode,omitempty"`
	// Currency is the base currency for all monetary totals in this summary.
	// Empty when all transactions had an empty currency field.
	Currency string `json:"currency,omitempty"`
	// RunID is the telemetry run identifier. Empty when telemetry was not active.
	RunID string `json:"run_id,omitempty"`

	// Row counts
	TotalLeft       int     `json:"total_left"`
	TotalRight      int     `json:"total_right"`
	MatchedCount    int     `json:"matched"`
	UnmatchedLeft   int     `json:"unmatched_left"`
	UnmatchedRight  int     `json:"unmatched_right"`
	AmountDiffCount int     `json:"amount_diff_count"`
	TimingDiffCount int     `json:"timing_diff_count"`
	DuplicateCount  int     `json:"duplicate_count"` // total transactions across all duplicate groups, not group count
	MatchRatePct    float64 `json:"match_rate_pct"`
	// ReconciledRatePct is (matched + amount_diff + timing_diff + grouped variants) / total.
	// MatchRatePct only counts exact 1-to-1 matches; use this field for the full picture.
	// Note: one_to_many passes inflate total_right (N rights per left), so a fully-reconciled
	// grouped dataset may report a sub-100% reconciled_rate_pct. many_to_many counts one
	// reconciled group event for M+N rows. These grouped rates are expected.
	ReconciledRatePct float64 `json:"reconciled_rate_pct"`

	// Grouped match counts (one_to_many pass). Omitted when zero.
	GroupedMatchedCount    int `json:"grouped_matched_count,omitempty"`
	GroupedAmountDiffCount int `json:"grouped_amount_diff_count,omitempty"`
	GroupedTimingDiffCount int `json:"grouped_timing_diff_count,omitempty"`
	// Many-to-many grouped match counts. Omitted when zero.
	ManyToManyMatchedCount    int `json:"many_to_many_matched_count,omitempty"`
	ManyToManyAmountDiffCount int `json:"many_to_many_amount_diff_count,omitempty"`
	ManyToManyTimingDiffCount int `json:"many_to_many_timing_diff_count,omitempty"`
	// AmbiguousGroupCount counts groups of competing rows that require manual review.
	AmbiguousGroupCount int `json:"ambiguous_group_count,omitempty"`
	// SubsetSum match counts (subset_sum pass). Omitted when zero.
	SubsetSumMatchedCount     int `json:"subset_sum_matched_count,omitempty"`
	SubsetSumAmbiguousCount   int `json:"subset_sum_ambiguous_count,omitempty"`
	SubsetSumSkippedCount     int `json:"subset_sum_skipped_count,omitempty"`
	FinancialEffectMatchCount int `json:"financial_effect_match_count,omitempty"`
	FinancialEffectDiffCount  int `json:"financial_effect_diff_count,omitempty"`
	FinancialUncheckedCount   int `json:"financial_unchecked_count,omitempty"`
	SettlementMatchCount      int `json:"settlement_match_count,omitempty"`
	SettlementDiffCount       int `json:"settlement_diff_count,omitempty"`

	// Monetary totals (all values in minor units, e.g. cents).
	// These are always populated regardless of --audit mode.
	MatchedAmountLeft    int64 `json:"matched_amount_left"`    // sum of left.Amount for all matched pairs (1-to-1 and grouped)
	MatchedAmountRight   int64 `json:"matched_amount_right"`   // sum of right.Amount for all matched pairs (1-to-1 and grouped)
	UnmatchedAmountLeft  int64 `json:"unmatched_amount_left"`  // sum of Amount for unmatched left transactions
	UnmatchedAmountRight int64 `json:"unmatched_amount_right"` // sum of Amount for unmatched right transactions
	AmountDiffTotal      int64 `json:"amount_diff_total"`      // sum of abs(DiffMinor) across all amount_diff pairs (1-to-1 and grouped)
	// AmbiguousAmountLeft/Right are monetary totals for rows in ambiguous groups.
	// Included in TotalDiscrepancy — they represent value requiring manual review.
	AmbiguousAmountLeft  int64 `json:"ambiguous_amount_left,omitempty"`
	AmbiguousAmountRight int64 `json:"ambiguous_amount_right,omitempty"`
	// TotalDiscrepancy = UnmatchedAmountLeft + UnmatchedAmountRight + AmountDiffTotal
	//                  + AmbiguousAmountLeft + AmbiguousAmountRight
	TotalDiscrepancy int64 `json:"total_discrepancy"`

	// Inputs reports, per source in the run, how many data rows its input
	// held, how many its parser.filter excluded, and how many were skipped
	// because they failed to parse. The left source comes first, then
	// counterparts in pair order. It also says how many rows had an amount
	// rounded and how many lack a currency. The CLI reports it when any source
	// in the run configures parser.filter, parser.on_row_error: skip, or
	// parser.skip_blank_amount, and when any row was rounded or lacks a
	// currency other rows name; it is omitted otherwise.
	Inputs []InputSummary `json:"inputs,omitempty"`

	// Balances reports, per source that configures parser.balance, its
	// opening, movement, and closing balance and whether they agree. The
	// left source comes first, then counterparts in pair order. It is
	// omitted when no source in the run configures parser.balance.
	Balances []BalanceSummary `json:"balances,omitempty"`
}

// Balance check statuses reported in BalanceSummary.Status.
const (
	// BalanceMatch means the closing balance equals opening + movement.
	BalanceMatch = "match"
	// BalanceDiff means the closing balance differs from opening + movement.
	BalanceDiff = "diff"
	// BalanceUnchecked means the cross-check could not run; Reason says why.
	BalanceUnchecked = "unchecked"
)

// Reasons a balance cross-check is unchecked, reported in
// BalanceSummary.Reason.
const (
	BalanceReasonOpeningUnknown  = "opening_unknown"
	BalanceReasonClosingUnknown  = "closing_unknown"
	BalanceReasonMixedCurrencies = "mixed_currencies"
	// BalanceReasonMultipleAccounts means a bank statement file covers more
	// than one account, so its balances cannot be added up into one.
	BalanceReasonMultipleAccounts = "multiple_accounts"
)

// Where a balance came from, reported in BalanceSummary.OpeningFrom and
// ClosingFrom.
const (
	BalanceFromConfig    = "config"
	BalanceFromRunning   = "running_balance"
	BalanceFromStatement = "statement"
)

// BalanceSummary is the statement balance of one source's input for the
// period. All amounts are in minor units. A balance that is not known is
// omitted, never reported as zero.
type BalanceSummary struct {
	Source string `json:"source"`
	// Currency is the currency of the source's rows (currency_col,
	// parser.currency, or the amount's currency symbol, as written when
	// several currencies share it, such as "$"); empty when neither the input
	// nor the config says.
	Currency string `json:"currency,omitempty"`
	// Rows counts the rows whose amounts make up MovementMinor: the rows that
	// entered matching.
	Rows int `json:"rows"`
	// OpeningMinor is the balance before the first row of the period, from
	// parser.balance.opening_minor, the bank statement file (camt.053 OPBD or
	// PRCD, MT940 :60F:), or derived from the running balance.
	OpeningMinor *int64 `json:"opening_minor,omitempty"`
	OpeningFrom  string `json:"opening_from,omitempty"`
	// OpeningRoundedFrom is the opening balance as the bank statement file
	// writes it, set only when it has more decimals than parser.multiplier can
	// hold, so that OpeningMinor is a rounded value.
	OpeningRoundedFrom string `json:"opening_rounded_from,omitempty"`
	// MovementMinor is the sum of the signed amounts of the rows that entered
	// matching. Rows excluded by parser.filter or skipped because they failed
	// to parse are not in it.
	MovementMinor int64 `json:"movement_minor"`
	// ClosingMinor is the balance stated at the end of the period, from
	// parser.balance.closing_minor, the bank statement file (camt.053 CLBD,
	// MT940 :62F:, OFX LEDGERBAL), or the newest running balance.
	ClosingMinor *int64 `json:"closing_minor,omitempty"`
	ClosingFrom  string `json:"closing_from,omitempty"`
	// ClosingRoundedFrom is the same for the closing balance.
	ClosingRoundedFrom string `json:"closing_rounded_from,omitempty"`
	// ComputedClosingMinor is OpeningMinor + MovementMinor, set when the
	// opening balance is known.
	ComputedClosingMinor *int64 `json:"computed_closing_minor,omitempty"`
	// DifferenceMinor is ClosingMinor - ComputedClosingMinor, set when both
	// are known.
	DifferenceMinor *int64 `json:"difference_minor,omitempty"`
	// Status is match, diff, or unchecked; Reason is set when unchecked.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// RunningOrder is the row order the running balance was read in,
	// "oldest_first" or "newest_first"; set when a running-balance column
	// supplied a balance.
	RunningOrder string `json:"running_order,omitempty"`
}

// InputSummary is the row count of one source's input file. RowsKept is the
// number of rows that entered matching: RowsRead - RowsFiltered - RowsSkipped.
type InputSummary struct {
	Source       string `json:"source"`
	RowsRead     int    `json:"rows_read"`
	RowsKept     int    `json:"rows_kept"`
	RowsFiltered int    `json:"rows_filtered"`
	// RowsSkipped counts rows left out because they failed to parse under
	// parser.on_row_error: skip. SkippedRows lists the first
	// MaxSkippedRowsListed of them; RowsSkipped is always the full count.
	RowsSkipped int          `json:"rows_skipped,omitempty"`
	SkippedRows []SkippedRow `json:"skipped_rows,omitempty"`
	// RowsRounded counts kept rows with an amount that had more decimals than
	// parser.multiplier can hold, so its minor units are a rounded value.
	// RoundedRows lists the first MaxRoundedRowsListed rounded cells;
	// RowsRounded is always the full count of rows.
	RowsRounded int          `json:"rows_rounded,omitempty"`
	RoundedRows []RoundedRow `json:"rounded_rows,omitempty"`
	// RowsWithoutCurrency counts kept rows whose currency is blank (no value
	// in parser.currency_col and no parser.currency) while other rows of the
	// run have one. They match rows in any currency and are included in the
	// monetary totals.
	RowsWithoutCurrency int `json:"rows_without_currency,omitempty"`
}

// MaxSkippedRowsListed caps InputSummary.SkippedRows so a file of mostly bad
// rows cannot grow the summary without bound.
const MaxSkippedRowsListed = 100

// MaxRoundedRowsListed caps InputSummary.RoundedRows.
const MaxRoundedRowsListed = 100

// RoundedRow is one amount cell rounded to minor units because it had more
// decimals than parser.multiplier can hold. A row with several such cells has
// one entry for each.
type RoundedRow struct {
	// File is the input file as configured, like Location.File.
	File string `json:"file"`
	// Row is the 1-based physical row in the input file (the header is row
	// 1); for JSON inputs it is the 1-based object number.
	Row int `json:"row"`
	// Sheet is the XLSX worksheet; empty for other formats.
	Sheet string `json:"sheet,omitempty"`
	// Column is the configured column: the amount, debit, credit, financial,
	// or running-balance column.
	Column string `json:"column"`
	// Value is the raw cell value.
	Value string `json:"value"`
}

// SkippedRow is one input row left out of matching because it failed to
// parse.
type SkippedRow struct {
	// File is the input file as configured, like Location.File.
	File string `json:"file"`
	// Row is the 1-based physical row in the input file (the header is row
	// 1); for JSON inputs it is the 1-based object number.
	Row int `json:"row"`
	// Sheet is the XLSX worksheet; empty for other formats.
	Sheet string `json:"sheet,omitempty"`
	// Column is the configured column that failed to parse. A split amount
	// names both columns as "debit_col,credit_col".
	Column string `json:"column"`
	// Value is the raw cell value; empty when the cell was blank.
	Value string `json:"value"`
	// Reason is the parse error, for example `amount column "Amount" is empty`.
	Reason string `json:"reason"`
}

// SourceSummary is the per-counterpart summary payload used by multi-source
// NDJSON results.
type SourceSummary struct {
	Source  string  `json:"source"`
	Summary Summary `json:"summary"`
}

// Result is the full output of a reconciliation run.
type Result struct {
	Schema         string           `json:"schema"`
	RunInfo        *RunInfo         `json:"run_info,omitempty"` // populated by --audit or --auto
	IndexSelection *IndexSelection  `json:"index_selection,omitempty"`
	PairName       string           `json:"pair"`
	LeftSource     string           `json:"left_source"`
	RightSource    string           `json:"right_source"`
	Summary        Summary          `json:"summary"`
	Matched        []MatchedPair    `json:"matched"`
	UnmatchedLeft  []Transaction    `json:"unmatched_left"`
	UnmatchedRight []Transaction    `json:"unmatched_right"`
	AmountDiff     []AmountDiffPair `json:"amount_diff"`
	TimingDiff     []TimingDiffPair `json:"timing_diff"`
	Duplicates     []DuplicateGroup `json:"duplicates"`
	// Grouped slices are populated by the one_to_many pass. Omitted when empty
	// so output remains backwards-compatible for runs without one_to_many.
	GroupedMatched    []GroupedMatchedPair    `json:"grouped_matched,omitempty"`
	GroupedAmountDiff []GroupedAmountDiffPair `json:"grouped_amount_diff,omitempty"`
	GroupedTimingDiff []GroupedTimingDiffPair `json:"grouped_timing_diff,omitempty"`
	// Many-to-many slices are populated by the many_to_many pass. Omitted when empty
	// so output remains backwards-compatible for runs without many_to_many.
	ManyToManyMatched    []ManyToManyMatchedPair    `json:"many_to_many_matched,omitempty"`
	ManyToManyAmountDiff []ManyToManyAmountDiffPair `json:"many_to_many_amount_diff,omitempty"`
	ManyToManyTimingDiff []ManyToManyTimingDiffPair `json:"many_to_many_timing_diff,omitempty"`
	// AmbiguousGroups holds competing rows that require manual reconciliation.
	AmbiguousGroups []AmbiguousGroupPair `json:"ambiguous_groups,omitempty"`
	// SubsetSum slices are populated by the subset_sum pass. Omitted when empty
	// so output remains backwards-compatible for runs without subset_sum.
	SubsetSumMatched       []SubsetSumMatchedPair   `json:"subset_sum_matched,omitempty"`
	SubsetSumAmbiguous     []SubsetSumAmbiguousPair `json:"subset_sum_ambiguous,omitempty"`
	SubsetSumSkipped       []SubsetSumSkippedPair   `json:"subset_sum_skipped,omitempty"`
	FinancialEffectMatches []FinancialEffectFinding `json:"financial_effect_match,omitempty"`
	FinancialEffectDiffs   []FinancialEffectFinding `json:"financial_effect_diff,omitempty"`
	FinancialUnchecked     []FinancialEffectFinding `json:"financial_unchecked,omitempty"`
	SettlementMatches      []SettlementFinding      `json:"settlement_match,omitempty"`
	SettlementDiffs        []SettlementFinding      `json:"settlement_diff,omitempty"`
	// Warnings are non-fatal observations about the run (e.g. empty-currency rows
	// mixed with a non-empty base currency). They never affect matching or totals.
	Warnings []string `json:"warnings,omitempty"`
	// BySource gives a per-counterpart breakdown for 1-N source runs (see
	// ReconcileMultiSource), keyed by counterpart source name. Nil/empty for
	// ordinary single-counterpart runs. Summary above remains the aggregate
	// across all counterparts so single-number consumers are unaffected.
	BySource map[string]Summary `json:"by_source,omitempty"`
}

// ---------------------------------------------------------------------------
// Audit envelope types
// ---------------------------------------------------------------------------

// RunInfo carries provenance metadata for a reconciliation run.
// It is embedded in structured output formats (json, json-stream, ndjson) when
// --audit or --auto is set. It is not populated in the default path.
type RunInfo struct {
	RunID       string         `json:"run_id"`       // 16 hex chars derived from file hashes + timestamp
	Timestamp   time.Time      `json:"timestamp"`    // UTC wall-clock time captured before parsing began
	ToolVersion string         `json:"tool_version"` // set from build -ldflags Version variable
	LeftFile    FileInfo       `json:"left_file"`
	RightFile   FileInfo       `json:"right_file"`
	PairConfig  PairConfigSnap `json:"pair_config"`
	// InferredConfig and InferenceConfidence are populated by --auto so a
	// structured result contains everything needed to reproduce the run.
	InferredConfig      string                      `json:"inferred_config,omitempty"`
	InferenceConfidence []InferenceConfidenceSource `json:"inference_confidence,omitempty"`
}

// InferenceConfidenceSource records the confidence and lead for each mapping
// selected while building an inferred config.
type InferenceConfidenceSource struct {
	Source   string                `json:"source"`
	Mappings []InferenceConfidence `json:"mappings"`
}

// InferenceConfidence records one inferred mapping's selected column and gate metrics.
type InferenceConfidence struct {
	Role       string  `json:"role"`
	Column     string  `json:"column"`
	Confidence float64 `json:"confidence"`
	Lead       float64 `json:"lead"`
}

// FileInfo holds the resolved path, SHA-256 digest, and stat metadata of an input file.
type FileInfo struct {
	Path    string    `json:"path"`
	SHA256  string    `json:"sha256"` // lowercase hex, 64 characters
	Size    int64     `json:"size_bytes"`
	ModTime time.Time `json:"mod_time"`
}

// PairConfigSnap is a read-only snapshot of the pair's matching rules as they were
// applied during this run. Embedding it in the output means an auditor reading the
// file later knows exactly what tolerance and window were in effect.
type PairConfigSnap struct {
	DateWindow           string `json:"date_window"`
	AmountToleranceMinor int64  `json:"amount_tolerance_minor"`
	NameMode             string `json:"name_mode"`
}
