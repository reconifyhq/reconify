package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/reconifyhq/reconify/engine/profile"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

// writeReportBook writes a workbook whose first sheet is a P&L (labels down
// the side, periods across, a total formula) and whose second is a ledger.
func writeReportBook(t *testing.T, path string) {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.SetSheetName("Sheet1", "P&L"))
	rows := [][]any{
		{"Compte de résultat"},
		{"Poste", "Janvier", "Février", "Total"},
		{"Ventes", 12000.5, 13000, 25000.5},
		{"Achats", -5000, -5200, -10200},
		{"Salaires", -3000, -3000, -6000},
		{"Résultat", 4000.5, 4800, 8800.5},
	}
	for i, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		must(f.SetSheetRow("P&L", cell, &row))
	}
	must(f.SetCellFormula("P&L", "D3", "SUM(B3:C3)"))
	must(f.MergeCell("P&L", "A1", "D1"))
	_, err := f.NewSheet("Ledger")
	must(err)
	for i, row := range ledgerSheetRows(30) {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		values := make([]any, len(row))
		for j, v := range row {
			values[j] = v
		}
		must(f.SetSheetRow("Ledger", cell, &values))
	}
	must(f.SaveAs(path))
}

func TestCellsCommand(t *testing.T) {
	dir := t.TempDir()
	book := filepath.Join(dir, "report.xlsx")
	writeReportBook(t, book)

	stdout, _, err := runCLI(t, "cells", book, "--sheet", "P&L")
	if err != nil {
		t.Fatal(err)
	}
	var doc schemas.Cells
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != schemas.CellsSchemaV1 || doc.UsedRange != "A1:D6" || len(doc.Merged) != 1 {
		t.Fatalf("doc = %+v", doc)
	}
	var total schemas.Cell
	for _, row := range doc.Rows {
		for _, c := range row.Cells {
			if c.Ref == "D3" {
				total = c
			}
		}
	}
	if total.Formula != "SUM(B3:C3)" {
		t.Fatalf("D3 = %+v", total)
	}

	again, _, err := runCLI(t, "cells", book, "--sheet", "P&L")
	if err != nil || again != stdout {
		t.Fatalf("output differs across runs (err %v)", err)
	}

	// inspect calls the P&L a report and the ledger a table.
	stdout, _, err = runCLI(t, "inspect", book)
	if err != nil {
		t.Fatal(err)
	}
	var prof schemas.Profile
	if err := json.Unmarshal([]byte(stdout), &prof); err != nil {
		t.Fatal(err)
	}
	layouts := map[string]string{}
	for _, s := range prof.Sheets {
		layouts[s.Name] = s.Layout
	}
	if layouts["P&L"] != profile.LayoutReport || layouts["Ledger"] != profile.LayoutTable {
		t.Fatalf("layouts = %v", layouts)
	}
}

func TestCellsCommandErrors(t *testing.T) {
	dir := t.TempDir()
	book := filepath.Join(dir, "report.xlsx")
	writeReportBook(t, book)
	csvPath := filepath.Join(dir, "bank.csv")
	if err := os.WriteFile(csvPath, []byte("Date,Amount\n2026-01-01,1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		code string
	}{
		{"max rows", []string{"cells", book, "--max-rows", "2"}, diagnosticCodeInputLimitExceeded},
		{"csv", []string{"cells", csvPath}, diagnosticCodeInputMismatch},
		{"missing sheet", []string{"cells", book, "--sheet", "Bilan"}, diagnosticCodeInputMismatch},
		{"missing file", []string{"cells", filepath.Join(dir, "nope.xlsx")}, diagnosticCodeInputUnreadable},
		{"bad range", []string{"cells", book, "--range", "1A"}, diagnosticCodeUsageError},
		{"max cells", []string{"cells", book, "--max-cells", "0"}, diagnosticCodeUsageError},
		{"format", []string{"cells", book, "--format", "csv"}, diagnosticCodeUsageError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := runCLI(t, tt.args...)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := DiagnosticEnvelope(err).Diagnostic.Code; got != tt.code || ExitCode(err) != 2 {
				t.Fatalf("diagnostic = %s exit %d, want %s exit 2 (%v)", got, ExitCode(err), tt.code, err)
			}
		})
	}
}

func TestCellsPublishedSurface(t *testing.T) {
	root := newRootCmd("test", "test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"schema", "cells"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), schemas.CellsV1()) {
		t.Fatal("schema cells output differs from the published artifact")
	}
	caps := buildCapabilities()
	if caps.Schemas["cells"] != schemas.CellsSchemaV1 {
		t.Fatalf("capabilities schemas = %v", caps.Schemas)
	}
	if caps.Commands["cells"].Interactive || caps.Commands["cells"].Description == "" || caps.Commands["schema cells"].Description == "" {
		t.Fatalf("capabilities commands = %v", caps.Commands)
	}
	if got := caps.Formats["cells"]; got.Default != "json" || len(got.Formats) != 1 {
		t.Fatalf("capabilities formats = %+v", got)
	}
	if caps.Inspect == nil || len(caps.Inspect.Layouts) != 2 {
		t.Fatalf("capabilities inspect = %+v", caps.Inspect)
	}
}
