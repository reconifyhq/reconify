package cells

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

// writePnL writes a small P&L the way a spreadsheet application saves one:
// a merged title, a hidden spacer row, a hidden column, period headers,
// amounts with a number format, and SUM formulas with cached totals. A
// second sheet holds one cell of each other type.
func writePnL(t *testing.T) string {
	t.Helper()
	f := excelize.NewFile()
	mustDo(t, f.SetSheetName("Sheet1", "P&L"))
	rows := [][]any{
		{"ACME SARL - Compte de résultat"},
		{"Exercice 2026"},
		{nil},
		{"Poste", "Janvier", "Février", "Mars", "Total"},
		{"Ventes", 12000.5, 13000, 14000, 39000.5},
		{"Achats", -5000, -5200, -5400, -15600},
		{"Marge brute", 7000.5, 7800, 8600, 23400.5},
	}
	for i, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		mustDo(t, f.SetSheetRow("P&L", cell, &row))
	}
	// Setting the formula after the value keeps the value as the cached
	// result, as Excel stores it.
	for _, formula := range [][2]string{
		{"E5", "SUM(B5:D5)"}, {"E6", "SUM(B6:D6)"},
		{"B7", "B5+B6"}, {"C7", "C5+C6"}, {"D7", "D5+D6"}, {"E7", "SUM(B7:D7)"},
		{"E8", "E7*0.25"}, // no cached value: a tool that does not calculate wrote it
	} {
		mustDo(t, f.SetCellFormula("P&L", formula[0], formula[1]))
	}
	mustDo(t, f.MergeCell("P&L", "A1", "E1"))
	mustDo(t, f.MergeCell("P&L", "A2", "E2"))
	style, err := f.NewStyle(&excelize.Style{NumFmt: 4})
	mustDo(t, err)
	mustDo(t, f.SetCellStyle("P&L", "B5", "E8", style))
	mustDo(t, f.SetRowVisible("P&L", 3, false))
	mustDo(t, f.SetColVisible("P&L", "D", false))

	_, err = f.NewSheet("Types")
	mustDo(t, err)
	mustDo(t, f.SetCellValue("Types", "A1", time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)))
	mustDo(t, f.SetCellValue("Types", "B1", true))
	mustDo(t, f.SetCellFormula("Types", "C1", "1/0")) // rewritten as an error below
	mustDo(t, f.SetCellValue("Types", "D1", "00123"))
	pct, err := f.NewStyle(&excelize.Style{NumFmt: 10})
	mustDo(t, err)
	mustDo(t, f.SetCellValue("Types", "E1", 0.125))
	mustDo(t, f.SetCellStyle("Types", "E1", "E1", pct))
	custom := "dd/mm/yyyy"
	dmy, err := f.NewStyle(&excelize.Style{CustomNumFmt: &custom})
	mustDo(t, err)
	mustDo(t, f.SetCellValue("Types", "F1", 46112))
	mustDo(t, f.SetCellStyle("Types", "F1", "F1", dmy))

	path := filepath.Join(t.TempDir(), "pnl.xlsx")
	mustDo(t, f.SaveAs(path))
	mustDo(t, f.Close())
	rewriteSheets(t, path)
	return path
}

var errorCell = regexp.MustCompile(`<c r="C1"[^>]*>.*?</c>`)

