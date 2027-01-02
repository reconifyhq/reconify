//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"encoding/json"
	"io"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// ---------------------------------------------------------------------------
// NDJSONWriter — one tagged JSON envelope per event, immediately written.
// O(1) memory. Crash-safe: each line is independently valid JSON.
// When SetRunInfo is called, it emits a {"type":"run_info",...} line immediately,
// before any match/unmatched events, making it the first line of output.
// ---------------------------------------------------------------------------

type ndjsonWriter struct {
	enc *json.Encoder
	// warningErr is the first error from writing a warning event, which
	// ObserveWarning cannot return. WriteSummary and Flush report it.
	warningErr error
}

func newNDJSONWriter(w io.Writer) *ndjsonWriter {
	return &ndjsonWriter{enc: json.NewEncoder(w)}
}

type ndjsonEnvelope struct {
	Schema string `json:"schema"`
	Type   string `json:"type"`
	Data   any    `json:"data"`
}

func (n *ndjsonWriter) emit(typ string, data any) error {
	return n.enc.Encode(ndjsonEnvelope{Schema: ResultSchemaV1, Type: typ, Data: data})
}

// SetRunInfo emits the run_info line immediately as the first line of output.
// Implements RunInfoSetter. Must be called before ReconcileStreaming begins parsing.
func (n *ndjsonWriter) SetRunInfo(info RunInfo) error {
	return n.emit("run_info", info)
}

// SetIndexSelection emits the selection after run_info when audit mode is
// enabled, and as the first metadata event otherwise.
func (n *ndjsonWriter) SetIndexSelection(selection IndexSelection) error {
	return n.emit("index_selection", selection)
}

func (n *ndjsonWriter) WriteMatch(pair MatchedPair) error         { return n.emit("match", pair) }
func (n *ndjsonWriter) WriteAmountDiff(pair AmountDiffPair) error { return n.emit("amount_diff", pair) }
func (n *ndjsonWriter) WriteTimingDiff(pair TimingDiffPair) error { return n.emit("timing_diff", pair) }
func (n *ndjsonWriter) WriteUnmatched(tx Transaction, side string) error {
	return n.emit("unmatched_"+side, tx)
}
func (n *ndjsonWriter) WriteDuplicate(group DuplicateGroup) error { return n.emit("duplicate", group) }
func (n *ndjsonWriter) WriteSummary(s Summary) error {
	if n.warningErr != nil {
		return n.warningErr
	}
	return n.emit("summary", s)
}
func (n *ndjsonWriter) Flush() error { return n.warningErr }

// ObserveWarning emits one warning line for a warning about the input data.
// Implements WarningObserver.
func (n *ndjsonWriter) ObserveWarning(warning Warning) {
	if !warning.DescribesInput() {
		return
	}
	if err := n.emit("warning", warning); err != nil && n.warningErr == nil {
		n.warningErr = err
	}
}

// WriteSourceSummary emits one source_summary line per counterpart for 1-N
// source runs. Implements SourceBreakdownWriter.
func (n *ndjsonWriter) WriteSourceSummary(sourceName string, s Summary) error {
	return n.emit("source_summary", SourceSummary{Source: sourceName, Summary: s})
}

// GroupedEventWriter implementation — one tagged line per event.
func (n *ndjsonWriter) WriteGroupedMatch(pair GroupedMatchedPair) error {
	return n.emit(eventGroupedMatch, pair)
}
func (n *ndjsonWriter) WriteGroupedAmountDiff(pair GroupedAmountDiffPair) error {
	return n.emit(keyGroupedAmountDiff, pair)
}
func (n *ndjsonWriter) WriteGroupedTimingDiff(pair GroupedTimingDiffPair) error {
	return n.emit(keyGroupedTimingDiff, pair)
}
func (n *ndjsonWriter) WriteAmbiguousGroup(pair AmbiguousGroupPair) error {
	return n.emit(eventAmbiguousGroup, pair)
}

// ManyToManyEventWriter implementation — one tagged line per event.
func (n *ndjsonWriter) WriteManyToManyMatch(pair ManyToManyMatchedPair) error {
	return n.emit(eventManyToManyMatch, pair)
}
func (n *ndjsonWriter) WriteManyToManyAmountDiff(pair ManyToManyAmountDiffPair) error {
	return n.emit(keyManyToManyAmountDiff, pair)
}
func (n *ndjsonWriter) WriteManyToManyTimingDiff(pair ManyToManyTimingDiffPair) error {
	return n.emit(keyManyToManyTimingDiff, pair)
}

// SubsetSumEventWriter implementation — one tagged line per event.
func (n *ndjsonWriter) WriteSubsetSumMatch(pair SubsetSumMatchedPair) error {
	return n.emit(eventSubsetSumMatch, pair)
}
func (n *ndjsonWriter) WriteSubsetSumAmbiguous(pair SubsetSumAmbiguousPair) error {
	return n.emit(eventSubsetSumAmbiguous, pair)
}
func (n *ndjsonWriter) WriteSubsetSumSkipped(pair SubsetSumSkippedPair) error {
	return n.emit(eventSubsetSumSkipped, pair)
}

func (n *ndjsonWriter) WriteFinancialEffectMatch(f FinancialEffectFinding) error {
	return n.emit("financial_effect_match", f)
}
func (n *ndjsonWriter) WriteFinancialEffectDiff(f FinancialEffectFinding) error {
	return n.emit("financial_effect_diff", f)
}
func (n *ndjsonWriter) WriteFinancialUnchecked(f FinancialEffectFinding) error {
	return n.emit("financial_unchecked", f)
}
func (n *ndjsonWriter) WriteSettlementMatch(f SettlementFinding) error {
	return n.emit("settlement_match", f)
}
func (n *ndjsonWriter) WriteSettlementDiff(f SettlementFinding) error {
	return n.emit("settlement_diff", f)
}
