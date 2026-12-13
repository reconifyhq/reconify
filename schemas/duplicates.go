package schemas

import (
	_ "embed"

	"github.com/reconifyhq/reconify/engine/domain"
)

// DuplicatesSchemaV1 is the stable identifier emitted by reconify duplicates.
const DuplicatesSchemaV1 = "reconify.engine.duplicates.v1"

// Duplicate rules. A group is exact_key when every row shares the exact key,
// and fuzzy when at least one row joined it through the fuzzy rule.
const (
	DuplicateRuleExactKey = "exact_key"
	DuplicateRuleFuzzy    = "fuzzy"
)

// Duplicates is the report of a single-source duplicate scan.
type Duplicates struct {
	Schema string `json:"schema"`
	// Source is the configured source name, or "input" for --auto.
	Source string `json:"source"`
	// File is the scanned input as configured or passed.
	File     string             `json:"file"`
	Rules    DuplicateRules     `json:"rules"`
	Summary  DuplicatesSummary  `json:"summary"`
	Groups   []DuplicateFinding `json:"groups"`
	Warnings []string           `json:"warnings,omitempty"`
}

// DuplicateRules records the rules the scan applied. A nil rule was not run.
type DuplicateRules struct {
	Exact *ExactDuplicateRule `json:"exact,omitempty"`
	Fuzzy *FuzzyDuplicateRule `json:"fuzzy,omitempty"`
}

// ExactDuplicateRule groups rows whose key column values are identical.
type ExactDuplicateRule struct {
	// Column is the key column: the parser's group_col, else its ref_col.
	Column string `json:"column"`
}

// FuzzyDuplicateRule groups rows with the same sign, amounts within the
// tolerance, dates within the window, and counterparty names at least as
// similar as the threshold. Every row of a fuzzy group lies within the
// tolerance and the window of every other row.
type FuzzyDuplicateRule struct {
	NameColumn           string  `json:"name_column"`
	AmountToleranceMinor int64   `json:"amount_tolerance_minor"`
	DateWindowDays       int     `json:"date_window_days"`
	NameThreshold        float64 `json:"name_threshold"`
	// MaxCandidates bounds the rows each row is compared with.
	MaxCandidates int `json:"max_candidates"`
}

// DuplicatesSummary counts the scan's findings.
type DuplicatesSummary struct {
	RowsScanned int `json:"rows_scanned"`
	Groups      int `json:"groups"`
	ExactGroups int `json:"exact_groups"`
	FuzzyGroups int `json:"fuzzy_groups"`
	// DuplicateRows counts rows beyond the first of each group.
	DuplicateRows int `json:"duplicate_rows"`
	// DuplicateAmountMinor sums the amounts of those rows: what was paid more
	// than once, signed, in minor units.
	DuplicateAmountMinor int64 `json:"duplicate_amount_minor"`
	// CandidateLimitHits counts rows whose fuzzy comparisons stopped at
	// max_candidates; a non-zero value means some pairs were not compared.
	CandidateLimitHits int `json:"candidate_limit_hits"`
}

// DuplicateFinding is one group of rows that look like the same payment.
type DuplicateFinding struct {
	Rule string `json:"rule"`
	// Score is 1 for exact_key groups. For fuzzy groups it is the lowest
	// name similarity among the links that joined the group.
	Score float64 `json:"score"`
	// Key is the shared key value of an exact_key group.
	Key              string `json:"key,omitempty"`
	AmountDeltaMinor int64  `json:"amount_delta_minor"`
	DateDeltaDays    int    `json:"date_delta_days"`
	// Transactions are in file order; each carries its location.
	Transactions []domain.Transaction `json:"transactions"`
}

//go:generate go run ../cmd/generate-duplicates-schema -output reconify.engine.duplicates.v1.json

// duplicatesSchemaV1 is the checked-in schema served by the CLI.
//
//go:embed reconify.engine.duplicates.v1.json
var duplicatesSchemaV1 []byte

// DuplicatesV1 returns a copy of the published duplicates schema document.
func DuplicatesV1() []byte {
	return append([]byte(nil), duplicatesSchemaV1...)
}
