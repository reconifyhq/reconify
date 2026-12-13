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
