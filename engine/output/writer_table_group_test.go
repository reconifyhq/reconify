//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"bytes"
	"strings"
	"testing"

	. "github.com/reconifyhq/reconify/engine/domain"
)

func renderTable(t *testing.T, fill func(w *tableWriter)) []string {
	t.Helper()
	var buf bytes.Buffer
	w := newTableWriter(&buf)
	fill(w)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
}

func assertTableRow(t *testing.T, line string, want []string) {
	t.Helper()
	joined := strings.Join(strings.Fields(line), " ")
	for _, part := range want {
		if !strings.Contains(joined, part) {
			t.Errorf("row %q missing %q", joined, part)
		}
	}
}

func TestTableWriterWithoutGroupEventsKeepsHeaderAndRows(t *testing.T) {
	lines := renderTable(t, func(w *tableWriter) {
		_ = w.WriteMatch(MatchedPair{Left: groupTx("l1", 100), Right: groupTx("r1", 100)})
	})
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "TYPE") || !strings.HasSuffix(strings.TrimSpace(lines[0]), "NOTE") {
		t.Fatalf("table = %q", lines)
	}
	if strings.Contains(lines[1], "rights=") {
		t.Fatalf("one-to-one row looks like a group row: %q", lines[1])
	}
}

func TestTableWriterGroupedEvents(t *testing.T) {
	left := groupTx("l1", 10000)
	rights := []Transaction{groupTx("r1", 6000), groupTx("r2", 3000), groupTx("r3", 1000)}
	lines := renderTable(t, func(w *tableWriter) {
		_ = w.WriteGroupedMatch(GroupedMatchedPair{Left: left, Rights: rights})
		_ = w.WriteGroupedAmountDiff(GroupedAmountDiffPair{Left: left, Rights: rights[:2], DiffMinor: 1000})
		_ = w.WriteGroupedTimingDiff(GroupedTimingDiffPair{Left: left, Rights: rights, DaysDiff: 4})
		_ = w.WriteAmbiguousGroup(AmbiguousGroupPair{Reference: "INV-1", LeftRows: []Transaction{left, groupTx("l2", 5)}, Rights: rights[:1]})
	})
	if len(lines) != 5 {
		t.Fatalf("lines = %d, want header + 4:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	assertTableRow(t, lines[1], []string{"grouped_match", "l1", "2024-01-02", "10000", "INV-1", "3 rights", "rights=r1;r2;r3"})
	assertTableRow(t, lines[2], []string{"grouped_amount_diff", "2 rights", "9000", "rights=r1;r2", "diff=1000"})
	assertTableRow(t, lines[3], []string{"grouped_timing_diff", "3 rights", "days=4"})
	assertTableRow(t, lines[4], []string{"ambiguous_group", "2 lefts", "10005", "1 right", "lefts=l1;l2"})
}

func TestTableWriterManyToManyAndSubsetSumEvents(t *testing.T) {
	left := groupTx("l1", 100)
	lefts := []Transaction{groupTx("l1", 700), groupTx("l2", 300)}
	rights := []Transaction{groupTx("r1", 600), groupTx("r2", 400)}
	lines := renderTable(t, func(w *tableWriter) {
		_ = w.WriteManyToManyMatch(ManyToManyMatchedPair{Lefts: lefts, Rights: rights})
		_ = w.WriteManyToManyAmountDiff(ManyToManyAmountDiffPair{Lefts: lefts, Rights: rights[:1], DiffMinor: 400})
		_ = w.WriteManyToManyTimingDiff(ManyToManyTimingDiffPair{Lefts: lefts, Rights: rights, DaysDiff: 2})
		_ = w.WriteSubsetSumMatch(SubsetSumMatchedPair{Left: left, Rights: rights})
		_ = w.WriteSubsetSumAmbiguous(SubsetSumAmbiguousPair{
			Left: left, Reason: "multiple_subsets", AlternativesTruncated: true,
			Alternatives: [][]Transaction{{rights[0], rights[1]}, {rights[0]}},
		})
		_ = w.WriteSubsetSumSkipped(SubsetSumSkippedPair{Left: left, Reason: "timeout"})
	})
	if len(lines) != 7 {
		t.Fatalf("lines = %d, want header + 6:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	assertTableRow(t, lines[1], []string{"many_to_many_match", "2 lefts", "1000", "2 rights", "rights=r1;r2", "lefts=l1;l2"})
	assertTableRow(t, lines[2], []string{"many_to_many_amount_diff", "1 right", "600", "diff=400"})
	assertTableRow(t, lines[3], []string{"many_to_many_timing_diff", "days=2"})
	assertTableRow(t, lines[4], []string{"subset_sum_match", "l1", "2 rights", "rights=r1;r2"})
	assertTableRow(t, lines[5], []string{"subset_sum_ambiguous", "2 alternatives", "alternatives=r1;r2|r1", "reason=multiple_subsets,alternatives_truncated"})
	assertTableRow(t, lines[6], []string{"subset_sum_skipped", "l1", "reason=timeout"})
}
