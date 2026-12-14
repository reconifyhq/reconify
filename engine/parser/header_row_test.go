package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
)

// titleBlock is three lines above the header, as bank and accounting exports
// write them: a name, an account line with a stray quote encoding/csv rejects
// when it is read as a record, and a blank line.
const titleBlock = "ACME SARL - Relevé de compte\nCompte;\"FR76 \"1234\n\n"

func headerRowCfg(headerRow int) config.ParserCfg {
	return config.ParserCfg{
		Delimiter: ";", HeaderRow: headerRow, DateCol: "Date", DateLayout: "2006-01-02",
		AmountCol: "Montant", Decimal: ",", Thousands: " ", Multiplier: 100, RefCol: "Pièce",
	}
}

// writeTitledFixtures writes the same table below a title block as a
// semicolon CSV and as an XLSX sheet. The data rows sit on physical rows 5
// to 7; row 6 has an empty amount.
func writeTitledFixtures(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "statement.csv")
	data := titleBlock + "Date;Pièce;Montant\n2026-01-02;P1;\"1 234,56\"\n2026-01-03;P2;\n2026-01-04;P3;-12,00\n"
	if err := os.WriteFile(csvPath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	xlsxPath := filepath.Join(dir, "statement.xlsx")
	writeWorkbook(t, xlsxPath, "Sheet1", [][]string{
		{"ACME SARL - Relevé de compte"},
		{"Compte", "FR76 1234"},
		{},
		{"Date", "Pièce", "Montant"},
		{"2026-01-02", "P1", "1 234,56"},
		{"2026-01-03", "P2", ""},
		{"2026-01-04", "P3", "-12,00"},
	})
	return []string{csvPath, xlsxPath}
}

func TestHeaderRowSkipsTitleLinesAndKeepsPhysicalRows(t *testing.T) {
	cfg := headerRowCfg(4)
	cfg.OnRowError = config.RowErrorSkip
	for _, path := range writeTitledFixtures(t) {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			stats := NewInputStats()
			var got []domain.Transaction
			err := ParseEach(WithInputStats(context.Background(), stats), "bank", path, cfg, func(tx domain.Transaction, _ int) error {
				got = append(got, tx)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 {
				t.Fatalf("parsed %d rows, want 2", len(got))
			}
			// IDs count data rows; locations are physical rows.
			if got[0].ID != "bank-1" || got[0].Location.Row != 5 || got[0].Amount != 123456 || got[0].Reference != "P1" {
				t.Fatalf("first row = %s at row %d amount %d ref %q, want bank-1 at row 5, 123456, P1", got[0].ID, got[0].Location.Row, got[0].Amount, got[0].Reference)
			}
			if got[1].ID != "bank-3" || got[1].Location.Row != 7 || got[1].Location.Line != 0 {
				t.Fatalf("third row = %s at %+v, want bank-3 at row 7 with no separate line", got[1].ID, got[1].Location)
			}
			count, ok := stats.Lookup("bank", path)
			if !ok || count.RowsRead != 3 || count.RowsSkipped != 1 || len(count.Skipped) != 1 || count.Skipped[0].Row != 6 {
				t.Fatalf("stats = %+v, want 3 read and physical row 6 skipped", count)
			}

			headers, err := ReadInputHeaders(context.Background(), path, cfg)
			if err != nil || strings.Join(headers, "|") != "Date|Pièce|Montant" {
				t.Fatalf("headers = %v, %v; want Date|Pièce|Montant", headers, err)
			}
			var raw []string
			_, _, err = RawRowsEach(context.Background(), path, cfg, 0, func(row map[string]string, _ int) error {
				raw = append(raw, row["Pièce"])
				return nil
			})
			if err != nil || strings.Join(raw, ",") != "P1,P2,P3" {
				t.Fatalf("raw rows = %v, %v; want P1,P2,P3", raw, err)
			}
		})
	}
}

func TestHeaderRowErrorsReportPhysicalRows(t *testing.T) {
	for _, path := range writeTitledFixtures(t) {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			err := ParseEach(context.Background(), "bank", path, headerRowCfg(4), func(domain.Transaction, int) error { return nil })
			var rowErr *RowError
			if !errors.As(err, &rowErr) || rowErr.Row != 6 {
				t.Fatalf("err = %v, want a row error on physical row 6", err)
			}
		})
	}
}

// TestHeaderRowOneIsTheDefault checks that header_row 1 reads the file
// exactly as an unset header_row does.
func TestHeaderRowOneIsTheDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.csv")
	if err := os.WriteFile(path, []byte("Date;Pièce;Montant\n2026-01-02;P1;\"1 234,56\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(headerRow int) domain.Transaction {
		txns, err := Parse("bank", path, headerRowCfg(headerRow))
		if err != nil || len(txns) != 1 {
			t.Fatalf("header_row %d: %v, %d rows", headerRow, err, len(txns))
		}
		return txns[0]
	}
	if a, b := read(0), read(1); a.ID != b.ID || a.Location != b.Location || a.Location.Row != 2 {
		t.Fatalf("header_row 1 = %+v, unset = %+v; want both at row 2", b.Location, a.Location)
	}
}

func TestHeaderRowPastTheEnd(t *testing.T) {
	for _, path := range writeTitledFixtures(t) {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			_, err := Parse("bank", path, headerRowCfg(40))
			if err == nil || !strings.Contains(err.Error(), "read header") {
				t.Fatalf("err = %v, want a read header error", err)
			}
		})
	}
}

// TestHeaderRowTitleLinesRespectRowLimit checks that a skipped title line is
// still bounded by max_row_bytes: skipping must not read an unbounded line.
func TestHeaderRowTitleLinesRespectRowLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long.csv")
	data := strings.Repeat("x", 200<<10) + "\nDate;Pièce;Montant\n2026-01-02;P1;1\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := WithLimits(context.Background(), InputLimits{MaxRowBytes: 64 << 10})
	err := ParseEach(ctx, "bank", path, headerRowCfg(2), func(domain.Transaction, int) error { return nil })
	var limitErr *LimitError
	if !errors.As(err, &limitErr) || limitErr.Limit != LimitMaxRowBytes {
		t.Fatalf("err = %v, want a max_row_bytes limit error", err)
	}
	if _, err := Parse("bank", path, headerRowCfg(2)); err != nil {
		t.Fatalf("without limits: %v", err)
	}
}

// TestCSVHeaderRowLineCounting checks that header_row counts lines, blank
// lines included, and that a record spanning lines still reports where it
// starts.
func TestCSVHeaderRowLineCounting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "multiline.csv")
	data := "Title\n\nDate;Pièce;Montant\n2026-01-02;\"P1\nsecond line\";1\n2026-01-03;P2;2\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	txns, err := Parse("bank", path, headerRowCfg(3))
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || txns[0].Location.Row != 4 || txns[1].Location.Row != 5 || txns[1].Location.Line != 6 {
		t.Fatalf("locations = %+v, %+v; want rows 4 and 5, the second starting on line 6", txns[0].Location, txns[1].Location)
	}
}
