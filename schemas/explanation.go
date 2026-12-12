package schemas

import (
	_ "embed"

	"github.com/reconifyhq/reconify/engine/domain"
)

// ExplanationSchemaV1 is the stable identifier emitted by reconify explain.
const ExplanationSchemaV1 = "reconify.engine.explanation.v1"

// Explanation is a deterministic summary of a completed reconciliation result.
type Explanation struct {
	Schema   string                    `json:"schema"`
	Summary  domain.Summary            `json:"summary"`
	BySource map[string]domain.Summary `json:"by_source,omitempty"`
	Findings []Finding                 `json:"findings"`
	// Passes counts, per pipeline pass, the match and difference events
	// present in the result. Omitted when no event carries match details
	// (results written before 0.9, or summary_only results).
	Passes          []PassFinding `json:"passes,omitempty"`
	TopExceptions   []Exception   `json:"top_exceptions"`
	ExceptionsTotal int           `json:"exceptions_total"`
	Truncated       bool          `json:"truncated"`
}

// Finding is a deterministic count for one result event category.
type Finding struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
}

// PassFinding counts the events one pass produced.
type PassFinding struct {
	Pass       string `json:"pass"`
	PassIndex  int    `json:"pass_index"`
	Matched    int    `json:"matched"`
	AmountDiff int    `json:"amount_diff"`
	TimingDiff int    `json:"timing_diff"`
}

// Exception is one bounded exception event copied from the source result.
// Reason is a short deterministic description of how the rows were paired,
// present when the event carries match details.
type Exception struct {
	Type   string                 `json:"type"`
	Reason string                 `json:"reason,omitempty"`
	Data   map[string]interface{} `json:"data"`
}

//go:generate go run ../cmd/generate-explanation-schema -output reconify.engine.explanation.v1.json

//go:embed reconify.engine.explanation.v1.json
var explanationSchemaV1 []byte

// ExplanationV1 returns a copy of the published explanation schema.
func ExplanationV1() []byte { return append([]byte(nil), explanationSchemaV1...) }
