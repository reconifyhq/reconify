package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

func writeInput(t *testing.T, name, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func parseCounted(t *testing.T, path string, cfg config.ParserCfg) ([]domain.Transaction, InputCount, error) {
	t.Helper()
	stats := NewInputStats()
	txns, err := parseWithStats(stats, path, cfg)
	count, _ := stats.Lookup("invoices", path)
	return txns, count, err
}

func TestAmountRounds(t *testing.T) {
	for _, tt := range []struct {
		cell       string
		multiplier int64
		want       bool
	}{
		{"1.005", 100, true},
		{"1.0100", 100, false},
		{"1.01", 100, false},
		{"100", 100, false},
		{"(1.005)", 100, true},
		{"$1.005", 100, true},
		{"1.005", 1000, false},
		{"1.5", 1, true},
		{"1.0", 1, false},
		{"0.001", 100, true},
		{"not a number", 100, false},
		{"", 100, false},
	} {
		if got := AmountRounds(tt.cell, ".", "", tt.multiplier, false); got != tt.want {
			t.Errorf("AmountRounds(%q, %d) = %v, want %v", tt.cell, tt.multiplier, got, tt.want)
		}
	}
}

func TestRoundedAmountsAreCountedInEveryFormat(t *testing.T) {
	dir := t.TempDir()
	csvPath, jsonPath, xlsxPath := filepath.Join(dir, "a.csv"), filepath.Join(dir, "a.ndjson"), filepath.Join(dir, "a.xlsx")
	if err := os.WriteFile(csvPath, []byte("Date,Reference,Amount\n2026-11-03,A,1.0100\n2026-11-04,B,1.005\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, []byte(`{"Date":"2026-11-03","Reference":"A","Amount":"1.0100"}`+"\n"+`{"Date":"2026-11-04","Reference":"B","Amount":"1.005"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := excelize.NewFile()
	for i, row := range [][]any{{"Date", "Reference", "Amount"}, {"2026-11-03", "A", "1.0100"}, {"2026-11-04", "B", "1.005"}} {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow("Sheet1", cell, &row); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{csvPath, jsonPath, xlsxPath} {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			txns, count, err := parseCounted(t, path, invoiceCfg)
			if err != nil {
				t.Fatal(err)
			}
			if len(txns) != 2 || txns[0].Amount != 101 || txns[1].Amount != 101 {
				t.Fatalf("transactions = %+v", txns)
			}
			want := domain.RoundedRow{File: path, Row: wantRow(path, 2), Column: "Amount", Value: "1.005"}
			if filepath.Ext(path) == ".xlsx" {
				want.Sheet = "Sheet1"
			}
			if count.RowsRounded != 1 || !reflect.DeepEqual(count.Rounded, []domain.RoundedRow{want}) {
				t.Fatalf("count = %+v, want one rounded cell %+v", count, want)
			}
		})
	}
}

func TestRoundedSplitFinancialAndBalanceColumns(t *testing.T) {
	path := writeInput(t, "a.csv", "Date,Reference,Debit,Credit,Net,Fee,Balance\n"+
		"2026-11-03,A,1.00,,1.001,0.002,5.00\n"+
		"2026-11-04,B,,2.005,2.00,0.00,2.9999\n"+
		"2026-11-05,C,1.00,,1.00,0.00,3.00\n")
	cfg := invoiceCfg
	cfg.AmountCol, cfg.DebitCol, cfg.CreditCol = "", "Debit", "Credit"
	cfg.Financials = &config.FinancialsCfg{NetCol: "Net", Fields: map[string]string{"fee": "Fee"}}
	cfg.Balance = &config.BalanceCfg{RunningCol: "Balance"}
	_, count, err := parseCounted(t, path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, cell := range count.Rounded {
		got = append(got, cell.Column+"="+cell.Value)
	}
	// Two cells of row 2 are listed, but it is one rounded row.
	if count.RowsRounded != 2 || len(got) != 4 ||
		!strings.Contains(strings.Join(got[:2], " "), "Net=1.001") || !strings.Contains(strings.Join(got[:2], " "), "Fee=0.002") ||
		!strings.Contains(strings.Join(got[2:], " "), "Credit=2.005") || !strings.Contains(strings.Join(got[2:], " "), "Balance=2.9999") {
		t.Fatalf("rounded %d rows: %v", count.RowsRounded, got)
	}
}

func TestRoundedRowsListIsCapped(t *testing.T) {
	path := writeInput(t, "a.csv", "Date,Reference,Amount\n"+strings.Repeat("2026-11-03,A,1.005\n", domain.MaxRoundedRowsListed+50))
	_, count, err := parseCounted(t, path, invoiceCfg)
	if err != nil {
		t.Fatal(err)
	}
	if count.RowsRounded != domain.MaxRoundedRowsListed+50 || len(count.Rounded) != domain.MaxRoundedRowsListed {
		t.Fatalf("rounded %d rows, listed %d", count.RowsRounded, len(count.Rounded))
	}
}

func TestOnExtraPrecisionFail(t *testing.T) {
	path := writeInput(t, "a.csv", "Date,Reference,Amount\n2026-11-03,A,1.0100\n2026-11-04,B,1.005\n2026-11-05,C,3.00\n")
	cfg := invoiceCfg
	cfg.OnExtraPrecision = config.ExtraPrecisionFail
	_, _, err := parseCounted(t, path, cfg)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Row != 3 || rowErr.Column != "Amount" || rowErr.Value != "1.005" || !rowErr.ExtraPrecision || rowErr.BlankAmount {
		t.Fatalf("error = %v (%+v), want row 3 column Amount", err, rowErr)
	}

	// on_row_error decides what the failed row does.
	cfg.OnRowError = config.RowErrorSkip
	txns, count, err := parseCounted(t, path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || count.RowsSkipped != 1 || count.Skipped[0].Value != "1.005" || count.RowsRounded != 0 {
		t.Fatalf("%d transactions, count = %+v", len(txns), count)
	}
}

func TestStatedCurrency(t *testing.T) {
	path := writeInput(t, "a.csv", "Date,Reference,Amount,Cur\n"+
		"2026-11-03,A,1.00,\n"+
		"2026-11-04,B,1.00,USD\n"+
		"2026-11-05,C,$1.00,\n")
	cfg := invoiceCfg
	cfg.CurrencyCol = "Cur"
	currencies := func(cfg config.ParserCfg) ([]string, InputCount) {
		txns, count, err := parseCounted(t, path, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tx := range txns {
			got = append(got, tx.Currency)
		}
		return got, count
	}
	if got, count := currencies(cfg); !reflect.DeepEqual(got, []string{"", "USD", ""}) || count.RowsWithoutCurrency != 2 {
		t.Fatalf("nothing stated: %q, %d without", got, count.RowsWithoutCurrency)
	}
	cfg.Currency = "USD"
	if got, count := currencies(cfg); !reflect.DeepEqual(got, []string{"USD", "USD", "USD"}) || count.RowsWithoutCurrency != 0 {
		t.Fatalf("USD stated: %q, %d without", got, count.RowsWithoutCurrency)
	}
	// currency_col wins over the stated currency; "$" is also a CAD symbol.
	cfg.Currency = "CAD"
	if got, _ := currencies(cfg); !reflect.DeepEqual(got, []string{"CAD", "USD", "CAD"}) {
		t.Fatalf("CAD stated: %q", got)
	}
	// "$" is not a EUR symbol, and which currency it means is unknown.
	cfg.Currency = "EUR"
	_, _, err := parseCounted(t, path, cfg)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Row != 4 || rowErr.Column != "Amount" || rowErr.Value != "$1.00" || !strings.Contains(rowErr.Reason, "parser.currency is EUR") {
		t.Fatalf("EUR stated: %v", err)
	}
	cfg.OnRowError = config.RowErrorSkip
	if got, count := currencies(cfg); !reflect.DeepEqual(got, []string{"EUR", "USD"}) || count.RowsSkipped != 1 {
		t.Fatalf("EUR stated, skipping: %q, %d skipped", got, count.RowsSkipped)
	}
}

func TestStatedCurrencyYieldsToTheCellCode(t *testing.T) {
	path := writeInput(t, "a.csv", "Date,Reference,Amount\n2026-11-03,A,EUR 1.00\n2026-11-04,B,1.00\n")
	cfg := invoiceCfg
	cfg.Currency = "USD"
	var got []string
	err := ParseEach(context.Background(), "invoices", path, cfg, func(tx domain.Transaction, _ int) error {
		got = append(got, tx.Currency)
		return nil
	})
	if err != nil || !reflect.DeepEqual(got, []string{"EUR", "USD"}) {
		t.Fatalf("currencies = %q, err = %v", got, err)
	}
}
