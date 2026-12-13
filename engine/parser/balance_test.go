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

// statementRows is a bank statement listed oldest first: each balance is the
// previous one plus the row's amount, from an opening balance of 1000.00.
var statementRows = []string{
	"2026-11-01,A1,100.00,1100.00",
	"2026-11-02,A2,-30.50,1069.50",
	"2026-11-03,A3,200.00,1269.50",
	"2026-11-04,A4,-69.50,1200.00",
}

const statementHeader = "Date,Ref,Amount,Balance"

func statementCfg(balance config.BalanceCfg) config.ParserCfg {
	return config.ParserCfg{
		Type: "csv", DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Amount",
		RefCol: "Ref", Multiplier: 100, Balance: &balance,
	}
}

// tallyStatement parses rows (under statementHeader) and returns the
// reported balance.
func tallyStatement(t *testing.T, cfg config.ParserCfg, rows []string) domain.BalanceSummary {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bank.csv")
	if err := os.WriteFile(path, []byte(statementHeader+"\n"+strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return balanceOf(t, path, cfg)
}

func balanceOf(t *testing.T, path string, cfg config.ParserCfg) domain.BalanceSummary {
	t.Helper()
	stats := NewInputStats()
	if _, err := parseWithStats(stats, path, cfg); err != nil {
		t.Fatal(err)
	}
	count, ok := stats.Lookup("invoices", path)
	if !ok || count.Balance == nil {
		t.Fatalf("no balance recorded for %s: %+v", path, count)
	}
	return count.Balance.BalanceSummary("invoices", cfg.Balance)
}

func reversed(rows []string) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[len(rows)-1-i] = row
	}
	return out
}

// minor formats an optional balance for failure messages and comparisons.
func minor(v *int64) string {
	if v == nil {
		return "absent"
	}
	return fmt.Sprint(*v)
}

type wantBalance struct {
	opening, closing, computed, difference string
	movement                               int64
	rows                                   int
	status, reason, order                  string
}

func checkBalance(t *testing.T, got domain.BalanceSummary, want wantBalance) {
	t.Helper()
	if minor(got.OpeningMinor) != want.opening || minor(got.ClosingMinor) != want.closing ||
		minor(got.ComputedClosingMinor) != want.computed || minor(got.DifferenceMinor) != want.difference ||
		got.MovementMinor != want.movement || got.Rows != want.rows ||
		got.Status != want.status || got.Reason != want.reason || got.RunningOrder != want.order {
		t.Fatalf("balance = opening %s closing %s computed %s difference %s movement %d rows %d status %s/%s order %q; want %+v",
			minor(got.OpeningMinor), minor(got.ClosingMinor), minor(got.ComputedClosingMinor), minor(got.DifferenceMinor),
			got.MovementMinor, got.Rows, got.Status, got.Reason, got.RunningOrder, want)
	}
}

func TestRunningBalanceDerivesOpeningAndClosingInEitherOrder(t *testing.T) {
	cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
	want := wantBalance{
		opening: "100000", closing: "120000", computed: "120000", difference: "0",
		movement: 20000, rows: 4, status: domain.BalanceMatch,
	}

	want.order = OrderOldestFirst
	got := tallyStatement(t, cfg, statementRows)
	checkBalance(t, got, want)
	if got.OpeningFrom != domain.BalanceFromRunning || got.ClosingFrom != domain.BalanceFromRunning {
		t.Fatalf("from = %q/%q, want running_balance", got.OpeningFrom, got.ClosingFrom)
	}

	want.order = OrderNewestFirst
	checkBalance(t, tallyStatement(t, cfg, reversed(statementRows)), want)
}

