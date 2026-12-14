package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

func TestDetectHeaderRow(t *testing.T) {
	ledger := [][]string{
		{"Date", "Pièce", "Libellé", "Montant"},
		{"2026-01-02", "P1", "Loyer", "1 200,00"},
		{"2026-01-03", "P2", "EDF", "-84,10"},
		{"2026-01-04", "P3", "Client", "300,00"},
	}
	titled := append([][]string{{"ACME SARL - Grand livre"}, {"Exercice 2026"}, {}}, ledger...)
	cases := []struct {
		name string
		grid [][]string
		want int
	}{
		{"header on row 1", ledger, 1},
		{"title lines and a blank row", titled, 4},
		{"key-value lines narrower than the header", append([][]string{{"Compte", "512000"}, {"Devise", "EUR"}}, ledger...), 3},
		// A text-only table has nothing to type, so row 1 is kept.
		{"text only", [][]string{{"Name", "Code"}, {"Alice", "A"}, {"Bob", "B"}}, 1},
		// A single column cannot be told from a title.
		{"single column", [][]string{{"Amount"}, {"1"}, {"2"}}, 1},
		// A report's header of years types like its amounts; a title on
		// row 1 lets the first wide row win.
		{"report with year headers", [][]string{
			{"Compte de résultat"}, {},
			{"Poste", "2025", "2026"},
			{"Ventes", "1000", "1200"},
			{"Achats", "-400", "-500"},
		}, 3},
		{"header cells that are dates over amounts", [][]string{
			{"Budget"},
			{"Poste", "2026-01-31", "2026-02-28"},
			{"Ventes", "1000", "1200"},
			{"Achats", "-400", "-500"},
		}, 2},
		// A data row is never a header: its typed cells match the column.
		{"row 1 header with an empty first data cell", [][]string{
			{"Date", "Montant", "Note"}, {"2026-01-02", "", "x"}, {"2026-01-03", "5", "y"}, {"2026-01-04", "6", "z"},
		}, 1},
		{"empty", nil, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectHeaderRow(gridRows(tc.grid)); got != tc.want {
				t.Fatalf("header row = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestInspectDetectsHeaderBelowTitleLines(t *testing.T) {
	dir := t.TempDir()
	rows := [][]string{{"ACME SARL - Compte de résultat"}, {"Exercice 2026"}, {}, {"Date", "Pièce", "Montant"}}
	csv := "ACME SARL - Relevé\nCompte;\"FR76 \"1234\n\nDate;Pièce;Montant\n"
	for i := 1; i <= 20; i++ {
		rows = append(rows, []string{fmt.Sprintf("2026-01-%02d", i), fmt.Sprintf("P%d", i), fmt.Sprintf("%d,50", i)})
		csv += fmt.Sprintf("2026-01-%02d;P%d;%d,50\n", i, i, i)
	}
	xlsxPath := filepath.Join(dir, "titled.xlsx")
	writeWorkbook(t, xlsxPath, rows)
	csvPath := writeFile(t, dir, "titled.csv", csv)

	for _, path := range []string{xlsxPath, csvPath} {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if p.HeaderRow != 4 {
				t.Fatalf("header_row = %d, want 4", p.HeaderRow)
			}
			var names []string
			for _, c := range p.Columns {
				names = append(names, c.Name)
			}
			if strings.Join(names, "|") != "Date|Pièce|Montant" || p.Scan.RowsScanned != 20 {
				t.Fatalf("columns = %v over %d rows, want Date|Pièce|Montant over 20", names, p.Scan.RowsScanned)
			}
			if p.Layout != LayoutTable || columnByName(t, p, "Montant").InferredType != typeAmount {
				t.Fatalf("layout = %q, Montant = %q; want table and amount", p.Layout, columnByName(t, p, "Montant").InferredType)
			}
			if filepath.Ext(path) == ".csv" && p.Delimiter != ";" {
				t.Fatalf("delimiter = %q, want ; found past the title lines", p.Delimiter)
			}

			if filepath.Ext(path) != ".xlsx" {
				// Read from row 1, the CSV's stray quote on line 2 is a
				// parse error, which is why the title lines must be skipped.
				return
			}
			// An explicit header row wins over detection.
			p, err = Inspect(context.Background(), path, config.ParserCfg{HeaderRow: 1}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if p.HeaderRow != 0 || len(p.Columns) != 1 || p.Columns[0].Name != "ACME SARL - Compte de résultat" {
				t.Fatalf("explicit header_row 1 profiled %v (header_row %d), want the title line as header", p.Columns, p.HeaderRow)
			}
		})
	}
}

// TestInspectRowOneProfilesUnchanged pins the profile of plain files: no
// header_row, no warnings, and for CSV exactly the pre-existing fields plus
// layout.
func TestInspectRowOneProfilesUnchanged(t *testing.T) {
	dir := t.TempDir()
	csvPath := writeFile(t, dir, "bank.csv", "Date,Reference,Amount\n2026-01-02,R1,10.00\n2026-01-03,R2,-4.50\n")
	p, err := Inspect(context.Background(), csvPath, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for key := range top {
		keys = append(keys, key)
	}
	want := []string{"columns", "file", "format", "layout", "scan", "schema"}
	if len(keys) != len(want) {
		t.Fatalf("profile keys = %v, want %v", keys, want)
	}
	for _, key := range want {
		if _, ok := top[key]; !ok {
			t.Fatalf("profile keys = %v, want %v", keys, want)
		}
	}
	jsonPath := writeFile(t, dir, "rows.json", `[{"date":"2026-01-02","amount":"1"}]`)
	if p, err := Inspect(context.Background(), jsonPath, config.ParserCfg{}, Options{}); err != nil || p.Layout != "" || p.HeaderRow != 0 || p.Sheets != nil {
		t.Fatalf("json profile = %+v, %v; want no layout, header row, or sheets", p, err)
	}
}

func writeSheets(t *testing.T, path string, sheets map[string][][]string, order []string) {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	for i, name := range order {
		if i == 0 {
			if err := f.SetSheetName("Sheet1", name); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
		for r, row := range sheets[name] {
			for c, v := range row {
				cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if err := f.SetCellValue(name, cell, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
}

func ledgerRows(n int) [][]string {
	rows := [][]string{{"Date", "Pièce", "Montant"}}
	for i := 1; i <= n; i++ {
		rows = append(rows, []string{fmt.Sprintf("2026-01-%02d", i%28+1), fmt.Sprintf("P%d", i), fmt.Sprintf("%d.25", i)})
	}
	return rows
}

func TestInspectListsSheetsAndWarnsOnNotesFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	writeSheets(t, path, map[string][][]string{
		"Notes":       {{"Export du grand livre"}, {"Voir l'onglet Grand livre"}},
		"Grand livre": ledgerRows(30),
		"P&L":         {{"Compte de résultat"}, {}, {"Poste", "Janvier", "Février"}, {"Ventes", "1000", "1100"}, {"Achats", "-400", "-450"}},
	}, []string{"Notes", "Grand livre", "P&L"})

	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Sheet != "Notes" {
		t.Fatalf("sheet = %q, want Notes", p.Sheet)
	}
	want := []schemas.SheetProfile{
		{Name: "Notes", Index: 1, Visible: true, UsedRange: "A1:A2", Rows: 2, Columns: 1},
		{Name: "Grand livre", Index: 2, Visible: true, UsedRange: "A1:C31", Rows: 31, Columns: 3, Layout: LayoutTable},
		{Name: "P&L", Index: 3, Visible: true, UsedRange: "A1:C5", Rows: 5, Columns: 3, HeaderRow: 3, Layout: LayoutReport},
	}
	if !reflect.DeepEqual(p.Sheets, want) {
		t.Fatalf("sheets = %+v\nwant %+v", p.Sheets, want)
	}
	if len(p.Warnings) != 1 || p.Warnings[0].Code != schemas.ProfileWarningNoTransactionColumns ||
		!reflect.DeepEqual(p.Warnings[0].Sheets, []string{"Grand livre"}) || !strings.Contains(p.Warnings[0].Message, `"Notes"`) {
		t.Fatalf("warnings = %+v, want sheet_without_transactions naming Grand livre", p.Warnings)
	}

	// Naming the sheet profiles it and silences the warning.
	p, err = Inspect(context.Background(), path, config.ParserCfg{Sheet: "Grand livre"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Sheet != "Grand livre" || len(p.Warnings) != 0 || p.Layout != LayoutTable || len(p.Columns) != 3 {
		t.Fatalf("named sheet profile = sheet %q, warnings %v, layout %q, %d columns", p.Sheet, p.Warnings, p.Layout, len(p.Columns))
	}
	p, err = Inspect(context.Background(), path, config.ParserCfg{Sheet: "P&L"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.HeaderRow != 3 || p.Layout != LayoutReport {
		t.Fatalf("P&L profile header_row %d layout %q, want 3 and report", p.HeaderRow, p.Layout)
	}

	if _, err := Inspect(context.Background(), path, config.ParserCfg{Sheet: "Missing"}, Options{}); err == nil || !strings.Contains(err.Error(), `"Grand livre"`) {
		t.Fatalf("missing sheet err = %v, want the sheet list", err)
	}
}

func TestInspectSingleSheetWorkbookHasNoWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	writeSheets(t, path, map[string][][]string{"Ledger": ledgerRows(5)}, []string{"Ledger"})
	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Sheet != "Ledger" || len(p.Sheets) != 1 || p.Warnings != nil || p.HeaderRow != 0 {
		t.Fatalf("profile = sheet %q, sheets %+v, warnings %v, header_row %d", p.Sheet, p.Sheets, p.Warnings, p.HeaderRow)
	}
}
