package reconcile

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
)

// TestBalanceParity checks that the streaming and partitioned backends report
// the same statement balance. Partitioned spill files hold rows partition by
// partition, so the balance must be tallied in file order during staging,
// over exactly the rows that survive filter and on_row_error: skip.
func TestBalanceParity(t *testing.T) {
	dir := t.TempDir()
	var bank, ledger strings.Builder
	bank.WriteString("date,ref,kind,amount,balance\n")
	ledger.WriteString("date,ref,amount\n")
	// The bank lists rows newest first with the balance after each row.
	const opening = int64(500000)
	type row struct{ date, ref, kind, amount, balance string }
	rows := make([]row, 0, 60)
	balance := opening
	for i := 0; i < 60; i++ {
		amount := int64((i%7 - 3) * 1234)
		balance += amount
		r := row{
			date:    fmt.Sprintf("2024-03-%02d", i/3+1),
			ref:     fmt.Sprintf("R%02d", i),
			kind:    "card",
			amount:  fmt.Sprintf("%.2f", float64(amount)/100),
			balance: fmt.Sprintf("%.2f", float64(balance)/100),
		}
		switch {
		case i%17 == 4:
			r.kind = "fee" // filtered out
		case i%19 == 6:
			r.amount = "" // skipped
		case i%5 == 2:
			r.balance = "" // printed once per day
		}
		rows = append(rows, r)
		fmt.Fprintf(&ledger, "%s,%s,%s\n", r.date, r.ref, fmt.Sprintf("%.2f", float64(amount)/100))
	}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		fmt.Fprintf(&bank, "%s,%s,%s,%s,%s\n", r.date, r.ref, r.kind, r.amount, r.balance)
	}
	bankPath := filepath.Join(dir, "bank.csv")
	ledgerPath := filepath.Join(dir, "ledger.csv")
	for path, data := range map[string]string{bankPath: bank.String(), ledgerPath: ledger.String()} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bankCfg := config.ParserCfg{
		Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true,
		OnRowError: config.RowErrorSkip,
		Filter:     []config.RowFilterCfg{{Column: "kind", Equals: new("card")}},
		Balance:    &config.BalanceCfg{RunningCol: "balance", OpeningMinor: new(opening)},
	}
	ledgerCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true}
	pair := config.Pair{Left: "bank", Right: "ledger", DateWindow: "0d"}

	run := func(t *testing.T, partitioned bool) parser.InputCount {
		stats := parser.NewInputStats()
		ctx := parser.WithInputStats(context.Background(), stats)
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if partitioned {
			err = ReconcilePartitioned(ctx, "p", "bank", "ledger", bankPath, ledgerPath, bankCfg, ledgerCfg, pair, w, 0, 4)
		} else {
			idx := NewMemoryIndex()
			err = ReconcileStreaming(ctx, "p", "bank", "ledger", bankPath, ledgerPath, bankCfg, ledgerCfg, pair, idx, w, 0)
			_ = idx.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		count, ok := stats.Lookup("bank", bankPath)
		if !ok || count.Balance == nil {
			t.Fatalf("bank balance not recorded: %+v", count)
		}
		return count
	}

	stream, part := run(t, false), run(t, true)
	if !reflect.DeepEqual(stream.Balance, part.Balance) {
		t.Fatalf("partitioned balance differs from streaming\nstreaming:   %+v\npartitioned: %+v", *stream.Balance, *part.Balance)
	}
	got := stream.Balance.BalanceSummary("bank", bankCfg.Balance)
	if got.Rows != stream.RowsKept || got.RunningOrder != parser.OrderNewestFirst || *got.ClosingMinor != balance {
		t.Fatalf("balance = %+v (rows kept %d), want newest-first closing %d", got, stream.RowsKept, balance)
	}
	// Filtered and skipped rows are not in the movement, so the stated
	// opening plus movement falls short of the bank's closing balance.
	if got.Status != "diff" || *got.DifferenceMinor == 0 {
		t.Fatalf("balance = %+v, want a diff for the rows left out", got)
	}
}
