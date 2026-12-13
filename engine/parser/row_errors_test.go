package parser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

// invoiceRows is the export from issue #158: a draft invoice with a blank
// amount between two valid ones, plus a row with an unparseable date.
var invoiceRows = [][]string{
	{"Date", "Reference", "Amount"},
	{"2026-11-03", "INV-1", "100.00"},
	{"2026-11-04", "INV-2", ""},
	{"2026-11-05", "INV-3", "50.00"},
	{"11/06/2026", "INV-4", "75.00"},
}

var invoiceCfg = config.ParserCfg{DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Amount", Multiplier: 100, RefCol: "Reference"}

// writeInvoiceFixtures writes invoiceRows as CSV, NDJSON, and XLSX (on a
// sheet named "Invoices").
func writeInvoiceFixtures(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	var csv, ndjson strings.Builder
	for i, row := range invoiceRows {
		csv.WriteString(strings.Join(row, ",") + "\n")
		if i > 0 {
			fmt.Fprintf(&ndjson, `{"Date":%q,"Reference":%q,"Amount":%q}`+"\n", row[0], row[1], row[2])
		}
	}
	csvPath := filepath.Join(dir, "invoices.csv")
	jsonPath := filepath.Join(dir, "invoices.ndjson")
	xlsxPath := filepath.Join(dir, "invoices.xlsx")
	if err := os.WriteFile(csvPath, []byte(csv.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, []byte(ndjson.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	f := excelize.NewFile()
	if err := f.SetSheetName("Sheet1", "Invoices"); err != nil {
		t.Fatal(err)
	}
	for i, row := range invoiceRows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		values := make([]any, len(row))
		for j, v := range row {
			values[j] = v
		}
		if err := f.SetSheetRow("Invoices", cell, &values); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	return []string{csvPath, jsonPath, xlsxPath}
}

// wantRow returns the row a fixture reports for data row n: the physical row
// for CSV and XLSX (header is row 1), the object number for NDJSON.
func wantRow(path string, n int) int {
	if filepath.Ext(path) == ".ndjson" {
		return n
	}
	return n + 1
}

func TestRowErrorFailsByDefaultWithRowAndColumn(t *testing.T) {
	for _, path := range writeInvoiceFixtures(t) {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			_, err := Parse("invoices", path, invoiceCfg)
			var rowErr *RowError
			if !errors.As(err, &rowErr) {
				t.Fatalf("err = %v (%T), want *RowError", err, err)
			}
			if rowErr.Row != wantRow(path, 2) || rowErr.Column != "Amount" || rowErr.Value != "" || rowErr.Source != "invoices" {
				t.Fatalf("row error = %+v, want data row 2, column Amount, empty value", rowErr)
			}
			if filepath.Ext(path) == ".xlsx" && rowErr.Sheet != "Invoices" {
				t.Fatalf("sheet = %q, want Invoices", rowErr.Sheet)
			}
			// The message is unchanged from before RowError existed.
			want := fmt.Sprintf(`%s: row %d: source "invoices": amount column "Amount" is empty`, path, rowErr.Row)
			if err.Error() != want {
				t.Fatalf("message = %q, want %q", err.Error(), want)
			}
		})
	}
}

func TestOnRowErrorSkipLeavesBadRowsOut(t *testing.T) {
	cfg := invoiceCfg
	cfg.OnRowError = config.RowErrorSkip
	for _, path := range writeInvoiceFixtures(t) {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			stats := NewInputStats()
			var ids []string
			err := ParseEach(WithInputStats(context.Background(), stats), "invoices", path, cfg, func(tx domain.Transaction, _ int) error {
				ids = append(ids, tx.ID)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(ids, ",") != "invoices-1,invoices-3" {
				t.Fatalf("ids = %v, want invoices-1,invoices-3 (IDs keep the physical data row)", ids)
			}
			got, ok := stats.Lookup("invoices", path)
			if !ok || got.RowsRead != 4 || got.RowsKept != 2 || got.RowsFiltered != 0 || got.RowsSkipped != 2 || len(got.Skipped) != 2 {
				t.Fatalf("stats = %+v (recorded %v), want read 4, kept 2, skipped 2", got, ok)
			}
			sheet := ""
			if filepath.Ext(path) == ".xlsx" {
				sheet = "Invoices"
			}
			amount, date := got.Skipped[0], got.Skipped[1]
			if amount != (domain.SkippedRow{File: path, Row: wantRow(path, 2), Sheet: sheet, Column: "Amount", Value: "", Reason: `amount column "Amount" is empty`}) {
				t.Fatalf("first skipped row = %+v", amount)
			}
			if date.Row != wantRow(path, 4) || date.Column != "Date" || date.Value != "11/06/2026" ||
				!strings.HasPrefix(date.Reason, `invalid date "11/06/2026" with layout "2006-01-02"`) {
				t.Fatalf("second skipped row = %+v", date)
			}
		})
	}
}

func TestOnRowErrorSkipCountsFilteredAndSkippedSeparately(t *testing.T) {
	cfg := invoiceCfg
	cfg.OnRowError = config.RowErrorSkip
	cfg.Filter = []config.RowFilterCfg{{Column: "Reference", In: []string{"INV-1", "INV-2"}}}
	path := writeInvoiceFixtures(t)[0]
	stats := NewInputStats()
	txns, err := parseWithStats(stats, path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := stats.Lookup("invoices", path)
	if len(txns) != 1 || got.RowsRead != 4 || got.RowsFiltered != 2 || got.RowsSkipped != 1 || got.RowsKept != 1 {
		t.Fatalf("parsed %d, stats = %+v; want 1 parsed, read 4, filtered 2, skipped 1, kept 1", len(txns), got)
	}
}

func TestOnRowErrorSkipCapsListedRows(t *testing.T) {
	var b strings.Builder
	b.WriteString("Date,Reference,Amount\n")
	bad := domain.MaxSkippedRowsListed + 5
	for i := 0; i < bad; i++ {
		fmt.Fprintf(&b, "2026-11-03,R%d,\n", i)
	}
	b.WriteString("2026-11-03,OK,1.00\n")
	path := filepath.Join(t.TempDir(), "drafts.csv")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := invoiceCfg
	cfg.OnRowError = config.RowErrorSkip
	stats := NewInputStats()
	txns, err := parseWithStats(stats, path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := stats.Lookup("invoices", path)
	if len(txns) != 1 || got.RowsSkipped != bad || len(got.Skipped) != domain.MaxSkippedRowsListed {
		t.Fatalf("parsed %d, skipped %d, listed %d; want 1, %d, %d", len(txns), got.RowsSkipped, len(got.Skipped), bad, domain.MaxSkippedRowsListed)
	}
}

// TestOnRowErrorSkipKeepsFileLevelErrorsFatal checks that skip only covers
// rows whose own cells do not parse: a column mixing currencies is a problem
// with the file and still fails.
func TestOnRowErrorSkipKeepsFileLevelErrorsFatal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mixed.csv")
	if err := os.WriteFile(path, []byte("Date,Reference,Amount\n2026-11-03,A,$1.00\n2026-11-04,B,€2.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := invoiceCfg
	cfg.OnRowError = config.RowErrorSkip
	_, err := Parse("invoices", path, cfg)
	var mixed *MixedCurrencyError
	if !errors.As(err, &mixed) {
		t.Fatalf("err = %v, want *MixedCurrencyError even under on_row_error: skip", err)
	}
}

func TestRecordValidatorMatchesParser(t *testing.T) {
	cfg := invoiceCfg
	if NewRecordValidator(context.Background(), "invoices", "invoices.csv", cfg, invoiceRows[0]) != nil {
		t.Fatal("validator should be nil when the source does not skip bad rows")
	}
	cfg.OnRowError = config.RowErrorSkip
	v := NewRecordValidator(context.Background(), "invoices", "invoices.csv", cfg, invoiceRows[0])
	var kept []int
	for i, record := range invoiceRows[1:] {
		keep, err := v.Keep(record, i+1)
		if err != nil {
			t.Fatal(err)
		}
		if keep {
			kept = append(kept, i+1)
		}
	}
	count, rows := v.Skipped()
	if fmt.Sprint(kept) != "[1 3]" || count != 2 || rows[0].Row != 3 || rows[1].Row != 5 {
		t.Fatalf("kept %v, skipped %d %+v; want rows 1 and 3 kept, physical rows 3 and 5 skipped", kept, count, rows)
	}
}

func parseWithStats(stats *InputStats, path string, cfg config.ParserCfg) ([]domain.Transaction, error) {
	var txns []domain.Transaction
	err := ParseEach(WithInputStats(context.Background(), stats), "invoices", path, cfg, func(tx domain.Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	})
	return txns, err
}

func TestSkipBlankAmountSkipsOnlyBlankAmounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.csv")
	// Row 3 is a draft, row 4 a memo line with no date either, row 5 has a
	// whitespace-only amount, and row 6 an unparseable date.
	data := "Date,Reference,Amount\n2026-11-03,INV-1,100.00\n2026-11-04,INV-2,\n,MEMO,\n2026-11-05,INV-3,  \n11/06/2026,INV-4,75.00\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := invoiceCfg
	cfg.SkipBlankAmount = true
	_, err := Parse("invoices", path, cfg)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Row != 6 || rowErr.Column != "Date" || rowErr.BlankAmount {
		t.Fatalf("err = %v, want the invalid date on row 6 to still fail", err)
	}

	// Rows 3-5 were skipped before the date failure; with the date fixed the
	// file parses and reports them.
	if err := os.WriteFile(path, []byte(strings.Replace(data, "11/06/2026", "2026-11-06", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	stats := NewInputStats()
	txns, err := parseWithStats(stats, path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := stats.Lookup("invoices", path)
	if len(txns) != 2 || got.RowsSkipped != 3 || got.Skipped[0].Row != 3 || got.Skipped[1].Row != 4 || got.Skipped[2].Row != 5 {
		t.Fatalf("parsed %d, stats = %+v; want rows 3, 4, 5 skipped", len(txns), got)
	}
}

func TestSkipBlankAmountWithSplitColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fec.csv")
	data := "Date,Ref,Debit,Credit\n2026-11-03,A,10.00,\n2026-11-04,B,,\n2026-11-05,C,abc,\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.ParserCfg{DateCol: "Date", DateLayout: "2006-01-02", DebitCol: "Debit", CreditCol: "Credit", Multiplier: 100, RefCol: "Ref", SkipBlankAmount: true}
	_, err := Parse("fec", path, cfg)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Row != 4 || rowErr.BlankAmount {
		t.Fatalf("err = %v, want row 2 (both sides blank) skipped and row 4 (abc) to fail", err)
	}
	if rowErr.Column != "Debit,Credit" || rowErr.Value != "abc," {
		t.Fatalf("row error = %+v", rowErr)
	}
}