// rewriteSheets makes the excelize output read like an Excel file: excelize
// marks a formula cell t="str" (a text result), which Excel writes only for
// formulas that return text. Types!C1 becomes a cached #DIV/0! error.
func rewriteSheets(t *testing.T, path string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	mustDo(t, err)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, file := range zr.File {
		rc, err := file.Open()
		mustDo(t, err)
		data, err := io.ReadAll(rc)
		mustDo(t, err)
		_ = rc.Close()
		if file.Name == "xl/worksheets/sheet2.xml" {
			data = errorCell.ReplaceAll(data, []byte(`<c r="C1" t="e"><f>1/0</f><v>#DIV/0!</v></c>`))
		}
		if strings.HasPrefix(file.Name, "xl/worksheets/sheet") {
			data = bytes.ReplaceAll(data, []byte(` t="str"`), nil)
		}
		w, err := zw.Create(file.Name)
		mustDo(t, err)
		_, err = w.Write(data)
		mustDo(t, err)
	}
	mustDo(t, zw.Close())
	mustDo(t, zr.Close())
	mustDo(t, os.WriteFile(path, out.Bytes(), 0o600))
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func cellAt(doc schemas.Cells, ref string) (schemas.Cell, bool) {
	for _, row := range doc.Rows {
		for _, cell := range row.Cells {
			if cell.Ref == ref {
				return cell, true
			}
		}
	}
	return schemas.Cell{}, false
}

func TestReadPnL(t *testing.T) {
	path := writePnL(t)
	doc, err := Read(context.Background(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Schema != schemas.CellsSchemaV1 || doc.Sheet != "P&L" || !reflect.DeepEqual(doc.Sheets, []string{"P&L", "Types"}) {
		t.Fatalf("header = %q %q %v", doc.Schema, doc.Sheet, doc.Sheets)
	}
	if doc.UsedRange != "A1:E8" || doc.Range != "A1:E8" {
		t.Fatalf("used_range %q range %q, want A1:E8", doc.UsedRange, doc.Range)
	}
	if doc.Truncated || doc.MaxCells != DefaultMaxCells {
		t.Fatalf("truncated %v max_cells %d", doc.Truncated, doc.MaxCells)
	}

	wantMerged := []schemas.MergedRange{
		{Range: "A1:E1", Value: "ACME SARL - Compte de résultat"},
		{Range: "A2:E2", Value: "Exercice 2026"},
	}
	if !reflect.DeepEqual(doc.Merged, wantMerged) {
		t.Fatalf("merged = %+v", doc.Merged)
	}
	// A merged range is reported once, at its anchor.
	for _, ref := range []string{"B1", "E1", "C2"} {
		if _, ok := cellAt(doc, ref); ok {
			t.Errorf("covered cell %s reported", ref)
		}
	}
	if !reflect.DeepEqual(doc.HiddenRows, []int{3}) || !reflect.DeepEqual(doc.HiddenColumns, []string{"D"}) {
		t.Fatalf("hidden rows %v columns %v", doc.HiddenRows, doc.HiddenColumns)
	}

	tests := []schemas.Cell{
		{Ref: "A1", Type: schemas.CellTypeText, Value: "ACME SARL - Compte de résultat"},
		{Ref: "B4", Type: schemas.CellTypeText, Value: "Janvier"},
		{Ref: "A5", Type: schemas.CellTypeText, Value: "Ventes"},
		{Ref: "B5", Type: schemas.CellTypeNumber, Value: "12000.5", Display: "12,000.50", NumberFormat: "#,##0.00"},
		{Ref: "E5", Type: schemas.CellTypeNumber, Value: "39000.5", Display: "39,000.50", Formula: "SUM(B5:D5)", NumberFormat: "#,##0.00"},
		{Ref: "B6", Type: schemas.CellTypeNumber, Value: "-5000", Display: "-5,000.00", NumberFormat: "#,##0.00"},
		{Ref: "B7", Type: schemas.CellTypeNumber, Value: "7000.5", Display: "7,000.50", Formula: "B5+B6", NumberFormat: "#,##0.00"},
		{Ref: "E8", Type: schemas.CellTypeEmpty, Formula: "E7*0.25", NumberFormat: "#,##0.00"},
	}
	for _, want := range tests {
		got, ok := cellAt(doc, want.Ref)
		if !ok {
			t.Errorf("%s missing", want.Ref)
			continue
		}
		if got != want {
			t.Errorf("%s = %+v\nwant %+v", want.Ref, got, want)
		}
	}
	if doc.FormulasWithoutValues != 1 || len(doc.Notes) != 1 || !strings.Contains(doc.Notes[0], "not evaluated") {
		t.Fatalf("formulas_without_values %d notes %v", doc.FormulasWithoutValues, doc.Notes)
	}
	// 2 merged anchors + 5 headers + 3 rows of 5 + the formula without a value.
	if doc.CellCount != 23 {
		t.Fatalf("cell_count = %d, want 23", doc.CellCount)
	}
	for i, row := range doc.Rows {
		if i > 0 && row.Row <= doc.Rows[i-1].Row {
			t.Fatalf("rows out of order: %v", doc.Rows)
		}
	}
}

func TestReadCellTypes(t *testing.T) {
	path := writePnL(t)
	doc, err := Read(context.Background(), path, Options{Sheet: "Types"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		typ, value, format string
	}{
		"A1": {schemas.CellTypeDate, "2026-03-31", ""},
		"B1": {schemas.CellTypeBool, "true", ""},
		"C1": {schemas.CellTypeError, "#DIV/0!", ""},
		"D1": {schemas.CellTypeText, "00123", ""},
		"E1": {schemas.CellTypeNumber, "0.125", "0.00%"},
		"F1": {schemas.CellTypeDate, "2026-03-31", "dd/mm/yyyy"},
	}
	for ref, w := range want {
		got, ok := cellAt(doc, ref)
		if !ok {
			t.Errorf("%s missing", ref)
			continue
		}
		if got.Type != w.typ || got.Value != w.value {
			t.Errorf("%s = %s %q, want %s %q", ref, got.Type, got.Value, w.typ, w.value)
		}
		if w.format != "" && got.NumberFormat != w.format {
			t.Errorf("%s number_format = %q, want %q", ref, got.NumberFormat, w.format)
		}
	}
	if c, _ := cellAt(doc, "C1"); c.Formula != "1/0" {
		t.Errorf("C1 formula = %q", c.Formula)
	}
}

func TestReadRangeAndTruncation(t *testing.T) {
	path := writePnL(t)
	doc, err := Read(context.Background(), path, Options{Range: "$e$7:b5", MaxCells: 5})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Range != "B5:E7" || doc.UsedRange != "A1:E8" {
		t.Fatalf("range %q used %q", doc.Range, doc.UsedRange)
	}
	if !doc.Truncated || doc.TruncatedAt != "C6" || doc.CellCount != 5 {
		t.Fatalf("truncated %v at %q count %d", doc.Truncated, doc.TruncatedAt, doc.CellCount)
	}
	if len(doc.Merged) != 0 {
		t.Fatalf("merged outside the range reported: %v", doc.Merged)
	}
	if len(doc.HiddenRows) != 0 || !reflect.DeepEqual(doc.HiddenColumns, []string{"D"}) {
		t.Fatalf("hidden rows %v columns %v", doc.HiddenRows, doc.HiddenColumns)
	}

	// A range that only cuts through a merged range still reports it.
	doc, err = Read(context.Background(), path, Options{Range: "C1:C2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Merged) != 2 || doc.CellCount != 0 {
		t.Fatalf("merged %v cell_count %d", doc.Merged, doc.CellCount)
	}

	// A range past the used range is empty, not an error.
	doc, err = Read(context.Background(), path, Options{Range: "Z100:Z200"})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Range != "" || doc.CellCount != 0 || doc.Rows == nil {
		t.Fatalf("range %q count %d rows %v", doc.Range, doc.CellCount, doc.Rows)
	}
}

func TestReadIsByteIdentical(t *testing.T) {
	path := writePnL(t)
	var first []byte
	for i := 0; i < 3; i++ {
		doc, err := Read(context.Background(), path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = data
		} else if !bytes.Equal(first, data) {
			t.Fatalf("run %d differs:\n%s\n%s", i, first, data)
		}
	}
}

func TestReadLimits(t *testing.T) {
	path := writePnL(t)
	tests := []struct {
		limit  string
		limits parser.InputLimits
	}{
		{"max_rows", parser.InputLimits{MaxRows: 3}},
		{"max_columns", parser.InputLimits{MaxColumns: 2}},
		{"xlsx.max_sheets", parser.InputLimits{XLSXMaxSheets: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.limit, func(t *testing.T) {
			ctx := parser.WithLimits(context.Background(), tt.limits)
			_, err := Read(ctx, path, Options{})
			var limitErr *parser.LimitError
			if !errors.As(err, &limitErr) || limitErr.Limit != tt.limit {
				t.Fatalf("err = %v, want a %s limit error", err, tt.limit)
			}
		})
	}
}

func TestReadRejects(t *testing.T) {
	path := writePnL(t)
	csvPath := filepath.Join(t.TempDir(), "ledger.csv")
	mustDo(t, os.WriteFile(csvPath, []byte("Date,Amount\n2026-01-01,1\n"), 0o600))
	tests := []struct {
		name string
		path string
		opts Options
		want string
	}{
		{"csv", csvPath, Options{}, "cells reads .xlsx and .xlsm workbooks"},
		{"missing sheet", path, Options{Sheet: "Bilan"}, `"P&L", "Types"`},
		{"bad range", path, Options{Range: "A1:??"}, "invalid range"},
		{"max cells", path, Options{MaxCells: MaxMaxCells + 1}, "max cells must be between"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Read(context.Background(), tt.path, tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}