func TestRunningBalanceOrderFallsBackToDatesWithOneBalance(t *testing.T) {
	// Only one row carries a balance, so no link between balances says
	// which way the file runs; the dates do.
	rows := []string{
		"2026-11-04,A4,-69.50,1200.00",
		"2026-11-03,A3,200.00,",
		"2026-11-02,A2,-30.50,",
		"2026-11-01,A1,100.00,",
	}
	checkBalance(t, tallyStatement(t, statementCfg(config.BalanceCfg{RunningCol: "Balance"}), rows), wantBalance{
		opening: "100000", closing: "120000", computed: "120000", difference: "0",
		movement: 20000, rows: 4, status: domain.BalanceMatch, order: OrderNewestFirst,
	})
}

func TestRunningBalanceCarriesAcrossBlankCells(t *testing.T) {
	// Some banks print the balance once per day. Rows without one still
	// move the balance, before the first and after the last printed one.
	for name, rows := range map[string][]string{
		"oldest first": {
			"2026-11-01,A1,100.00,",
			"2026-11-02,A2,-30.50,1069.50",
			"2026-11-03,A3,200.00,",
			"2026-11-04,A4,-69.50,",
		},
		"newest first": {
			"2026-11-04,A4,-69.50,",
			"2026-11-03,A3,200.00,1269.50",
			"2026-11-02,A2,-30.50,1069.50",
			"2026-11-01,A1,100.00,",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := tallyStatement(t, statementCfg(config.BalanceCfg{RunningCol: "Balance"}), rows)
			if minor(got.OpeningMinor) != "100000" || minor(got.ClosingMinor) != "120000" || got.Status != domain.BalanceMatch {
				t.Fatalf("opening %s closing %s status %s, want 100000, 120000, match", minor(got.OpeningMinor), minor(got.ClosingMinor), got.Status)
			}
		})
	}
}

func TestRunningBalanceDetectsMissingRows(t *testing.T) {
	// A2 (-30.50) is missing from the export, so the balances on either
	// side of it disagree with the amounts left between them.
	missing := []string{statementRows[0], statementRows[2], statementRows[3]}
	want := wantBalance{
		opening: "100000", closing: "120000", computed: "123050", difference: "-3050",
		movement: 23050, rows: 3, status: domain.BalanceDiff, order: OrderOldestFirst,
	}
	cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
	got := tallyStatement(t, cfg, missing)
	checkBalance(t, got, want)
	msg := domain.BalanceMismatchMessage(got)
	if !strings.Contains(msg, `source "invoices": closing balance 120000 (running_balance) differs from opening 100000 + movement 23050 of 3 rows = 123050 by -3050 minor units`) {
		t.Fatalf("message = %q", msg)
	}

	// A truncated newest-first export loses its oldest rows: the opening
	// balance is then derived from the oldest row left, which is
	// consistent. The explicit opening balance catches it.
	truncated := reversed(statementRows)[:2]
	cfg = statementCfg(config.BalanceCfg{RunningCol: "Balance", OpeningMinor: new(int64(100000))})
	checkBalance(t, tallyStatement(t, cfg, truncated), wantBalance{
		opening: "100000", closing: "120000", computed: "113050", difference: "6950",
		movement: 13050, rows: 2, status: domain.BalanceDiff, order: OrderNewestFirst,
	})
}

