package explain

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/schemas"
)

func TestExplainJSONBoundsExceptions(t *testing.T) {
	result := domain.Result{
		Schema:        schemas.ResultSchemaV1,
		Summary:       domain.Summary{MatchedCount: 3, UnmatchedLeft: 2, AmountDiffCount: 1, TotalDiscrepancy: 15},
		UnmatchedLeft: []domain.Transaction{{ID: "left-1"}, {ID: "left-2"}},
		AmountDiff:    []domain.AmountDiffPair{{Left: domain.Transaction{ID: "left-3"}, DiffMinor: 15}},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Explain(bytes.NewReader(data), Options{TopN: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != schemas.ExplanationSchemaV1 || got.Summary.UnmatchedLeft != 2 {
		t.Fatalf("unexpected explanation: %+v", got)
	}
	if got.ExceptionsTotal != 3 || len(got.TopExceptions) != 2 || !got.Truncated {
		t.Fatalf("unexpected exception bounds: %+v", got)
	}
	if got.TopExceptions[0].Type != "unmatched_left" {
		t.Fatalf("first type = %q", got.TopExceptions[0].Type)
	}
}

func TestExplainNDJSONIncludesGroupedAndSourceEvents(t *testing.T) {
	lines := []string{
		`{"schema":"reconify.engine.result.v1","type":"grouped_amount_diff","data":{"diff_minor":7}}`,
		`{"type":"source_summary","data":{"source":"stripe","summary":{"amount_diff_count":1}}}`,
		`{"type":"summary","data":{"grouped_amount_diff_count":1,"amount_diff_count":1}}`,
	}
	got, err := Explain(strings.NewReader(strings.Join(lines, "\n")+"\n"), Options{TopN: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got.BySource["stripe"].AmountDiffCount != 1 || got.TopExceptions[0].Type != "grouped_amount_diff" {
		t.Fatalf("unexpected NDJSON explanation: %+v", got)
	}
}

func TestExplainRejectsMalformedNDJSON(t *testing.T) {
	_, err := Explain(strings.NewReader(`{"type":"summary","data":`), Options{TopN: 10})
	if err == nil {
		t.Fatal("expected malformed NDJSON error")
	}
}

func TestExplainAcceptsLegacyJSONWithoutSchema(t *testing.T) {
	got, err := Explain(strings.NewReader(`{"summary":{"matched":2},"matched":[]}`), Options{TopN: 0})
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary.MatchedCount != 2 {
		t.Fatalf("matched = %d", got.Summary.MatchedCount)
	}
}

func TestExplainRetainsSuppressedExceptionCounts(t *testing.T) {
	result := domain.Result{Summary: domain.Summary{UnmatchedLeft: 2, AmountDiffCount: 1}}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Explain(bytes.NewReader(data), Options{TopN: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got.ExceptionsTotal != 3 || !got.Truncated || len(got.TopExceptions) != 0 {
		t.Fatalf("unexpected summary-only explanation: %+v", got)
	}
}

func TestExplainReportsPassesAndMatchReasons(t *testing.T) {
	score := 0.75
	result := `{"summary":{"matched":2,"amount_diff_count":1},
"matched":[
 {"left":{"id":"l-1"},"right":{"id":"r-1"},"match":{"pass":"reference_one_to_one","pass_index":0,"keys":["reference","amount","date"],"amount_delta_minor":0,"date_delta_days":0}},
 {"left":{"id":"l-2"},"right":{"id":"r-2"},"match":{"pass":"name_tokens_one_to_one","pass_index":1,"keys":["name","amount","date"],"amount_delta_minor":0,"date_delta_days":1,"score":` + strconv.FormatFloat(score, 'f', -1, 64) + `}}],
"amount_diff":[
 {"left":{"id":"l-3"},"right":{"id":"r-3"},"diff_minor":250,"match":{"pass":"reference_one_to_one","pass_index":0,"keys":["reference","date"],"amount_delta_minor":250,"date_delta_days":0}}]}`
	got, err := Explain(strings.NewReader(result), Options{TopN: 5})
	if err != nil {
		t.Fatal(err)
	}
	want := []schemas.PassFinding{
		{Pass: "reference_one_to_one", PassIndex: 0, Matched: 1, AmountDiff: 1},
		{Pass: "name_tokens_one_to_one", PassIndex: 1, Matched: 1},
	}
	if !reflect.DeepEqual(got.Passes, want) {
		t.Fatalf("passes = %+v, want %+v", got.Passes, want)
	}
	if len(got.TopExceptions) != 1 || got.TopExceptions[0].Reason != "reference_one_to_one (pass 0) paired on reference, date; amount delta 250 minor units" {
		t.Fatalf("top exceptions = %+v", got.TopExceptions)
	}
	if reason := matchReason(&domain.MatchInfo{Pass: "name_tokens_one_to_one", PassIndex: 1, Keys: []string{"name"}, DateDeltaDays: 1, Score: &score}); reason != "name_tokens_one_to_one (pass 1) paired on name; date delta 1 days, name score 0.75" {
		t.Fatalf("reason = %q", reason)
	}
}

func TestExplainOmitsPassesForResultsWithoutMatchDetails(t *testing.T) {
	got, err := Explain(strings.NewReader(`{"summary":{"matched":1},"matched":[{"left":{"id":"l"},"right":{"id":"r"}}]}`), Options{TopN: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got.Passes != nil {
		t.Fatalf("passes = %+v, want omitted for pre-0.9 results", got.Passes)
	}
}

// TestExplainReportsRoundedAndCurrencylessRows checks that a result where
// everything matched still says its inputs need a look, from either format.
func TestExplainReportsRoundedAndCurrencylessRows(t *testing.T) {
	result := domain.Result{
		Schema: schemas.ResultSchemaV1,
		Summary: domain.Summary{MatchedCount: 3, Inputs: []domain.InputSummary{
			{Source: "bank", RowsRead: 3, RowsKept: 3, RowsRounded: 2},
			{Source: "books", RowsRead: 3, RowsKept: 3, RowsRounded: 1, RowsWithoutCurrency: 3},
		}},
	}
	document, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := json.Marshal(result.Summary)
	if err != nil {
		t.Fatal(err)
	}
	events := `{"type":"warning","data":{"code":"empty_currency","message":"m"}}` + "\n" + `{"type":"summary","data":` + string(summary) + "}\n"
	for name, input := range map[string]string{"json": string(document), "ndjson": events} {
		got, err := Explain(strings.NewReader(input), Options{TopN: 5})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		counts := map[string]int{}
		for _, finding := range got.Findings {
			counts[finding.Category] = finding.Count
		}
		if counts["rounded_rows"] != 3 || counts["empty_currency"] != 3 {
			t.Errorf("%s: findings = %+v", name, got.Findings)
		}
		if _, present := counts["skipped_rows"]; present {
			t.Errorf("%s: reports skipped rows when none were: %+v", name, got.Findings)
		}
	}
}
