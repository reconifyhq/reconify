//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"bytes"
	"encoding/csv"
	"reflect"
	"strings"
	"testing"
	"time"

	. "github.com/reconifyhq/reconify/engine/domain"
)

func groupTx(id string, amount int64) Transaction {
	return Transaction{
		ID: id, Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), Amount: amount,
		Currency: "USD", Reference: "INV-1", Name: "Acme", GroupKey: "GK-" + id, SettlementKey: "B7",
	}
}

func csvRecords(t *testing.T, w *csvWriter, buf *bytes.Buffer) []map[string]string {
	t.Helper()
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, rec := range records[1:] {
		if len(rec) != len(csvHeader) {
			t.Fatalf("row has %d cells, header has %d", len(rec), len(csvHeader))
		}
		row := map[string]string{}
		for i, name := range records[0] {
			row[name] = rec[i]
		}
		out = append(out, row)
	}
	return out
}

func mustWrite(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCSVHeaderAppendsNewColumnsAtTheEnd(t *testing.T) {
	want := []string{"group_key", "left_count", "right_count", "left_ids", "right_ids",
		"left_total_minor", "right_total_minor", "group_reason", "alternative_count",
		"rows_rounded", "rounded_column", "rounded_value", "rows_without_currency"}
	if got := csvHeader[csvGroup:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("trailing columns = %v, want %v", got, want)
	}
	if csvHeader[csvRowsRounded] != "rows_rounded" || csvHeader[csvNoCurrency] != "rows_without_currency" {
		t.Fatalf("offsets point at %q and %q", csvHeader[csvRowsRounded], csvHeader[csvNoCurrency])
	}
	if csvHeader[csvGroup-1] != "balance_reason" {
		t.Fatalf("column before group columns = %q, existing order changed", csvHeader[csvGroup-1])
	}
	if csvHeader[0] != "type" || csvHeader[1] != "left_id" || csvHeader[13] != "diff_minor" {
		t.Fatalf("leading columns changed: %v", csvHeader[:15])
	}
}

func TestCSVWriterWithoutGroupEventsLeavesGroupColumnsEmpty(t *testing.T) {
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t,
		w.WriteMatch(MatchedPair{Left: groupTx("l1", 100), Right: groupTx("r1", 100)}),
		w.WriteSummary(Summary{MatchedCount: 1}),
	)
	for _, row := range csvRecords(t, w, &buf) {
		for _, col := range csvHeader[csvGroup:] {
			if row[col] != "" {
				t.Errorf("%s row has %s = %q, want empty", row["type"], col, row[col])
			}
		}
	}
}

func TestCSVWriterGroupedEvents(t *testing.T) {
	left := groupTx("l1", 10000)
	rights := []Transaction{groupTx("r1", 6000), groupTx("r2", 3000), groupTx("r3", 1000)}
	match := &MatchInfo{Pass: "one_to_many", Keys: []string{"reference", "amount", "date"}}

	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t,
		w.WriteGroupedMatch(GroupedMatchedPair{Left: left, Rights: rights, Match: match}),
		w.WriteGroupedAmountDiff(GroupedAmountDiffPair{Left: left, Rights: rights[:2], DiffMinor: 1000, Match: match}),
		w.WriteGroupedTimingDiff(GroupedTimingDiffPair{Left: left, Rights: rights, DaysDiff: 4, Match: &MatchInfo{Keys: []string{"group_key"}}}),
		w.WriteAmbiguousGroup(AmbiguousGroupPair{Reference: "=INV-9", LeftRows: []Transaction{left, groupTx("l2", 5)}, Rights: rights[:1]}),
	)
	rows := csvRecords(t, w, &buf)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}

	m := rows[0]
	for col, want := range map[string]string{
		"type": "grouped_match", "left_id": "l1", "left_amount_minor": "10000", "left_ref": "INV-1",
		"right_id": "", "right_amount_minor": "", "diff_minor": "", "days_diff": "",
		"group_key": "INV-1", "left_count": "1", "right_count": "3", "left_ids": "l1",
		"right_ids": "r1;r2;r3", "left_total_minor": "10000", "right_total_minor": "10000",
		"group_reason": "", "alternative_count": "",
	} {
		if m[col] != want {
			t.Errorf("grouped_match %s = %q, want %q", col, m[col], want)
		}
	}
	if d := rows[1]; d["type"] != "grouped_amount_diff" || d["diff_minor"] != "1000" || d["right_ids"] != "r1;r2" || d["right_total_minor"] != "9000" {
		t.Errorf("grouped_amount_diff row = %v", d)
	}
	if d := rows[2]; d["type"] != "grouped_timing_diff" || d["days_diff"] != "4" || d["group_key"] != "GK-l1" {
		t.Errorf("grouped_timing_diff row = %v", d)
	}
	a := rows[3]
	if a["type"] != "ambiguous_group" || a["left_id"] != "" || a["left_ids"] != "l1;l2" || a["left_count"] != "2" ||
		a["right_ids"] != "r1" || a["group_key"] != "'=INV-9" {
		t.Errorf("ambiguous_group row = %v", a)
	}
}