func TestExplicitBalancesWinAndReportUnknownsAsAbsent(t *testing.T) {
	cases := map[string]struct {
		balance config.BalanceCfg
		want    wantBalance
		from    [2]string
	}{
		"opening and closing": {
			balance: config.BalanceCfg{OpeningMinor: new(int64(100000)), ClosingMinor: new(int64(120000))},
			want: wantBalance{opening: "100000", closing: "120000", computed: "120000", difference: "0",
				movement: 20000, rows: 4, status: domain.BalanceMatch},
			from: [2]string{domain.BalanceFromConfig, domain.BalanceFromConfig},
		},
		"stated closing disagrees": {
			balance: config.BalanceCfg{OpeningMinor: new(int64(100000)), ClosingMinor: new(int64(119999))},
			want: wantBalance{opening: "100000", closing: "119999", computed: "120000", difference: "-1",
				movement: 20000, rows: 4, status: domain.BalanceDiff},
			from: [2]string{domain.BalanceFromConfig, domain.BalanceFromConfig},
		},
		"opening only": {
			balance: config.BalanceCfg{OpeningMinor: new(int64(0))},
			want: wantBalance{opening: "0", closing: "absent", computed: "20000", difference: "absent",
				movement: 20000, rows: 4, status: domain.BalanceUnchecked, reason: domain.BalanceReasonClosingUnknown},
			from: [2]string{domain.BalanceFromConfig, ""},
		},
		"closing only": {
			balance: config.BalanceCfg{ClosingMinor: new(int64(120000))},
			want: wantBalance{opening: "absent", closing: "120000", computed: "absent", difference: "absent",
				movement: 20000, rows: 4, status: domain.BalanceUnchecked, reason: domain.BalanceReasonOpeningUnknown},
			from: [2]string{"", domain.BalanceFromConfig},
		},
		"explicit opening over running closing": {
			balance: config.BalanceCfg{RunningCol: "Balance", OpeningMinor: new(int64(90000))},
			want: wantBalance{opening: "90000", closing: "120000", computed: "110000", difference: "10000",
				movement: 20000, rows: 4, status: domain.BalanceDiff, order: OrderOldestFirst},
			from: [2]string{domain.BalanceFromConfig, domain.BalanceFromRunning},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := tallyStatement(t, statementCfg(tc.balance), statementRows)
			checkBalance(t, got, tc.want)
			if got.OpeningFrom != tc.from[0] || got.ClosingFrom != tc.from[1] {
				t.Fatalf("from = %q/%q, want %q/%q", got.OpeningFrom, got.ClosingFrom, tc.from[0], tc.from[1])
			}
		})
	}
}

func TestBalanceMovementExcludesFilteredAndSkippedRows(t *testing.T) {
	rows := append([]string{}, statementRows...)
	rows[1] = "2026-11-02,A2,oops,1069.50"
	cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
	cfg.OnRowError = config.RowErrorSkip
	cfg.Filter = []config.RowFilterCfg{{Column: "Ref", In: []string{"A1", "A2", "A3"}}}
	// A1 and A3 enter matching; A2 is skipped and A4 filtered. The balances
	// around them show the movement is short by A2's -30.50.
	checkBalance(t, tallyStatement(t, cfg, rows), wantBalance{
		opening: "100000", closing: "126950", computed: "130000", difference: "-3050",
		movement: 30000, rows: 2, status: domain.BalanceDiff, order: OrderOldestFirst,
	})
}

