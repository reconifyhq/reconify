package parser

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/xuri/excelize/v2"
)

func TestInspectWorkbookListsSheets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	f := excelize.NewFile()
	if err := f.SetSheetName("Sheet1", "Notes"); err != nil {
		t.Fatal(err)
	}
	setRows(t, f, "Notes", [][]string{{"Export"}})
	for _, name := range []string{"Grand livre", "Archive", "Empty"} {
		if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
	}
	setRows(t, f, "Grand livre", [][]string{{"Date", "Montant"}, {"2026-01-02", "10"}, {"2026-01-03", "20", "", "x"}})
	setRows(t, f, "Archive", [][]string{{"Date", "Montant"}, {"2025-01-02", "10"}})
	if err := f.SetSheetVisible("Archive", false); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	sheets, err := InspectWorkbook(context.Background(), path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheets) != 4 {
		t.Fatalf("sheets = %+v, want 4", sheets)
	}
	want := []SheetInfo{
		{Name: "Notes", Index: 1, Visible: true, UsedRange: "A1", Rows: 1, Columns: 1},
		{Name: "Grand livre", Index: 2, Visible: true, UsedRange: "A1:D3", Rows: 3, Columns: 4},
		{Name: "Archive", Index: 3, Visible: false, UsedRange: "A1:B2", Rows: 2, Columns: 2},
		{Name: "Empty", Index: 4, Visible: true},
	}
	for i, w := range want {
		got := sheets[i]
		got.Preview = nil
		if !reflect.DeepEqual(got, w) {
			t.Errorf("sheet %d = %+v, want %+v", i, got, w)
		}
	}
	if len(sheets[1].Preview) != 2 || sheets[1].Preview[1][1] != "10" {
		t.Fatalf("preview = %v, want the first two rows", sheets[1].Preview)
	}
	if sheets[3].Preview != nil {
		t.Fatalf("empty sheet preview = %v, want none", sheets[3].Preview)
	}
}

func TestInspectWorkbookAppliesLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	writeWorkbook(t, path, "Sheet1", [][]string{{"a", "b", "c"}})
	ctx := WithLimits(context.Background(), InputLimits{MaxColumns: 2})
	_, err := InspectWorkbook(ctx, path, 5)
	var limitErr *LimitError
	if !errors.As(err, &limitErr) || limitErr.Limit != LimitMaxColumns {
		t.Fatalf("err = %v, want max_columns", err)
	}
}

func TestResolveSheetRejectsUnknownSheet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	writeWorkbook(t, path, "Sheet1", [][]string{{"a"}})
	f, err := OpenWorkbook(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := ResolveSheet(f, config.ParserCfg{Sheet: "Nope"}); err == nil || !strings.Contains(err.Error(), `"Sheet1"`) {
		t.Fatalf("err = %v, want the sheet list", err)
	}
	if sheet, err := ResolveSheet(f, config.ParserCfg{}); err != nil || sheet != "Sheet1" {
		t.Fatalf("default sheet = %q, %v", sheet, err)
	}
}

func TestParseUnknownSheetListsSheets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	writeWorkbook(t, path, "Sheet1", [][]string{{"Date", "Amount"}, {"2026-01-01", "1"}})
	cfg := config.ParserCfg{Type: "xlsx", Sheet: "Bilan", DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Amount", Multiplier: 100}
	_, err := Parse("ledger", path, cfg)
	if err == nil || !strings.Contains(err.Error(), `sheet "Bilan" does not exist (sheets: `) {
		t.Fatalf("err = %v, want the sheet list", err)
	}
}
