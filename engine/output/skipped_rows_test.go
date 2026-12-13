package output_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	. "github.com/reconifyhq/reconify/engine/output"
)

type warningRecorder struct{ warnings []Warning }

func (r *warningRecorder) ObserveWarning(w Warning) { r.warnings = append(r.warnings, w) }

var skippedInputs = []InputSummary{
	{Source: "invoices", RowsRead: 40, RowsKept: 39, RowsSkipped: 1, SkippedRows: []SkippedRow{{Row: 3, Column: "Amount", Reason: `amount column "Amount" is empty`}}},
	{Source: "bank", RowsRead: 300, RowsKept: 150, RowsFiltered: 150},
}

// TestSkippedRowsWarnOncePerRun checks that a run whose inputs skipped rows
// emits one skipped_rows warning per affected source, even when several
// summaries (per-source and aggregate) are written.
func TestSkippedRowsWarnOncePerRun(t *testing.T) {
	inner := &captureWriter{sourceSums: map[string]Summary{}}
	recorder := &warningRecorder{}
	w := WrapWithResultModeAndWarnings(inner, config.ResultModeAll, "", recorder)
	w.(InputSummarySetter).SetInputSummaries(func() []InputSummary { return skippedInputs })
	for i := 0; i < 2; i++ {
		if err := w.WriteSummary(Summary{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(recorder.warnings) != 1 || recorder.warnings[0].Code != WarningSkippedRows {
		t.Fatalf("warnings = %+v, want one skipped_rows warning", recorder.warnings)
	}
	want := `source "invoices": skipped 1 row that failed to parse (parser.on_row_error: skip): row 3 column "Amount": amount column "Amount" is empty`
	if recorder.warnings[0].Message != want {
		t.Fatalf("message = %q, want %q", recorder.warnings[0].Message, want)
	}
	if got := inner.summaries[0].Inputs; len(got) != 2 || got[0].RowsSkipped != 1 {
		t.Fatalf("summary inputs = %+v", got)
	}
}

func TestSkippedRowsMessageNamesFirstRows(t *testing.T) {
	rows := []SkippedRow{
		{Row: 2, Column: "Date", Reason: "a"},
		{Row: 5, Sheet: "Q4", Column: "Amount", Reason: "b"},
		{Row: 9, Column: "Amount", Reason: "c"},
		{Row: 11, Column: "Amount", Reason: "d"},
	}
	got := SkippedRowsMessage("ledger", 250, rows)
	want := `source "ledger": skipped 250 rows that failed to parse (parser.on_row_error: skip): row 2 column "Date": a; sheet "Q4" row 5 column "Amount": b; row 9 column "Amount": c; and 247 more`
	if got != want {
		t.Fatalf("message = %q\nwant      %q", got, want)
	}
}

func TestTableSummaryNotesSkippedRows(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewResultWriter("table", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteSummary(Summary{Inputs: skippedInputs}); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "filtered=bank:150/300 skipped=invoices:1/40") {
		t.Fatalf("table summary = %q", buf.String())
	}
}