func TestCSVWriterManyToManyEvents(t *testing.T) {
	lefts := []Transaction{groupTx("l1", 700), groupTx("l2", 300)}
	rights := []Transaction{groupTx("r1", 600), groupTx("r2", 300)}
	match := &MatchInfo{Keys: []string{"settlement_key", "amount"}}

	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t,
		w.WriteManyToManyMatch(ManyToManyMatchedPair{Lefts: lefts, Rights: rights[:1], Match: match}),
		w.WriteManyToManyAmountDiff(ManyToManyAmountDiffPair{Lefts: lefts, Rights: rights, DiffMinor: 100, Match: match}),
		w.WriteManyToManyTimingDiff(ManyToManyTimingDiffPair{Lefts: lefts, Rights: rights, DaysDiff: 2, Match: match}),
	)
	rows := csvRecords(t, w, &buf)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	for i, wantType := range []string{"many_to_many_match", "many_to_many_amount_diff", "many_to_many_timing_diff"} {
		r := rows[i]
		if r["type"] != wantType || r["left_id"] != "" || r["left_ids"] != "l1;l2" || r["left_count"] != "2" ||
			r["left_total_minor"] != "1000" || r["group_key"] != "B7" {
			t.Errorf("row %d = %v", i, r)
		}
	}
	if rows[1]["diff_minor"] != "100" || rows[1]["right_ids"] != "r1;r2" || rows[1]["right_total_minor"] != "900" {
		t.Errorf("amount diff row = %v", rows[1])
	}
	if rows[2]["days_diff"] != "2" {
		t.Errorf("timing diff row = %v", rows[2])
	}
}

func TestCSVWriterSubsetSumEvents(t *testing.T) {
	left := groupTx("l1", 100)
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t,
		w.WriteSubsetSumMatch(SubsetSumMatchedPair{Left: left, Rights: []Transaction{groupTx("r1", 60), groupTx("r2", 40)}, Match: &MatchInfo{Keys: []string{"amount", "date"}}}),
		w.WriteSubsetSumAmbiguous(SubsetSumAmbiguousPair{
			Left:         left,
			Alternatives: [][]Transaction{{groupTx("r1", 60), groupTx("r2", 40)}, {groupTx("r1", 60), groupTx("r3", 40)}},
			Reason:       "multiple_subsets", AlternativesTruncated: true,
		}),
		w.WriteSubsetSumSkipped(SubsetSumSkippedPair{Left: left, Reason: "candidate_limit_exceeded"}),
	)
	rows := csvRecords(t, w, &buf)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if r := rows[0]; r["type"] != "subset_sum_match" || r["right_ids"] != "r1;r2" || r["right_total_minor"] != "100" || r["group_key"] != "" || r["left_id"] != "l1" {
		t.Errorf("subset_sum_match row = %v", r)
	}
	r := rows[1]
	if r["type"] != "subset_sum_ambiguous" || r["right_ids"] != "r1;r2|r1;r3" || r["alternative_count"] != "2" ||
		r["right_count"] != "3" || r["right_total_minor"] != "" || r["group_reason"] != "multiple_subsets,alternatives_truncated" {
		t.Errorf("subset_sum_ambiguous row = %v", r)
	}
	if r := rows[2]; r["type"] != "subset_sum_skipped" || r["group_reason"] != "candidate_limit_exceeded" || r["right_count"] != "0" || r["right_ids"] != "" || r["left_id"] != "l1" {
		t.Errorf("subset_sum_skipped row = %v", r)
	}
}

func TestCSVWriterGroupEventsSanitizeUserStrings(t *testing.T) {
	left := groupTx("=l1", 10)
	left.Reference = "@evil"
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t, w.WriteGroupedMatch(GroupedMatchedPair{
		Left: left, Rights: []Transaction{groupTx("+r1", 10), groupTx("r2", 0)},
		Match: &MatchInfo{Keys: []string{"reference"}},
	}))
	r := csvRecords(t, w, &buf)[0]
	for col, want := range map[string]string{
		"left_ref": "'@evil", "group_key": "'@evil", "left_ids": "'=l1", "right_ids": "'+r1;r2",
	} {
		if r[col] != want {
			t.Errorf("%s = %q, want %q", col, r[col], want)
		}
	}
}

func TestCSVWriterGroupEventsWriteHeaderOnce(t *testing.T) {
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	mustWrite(t,
		w.WriteSubsetSumSkipped(SubsetSumSkippedPair{Left: groupTx("l1", 1), Reason: "timeout"}),
		w.WriteSubsetSumSkipped(SubsetSumSkippedPair{Left: groupTx("l2", 1), Reason: "timeout"}),
		w.Flush(),
	)
	if n := strings.Count(buf.String(), "type,left_id,"); n != 1 {
		t.Fatalf("header written %d times, want 1", n)
	}
}

func TestCSVAndTableImplementGroupInterfaces(t *testing.T) {
	for _, format := range []string{"csv", "table"} {
		w, err := NewResultWriter(format, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := w.(GroupedEventWriter); !ok {
			t.Errorf("%s does not implement GroupedEventWriter", format)
		}
		if _, ok := w.(ManyToManyEventWriter); !ok {
			t.Errorf("%s does not implement ManyToManyEventWriter", format)
		}
		if _, ok := w.(SubsetSumEventWriter); !ok {
			t.Errorf("%s does not implement SubsetSumEventWriter", format)
		}
	}
}
