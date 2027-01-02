//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"bytes"
	"encoding/csv"
	"testing"

	. "github.com/reconifyhq/reconify/engine/domain"
)

func TestCSVWriterLocationColumns(t *testing.T) {
	if csvHeader[csvRowsSkipped] != "rows_skipped" || csvHeader[csvRowsSkipped+3] != "skipped_reason" {
		t.Fatalf("skipped-row offsets point at %q and %q", csvHeader[csvRowsSkipped], csvHeader[csvRowsSkipped+3])
	}
	if csvHeader[csvLeftLocation] != "left_file" || csvHeader[csvRightLocation] != "right_file" {
		t.Fatalf("location offsets point at %q and %q", csvHeader[csvLeftLocation], csvHeader[csvRightLocation])
	}
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	pair := MatchedPair{
		Left:  Transaction{ID: "ledger-1", Location: Location{File: "data/ledger.csv", Row: 2, Line: 3}},
		Right: Transaction{ID: "bank-4", Location: Location{File: "=bank.xlsx", Sheet: "May", Row: 5}},
	}
	if err := w.WriteMatch(pair); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for i, name := range records[0] {
		got[name] = records[1][i]
	}
	want := map[string]string{
		"left_file": "data/ledger.csv", "left_sheet": "", "left_row": "2", "left_line": "3",
		"right_file": "'=bank.xlsx", "right_sheet": "May", "right_row": "5", "right_line": "",
	}
	for column, value := range want {
		if got[column] != value {
			t.Errorf("%s = %q, want %q", column, got[column], value)
		}
	}
}

func TestCSVWriterBalanceEvents(t *testing.T) {
	if csvHeader[csvBalance] != "balance_opening_minor" || csvHeader[csvBalance+6] != "balance_reason" || csvHeader[csvGroup] != "group_key" || csvGroup != csvBalance+7 {
		t.Fatalf("balance offsets point at %q and %q (%d columns)", csvHeader[csvBalance], csvHeader[csvBalance+6], len(csvHeader))
	}
	var buf bytes.Buffer
	w := newCSVWriter(&buf)
	err := w.WriteSummary(Summary{Balances: []BalanceSummary{
		{Source: "bank", OpeningMinor: new(int64(100000)), MovementMinor: 30000, ClosingMinor: new(int64(126950)),
			ComputedClosingMinor: new(int64(130000)), DifferenceMinor: new(int64(-3050)), Status: BalanceDiff},
		{Source: "ledger", MovementMinor: 0, ClosingMinor: new(int64(0)), Status: BalanceUnchecked, Reason: BalanceReasonOpeningUnknown},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || rows[1][0] != "balance" || rows[2][0] != "balance" || rows[3][0] != "summary" {
		t.Fatalf("rows = %v, want header, two balance events, then the summary", rows)
	}
	bank, ledger := rows[1], rows[2]
	if bank[15] != "bank" || bank[csvBalance] != "100000" || bank[csvBalance+1] != "30000" || bank[csvBalance+2] != "126950" ||
		bank[csvBalance+3] != "130000" || bank[csvBalance+4] != "-3050" || bank[csvBalance+5] != "diff" || bank[csvBalance+6] != "" {
		t.Fatalf("bank balance row = %v", bank[csvBalance:])
	}
	// An unknown opening is an empty cell, while a known zero closing is "0".
	if ledger[csvBalance] != "" || ledger[csvBalance+2] != "0" || ledger[csvBalance+3] != "" || ledger[csvBalance+4] != "" ||
		ledger[csvBalance+5] != "unchecked" || ledger[csvBalance+6] != "opening_unknown" {
		t.Fatalf("ledger balance row = %v", ledger[csvBalance:])
	}
	if summary := rows[3]; summary[csvBalance] != "" || summary[csvBalance+5] != "" {
		t.Fatalf("summary row carries balance cells: %v", summary[csvBalance:])
	}
}
