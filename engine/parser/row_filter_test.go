package parser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

func ptr(s string) *string { return &s }

// writeLedgerFixtures writes the same five-line ledger as CSV, NDJSON, and
// XLSX. Lines 2 and 5 are bank-account (512xxx) lines.
func writeLedgerFixtures(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	rows := [][]string{
		{"date", "account", "journal", "amount", "ref"},
		{"2024-01-01", "411000", "VT", "10.00", "A"},
		{"2024-01-02", " 512000 ", "BQ", "20.00", "B"},
		{"2024-01-03", "401000", "AC", "30.00", "C"},
		{"2024-01-04", "411000", "BQ", "40.00", "D"},
		{"2024-01-05", "512100", "BQ", "50.00", "E"},
	}
	var csv strings.Builder
	var ndjson strings.Builder
	for i, row := range rows {
		csv.WriteString(strings.Join(row, ",") + "\n")
		if i == 0 {
			continue
		}
		ndjson.WriteString(`{"date":"` + row[0] + `","account":"` + row[1] + `","journal":"` + row[2] + `","amount":"` + row[3] + `","ref":"` + row[4] + "\"}\n")
	}
	csvPath := filepath.Join(dir, "ledger.csv")
	jsonPath := filepath.Join(dir, "ledger.ndjson")
	xlsxPath := filepath.Join(dir, "ledger.xlsx")
	if err := os.WriteFile(csvPath, []byte(csv.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, []byte(ndjson.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	f := excelize.NewFile()
	for i, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		values := make([]any, len(row))
		for j, v := range row {
			values[j] = v
		}
		if err := f.SetSheetRow("Sheet1", cell, &values); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	return []string{csvPath, jsonPath, xlsxPath}
}

func TestRowFilterAcrossFormats(t *testing.T) {
	base := config.ParserCfg{DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref"}
	tests := []struct {
		name    string
		filter  []config.RowFilterCfg
		wantIDs []string
	}{
		{"equals trims cells", []config.RowFilterCfg{{Column: "account", Equals: ptr("512000")}}, []string{"ledger-2"}},
		{"in", []config.RowFilterCfg{{Column: "account", In: []string{"512000", "401000"}}}, []string{"ledger-2", "ledger-3"}},
		{"prefix", []config.RowFilterCfg{{Column: "Account", Prefix: ptr("512")}}, []string{"ledger-2", "ledger-5"}},
		{"all conditions hold", []config.RowFilterCfg{{Column: "journal", Equals: ptr("BQ")}, {Column: "account", Prefix: ptr("4")}}, []string{"ledger-4"}},
		{"case-sensitive", []config.RowFilterCfg{{Column: "journal", Equals: ptr("bq")}}, nil},
	}
	for _, path := range writeLedgerFixtures(t) {
		for _, tt := range tests {
			t.Run(filepath.Ext(path)+"/"+tt.name, func(t *testing.T) {
				cfg := base
				cfg.Filter = tt.filter
				stats := NewInputStats()
				var ids []string
				err := ParseEach(WithInputStats(context.Background(), stats), "ledger", path, cfg, func(tx domain.Transaction, _ int) error {
					ids = append(ids, tx.ID)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if strings.Join(ids, ",") != strings.Join(tt.wantIDs, ",") {
					t.Fatalf("ids = %v, want %v (IDs keep the physical data row)", ids, tt.wantIDs)
				}
				got, ok := stats.Lookup("ledger", path)
				if !ok || got.RowsRead != 5 || got.RowsKept != len(tt.wantIDs) {
					t.Fatalf("stats = %+v (recorded %v), want read 5 kept %d", got, ok, len(tt.wantIDs))
				}
			})
		}
	}
}

func TestRowFilterUnknownColumnIsAnError(t *testing.T) {
	cfg := config.ParserCfg{DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100,
		Filter: []config.RowFilterCfg{{Column: "Compte", Equals: ptr("512000")}}}
	for _, path := range writeLedgerFixtures(t) {
		if filepath.Ext(path) == ".ndjson" {
			continue // keyed rows have no header; a missing key is an empty value
		}
		_, err := Parse("ledger", path, cfg)
		if err == nil || !strings.Contains(err.Error(), `filter column "Compte" not found`) {
			t.Fatalf("%s: err = %v", path, err)
		}
	}
}

func TestRowFilterSkipsInvalidExcludedRows(t *testing.T) {
	// Excluded rows are never normalized, so other accounts' malformed
	// amounts are not parse errors.
	path := filepath.Join(t.TempDir(), "ledger.csv")
	data := "date,account,amount\n2024-01-01,512000,1.00\nnot-a-date,401000,n/a\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.ParserCfg{DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100,
		Filter: []config.RowFilterCfg{{Column: "account", Equals: ptr("512000")}}}
	got, err := Parse("ledger", path, cfg)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %d rows, err %v", len(got), err)
	}
}
