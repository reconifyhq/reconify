package output_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	. "github.com/reconifyhq/reconify/engine/output"
)

// writeEveryGroupEvent sends one event of each grouped, many-to-many, and
// subset_sum kind through the filtered writer.
func writeEveryGroupEvent(t *testing.T, w ResultWriter) {
	t.Helper()
	l, r := testTx("l1"), []Transaction{testTx("r1"), testTx("r2")}
	gw := w.(GroupedEventWriter)
	mw := w.(ManyToManyEventWriter)
	sw := w.(SubsetSumEventWriter)
	for _, err := range []error{
		gw.WriteGroupedMatch(GroupedMatchedPair{Left: l, Rights: r}),
		gw.WriteGroupedAmountDiff(GroupedAmountDiffPair{Left: l, Rights: r, DiffMinor: 1}),
		gw.WriteGroupedTimingDiff(GroupedTimingDiffPair{Left: l, Rights: r, DaysDiff: 1}),
		gw.WriteAmbiguousGroup(AmbiguousGroupPair{Reference: "x", LeftRows: []Transaction{l}, Rights: r}),
		mw.WriteManyToManyMatch(ManyToManyMatchedPair{Lefts: []Transaction{l}, Rights: r}),
		mw.WriteManyToManyAmountDiff(ManyToManyAmountDiffPair{Lefts: []Transaction{l}, Rights: r, DiffMinor: 1}),
		mw.WriteManyToManyTimingDiff(ManyToManyTimingDiffPair{Lefts: []Transaction{l}, Rights: r, DaysDiff: 1}),
		sw.WriteSubsetSumMatch(SubsetSumMatchedPair{Left: l, Rights: r}),
		sw.WriteSubsetSumAmbiguous(SubsetSumAmbiguousPair{Left: l, Alternatives: [][]Transaction{r}}),
		sw.WriteSubsetSumSkipped(SubsetSumSkippedPair{Left: l, Reason: "timeout"}),
		w.WriteSummary(Summary{}),
		w.Flush(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestCSVAndTableGroupEventsFollowResultMode checks that csv and table apply
// --result-mode to group events the way ndjson does: exceptions_only drops
// clean matches but keeps diffs, ambiguous groups, and skipped searches, and
// summary_only drops every item event. No unsupported-format warning fires.
func TestCSVAndTableGroupEventsFollowResultMode(t *testing.T) {
	cleanMatches := []string{"grouped_match", "many_to_many_match", "subset_sum_match"}
	exceptions := []string{"grouped_amount_diff", "grouped_timing_diff", "ambiguous_group",
		"many_to_many_amount_diff", "many_to_many_timing_diff", "subset_sum_ambiguous", "subset_sum_skipped"}

	modes := []struct {
		mode    config.ResultMode
		present []string
		absent  []string
	}{
		{config.ResultModeAll, append(append([]string{}, cleanMatches...), exceptions...), nil},
		{config.ResultModeExceptionsOnly, exceptions, cleanMatches},
		{config.ResultModeSummaryOnly, nil, append(append([]string{}, cleanMatches...), exceptions...)},
	}
	for _, format := range []string{"csv", "table", "ndjson"} {
		for _, tc := range modes {
			t.Run(format+"/"+string(tc.mode), func(t *testing.T) {
				var buf bytes.Buffer
				inner, err := NewResultWriter(format, &buf)
				if err != nil {
					t.Fatal(err)
				}
				rec := &warningRecorder{}
				writeEveryGroupEvent(t, WrapWithResultModeAndWarnings(inner, tc.mode, "", rec))

				if len(rec.warnings) != 0 {
					t.Errorf("warnings = %v, want none", rec.warnings)
				}
				// Event names are matched at a row start (csv/table) or as a
				// JSON type tag (ndjson); "match" is a prefix of other names.
				for _, name := range tc.present {
					if !hasEvent(buf.String(), name) {
						t.Errorf("%s output missing %s", format, name)
					}
				}
				for _, name := range tc.absent {
					if hasEvent(buf.String(), name) {
						t.Errorf("%s output contains suppressed %s", format, name)
					}
				}
			})
		}
	}
}

func hasEvent(out, name string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, name+",") || strings.HasPrefix(line, name+" ") || strings.Contains(line, `"type":"`+name+`"`) {
			return true
		}
	}
	return false
}