func TestRunningBalanceCellThatDoesNotParseIsARowError(t *testing.T) {
	rows := append([]string{}, statementRows...)
	rows[2] = "2026-11-03,A3,200.00,n/a"
	path := filepath.Join(t.TempDir(), "bank.csv")
	if err := os.WriteFile(path, []byte(statementHeader+"\n"+strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
	_, err := parseWithStats(NewInputStats(), path, cfg)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Row != 4 || rowErr.Column != "Balance" || rowErr.Value != "n/a" {
		t.Fatalf("err = %v, want a row error for row 4 column Balance", err)
	}

	cfg.OnRowError = config.RowErrorSkip
	got := balanceOf(t, path, cfg)
	if got.Rows != 3 || got.Status != domain.BalanceDiff {
		t.Fatalf("balance = %+v, want the skipped row out of movement and a diff", got)
	}
}

func TestBalanceWithMixedCurrenciesIsUnchecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank.csv")
	data := "Date,Ref,Amount,Currency\n2026-11-01,A1,100.00,EUR\n2026-11-02,A2,50.00,USD\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := statementCfg(config.BalanceCfg{OpeningMinor: new(int64(0)), ClosingMinor: new(int64(15000))})
	cfg.CurrencyCol = "Currency"
	got := balanceOf(t, path, cfg)
	if got.Status != domain.BalanceUnchecked || got.Reason != domain.BalanceReasonMixedCurrencies || got.Currency != "" || got.DifferenceMinor != nil {
		t.Fatalf("balance = %+v, want unchecked for mixed currencies", got)
	}
}

func TestBalanceReportsCurrencyFromColumnOrSymbol(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank.csv")
	data := "Date,Ref,Amount,Balance\n2026-11-01,A1,€100.00,€1100.00\n2026-11-02,A2,-30.50,1069.50\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got := balanceOf(t, path, statementCfg(config.BalanceCfg{RunningCol: "Balance"}))
	if got.Currency != "EUR" || got.Status != domain.BalanceMatch {
		t.Fatalf("balance = %+v, want EUR and a match", got)
	}
}

func TestBalanceTalliesJSONAndXLSXInputs(t *testing.T) {
	dir := t.TempDir()
	var ndjson strings.Builder
	f := excelize.NewFile()
	header := strings.Split(statementHeader, ",")
	values := make([]any, len(header))
	for j, v := range header {
		values[j] = v
	}
	if err := f.SetSheetRow("Sheet1", "A1", &values); err != nil {
		t.Fatal(err)
	}
	for i, row := range statementRows {
		cells := strings.Split(row, ",")
		// JSON numbers, not strings, as most JSON exports carry them.
		fmt.Fprintf(&ndjson, `{"Date":%q,"Ref":%q,"Amount":%s,"Balance":%s}`+"\n", cells[0], cells[1], cells[2], cells[3])
		values := make([]any, len(cells))
		for j, v := range cells {
			values[j] = v
		}
		cell, _ := excelize.CoordinatesToCellName(1, i+2)
		if err := f.SetSheetRow("Sheet1", cell, &values); err != nil {
			t.Fatal(err)
		}
	}
	jsonPath := filepath.Join(dir, "bank.ndjson")
	xlsxPath := filepath.Join(dir, "bank.xlsx")
	if err := os.WriteFile(jsonPath, []byte(ndjson.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{jsonPath, xlsxPath} {
		cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
		cfg.Type = "auto"
		checkBalance(t, balanceOf(t, path, cfg), wantBalance{
			opening: "100000", closing: "120000", computed: "120000", difference: "0",
			movement: 20000, rows: 4, status: domain.BalanceMatch, order: OrderOldestFirst,
		})
	}
}

func TestRecordValidatorTalliesBalance(t *testing.T) {
	cfg := statementCfg(config.BalanceCfg{RunningCol: "Balance"})
	header := strings.Split(statementHeader, ",")
	v := NewRecordValidator(context.Background(), "invoices", "bank.csv", cfg, header)
	if v == nil {
		t.Fatal("validator should tally when the source configures parser.balance")
	}
	for i, row := range statementRows {
		if keep, err := v.Keep(strings.Split(row, ","), i+1); err != nil || !keep {
			t.Fatalf("row %d: keep=%v err=%v", i+1, keep, err)
		}
	}
	checkBalance(t, v.Balance().BalanceSummary("invoices", cfg.Balance), wantBalance{
		opening: "100000", closing: "120000", computed: "120000", difference: "0",
		movement: 20000, rows: 4, status: domain.BalanceMatch, order: OrderOldestFirst,
	})
}

func TestNoBalanceRecordedWithoutConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank.csv")
	if err := os.WriteFile(path, []byte(statementHeader+"\n"+strings.Join(statementRows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := statementCfg(config.BalanceCfg{})
	cfg.Balance = nil
	stats := NewInputStats()
	if _, err := parseWithStats(stats, path, cfg); err != nil {
		t.Fatal(err)
	}
	if count, _ := stats.Lookup("invoices", path); count.Balance != nil {
		t.Fatalf("balance = %+v, want none without parser.balance", count.Balance)
	}
}
