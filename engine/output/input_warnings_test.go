package output_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	. "github.com/reconifyhq/reconify/engine/output"
)

var qualityInputs = []InputSummary{
	{Source: "bank", RowsRead: 5, RowsKept: 5, RowsRounded: 2, RoundedRows: []RoundedRow{
		{File: "bank.csv", Row: 2, Column: "Amount", Value: "1.005"},
		{File: "bank.csv", Row: 2, Column: "Fee", Value: "-0.001"},
		{File: "bank.csv", Row: 4, Column: "Amount", Value: "3.999"},
	}},
	{Source: "books", RowsRead: 4, RowsKept: 4, RowsWithoutCurrency: 3, RowsRounded: 1, RoundedRows: []RoundedRow{
		{File: "books.xlsx", Row: 7, Sheet: "May", Column: "Total", Value: "9.001"},
	}},
}

// writeQualityRun writes one summary the way a run does: a data warning and
// an operational one from the engine, then the summary.
func writeQualityRun(t *testing.T, format string) string {
	t.Helper()
	var buf bytes.Buffer
	inner, err := NewResultWriter(format, &buf)
	if err != nil {
		t.Fatal(err)
	}
	w := WrapWithResultModeAndWarnings(inner, config.ResultModeSummaryOnly, "", &warningRecorder{})
	w.(InputSummarySetter).SetInputSummaries(func() []InputSummary { return qualityInputs })
	observer := w.(WarningObserver)
	observer.ObserveWarning(Warning{Code: WarningEmptyCurrency, Message: "3 rows name no currency"})
	observer.ObserveWarning(Warning{Code: WarningCarryBufferPressure, Message: "memory"})
	if err := w.WriteSummary(Summary{}); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

const (
	bankRounded  = `source "bank": rounded amounts in 2 rows with more decimals than parser.multiplier can hold: row 2 column "Amount": "1.005"; row 2 column "Fee": "-0.001"; row 4 column "Amount": "3.999"`
	booksRounded = `source "books": rounded amounts in 1 row with more decimals than parser.multiplier can hold: sheet "May" row 7 column "Total": "9.001"`
)

// TestJSONResultsCarryDataWarnings checks that the result lists warnings about
// the input, and leaves out those about how this run executed.
func TestJSONResultsCarryDataWarnings(t *testing.T) {
	for _, format := range []string{"json", "json-stream"} {
		var result Result
		if err := json.Unmarshal([]byte(writeQualityRun(t, format)), &result); err != nil {
			t.Fatal(err)
		}
		if want := []string{"3 rows name no currency", bankRounded, booksRounded}; !reflect.DeepEqual(result.Warnings, want) {
			t.Errorf("%s: warnings = %q, want %q", format, result.Warnings, want)
		}
		if !reflect.DeepEqual(result.Summary.Inputs, qualityInputs) {
			t.Errorf("%s: inputs = %+v", format, result.Summary.Inputs)
		}
	}
}

func TestNDJSONWritesWarningEventsBeforeTheSummary(t *testing.T) {
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(writeQualityRun(t, "ndjson")), "\n") {
		var ev struct {
			Type string  `json:"type"`
			Data Warning `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		got = append(got, ev.Type+" "+ev.Data.Code)
	}
	if want := []string{"warning empty_currency", "warning rounded_rows", "warning rounded_rows", "summary "}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// TestNDJSONReportsALostWarning checks that a warning that could not be
// written fails the run, since ObserveWarning itself returns no error.
func TestNDJSONReportsALostWarning(t *testing.T) {
	w, err := NewResultWriter("ndjson", failingWriter{})
	if err != nil {
		t.Fatal(err)
	}
	w.(WarningObserver).ObserveWarning(Warning{Code: WarningEmptyCurrency})
	if err := w.Flush(); err == nil {
		t.Fatal("Flush hid the write error")
	}
}

func TestCSVReportsRoundedRowsAndMissingCurrency(t *testing.T) {
	records, err := csv.NewReader(strings.NewReader(writeQualityRun(t, "csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, record := range records[1:] {
		row := map[string]string{}
		for i, name := range records[0] {
			row[name] = record[i]
		}
		got = append(got, strings.Join([]string{row["type"], row["source"], row["left_file"], row["left_row"], row["right_file"], row["right_sheet"], row["right_row"],
			row["rows_rounded"], row["rounded_column"], row["rounded_value"], row["rows_without_currency"]}, "|"))
	}
	want := []string{
		"rounded_row|bank|bank.csv|2|||||Amount|1.005|",
		"rounded_row|bank|bank.csv|2|||||Fee|'-0.001|",
		"rounded_row|bank|bank.csv|4|||||Amount|3.999|",
		"rounded_row|books|||books.xlsx|May|7||Total|9.001|",
		"empty_currency|books|||||||||3",
		"summary|||||||3|||3",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRoundedBalancesInEveryFormat checks that a stated balance that was
// rounded shows in each format, in explain's input, and never as a plain one.
func TestRoundedBalancesInEveryFormat(t *testing.T) {
	balances := []BalanceSummary{{Source: "bank", Rows: 1, Status: BalanceUnchecked, OpeningMinor: new(int64(-101)), OpeningFrom: BalanceFromStatement, OpeningRoundedFrom: "-1.005"}}
	for format, want := range map[string]string{
		"json":        `"opening_rounded_from": "-1.005"`,
		"json-stream": `rounded stated balances`,
		"ndjson":      `"code":"rounded_balance"`,
		"csv":         "rounded_balance,",
		"table":       "balances=bank:unchecked rounded_balance=bank",
	} {
		var buf bytes.Buffer
		inner, err := NewResultWriter(format, &buf)
		if err != nil {
			t.Fatal(err)
		}
		recorder := &warningRecorder{}
		w := WrapWithResultModeAndWarnings(inner, config.ResultModeAll, "", recorder)
		w.(BalanceSummarySetter).SetBalanceSummaries("bank", func() []BalanceSummary { return balances })
		if err := w.WriteSummary(Summary{}); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%s does not contain %q:\n%s", format, want, buf.String())
		}
	}
}

func TestTableSummaryNotesRoundedAndMissingCurrency(t *testing.T) {
	if got := writeQualityRun(t, "table"); !strings.Contains(got, " rounded=bank:2/5,books:1/4 no_currency=books:3/4") {
		t.Fatalf("table = %s", got)
	}
}

func TestRoundedRowsMessageCountsRowsNotCells(t *testing.T) {
	cells := []RoundedRow{{Row: 2, Column: "a", Value: "1"}, {Row: 2, Column: "b", Value: "2"}, {Row: 3, Column: "a", Value: "3"}, {Row: 4, Column: "a", Value: "4"}}
	if got := RoundedRowsMessage("bank", 250, cells); !strings.HasSuffix(got, `row 3 column "a": "3"; and 248 more`) {
		t.Fatalf("message = %q", got)
	}
}
