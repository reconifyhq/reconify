package reconcile

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
)

// TestSplitAmountLedgerMatchesSingleColumnLedger checks that a ledger with
// separate debit and credit columns reconciles against a signed bank
// statement exactly like the equivalent single signed-amount ledger, in the
// streaming and partitioned backends.
func TestSplitAmountLedgerMatchesSingleColumnLedger(t *testing.T) {
	dir := t.TempDir()
	write := func(name, header string, row func(i int) string) string {
		var b strings.Builder
		b.WriteString(header + "\n")
		for i := 0; i < 60; i++ {
			b.WriteString(row(i) + "\n")
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	amount := func(i int) string { return fmt.Sprintf("%d,%02d", 100+i, i) }
	signed := func(i int) string {
		if i%2 == 0 {
			return amount(i)
		}
		return "-" + amount(i)
	}
	splitLedger := write("split.csv", "date,ref,debit,credit", func(i int) string {
		if i%2 == 0 {
			return fmt.Sprintf("2024-01-%02d,R%02d,\"%s\",", i%28+1, i, amount(i))
		}
		return fmt.Sprintf("2024-01-%02d,R%02d,,\"%s\"", i%28+1, i, amount(i))
	})
	singleLedger := write("single.csv", "date,ref,amount", func(i int) string {
		return fmt.Sprintf("2024-01-%02d,R%02d,\"%s\"", i%28+1, i, signed(i))
	})
	// The bank misses every fifth line and books every seventh with a
	// different amount, so the comparison covers matches, diffs, and
	// unmatched rows on both sides.
	bank := write("bank.csv", "date,ref,amount", func(i int) string {
		if i%5 == 4 {
			return fmt.Sprintf("2024-01-%02d,X%02d,\"1,00\"", i%28+1, i)
		}
		value := signed(i)
		if i%7 == 3 {
			value = strings.Replace(value, ",", "5,", 1)
		}
		return fmt.Sprintf("2024-01-%02d,R%02d,\"%s\"", i%28+1, i, value)
	})

	base := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", Decimal: ",", Multiplier: 100, RefCol: "ref", SkipRaw: true}
	singleCfg := base
	singleCfg.AmountCol = "amount"
	splitCfg := base
	splitCfg.DebitCol, splitCfg.CreditCol = "debit", "credit"
	pair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}

	run := func(t *testing.T, ledgerPath string, ledgerCfg config.ParserCfg, partitioned bool) string {
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if partitioned {
			err = ReconcilePartitioned(context.Background(), "p", "ledger", "bank", ledgerPath, bank, ledgerCfg, singleCfg, pair, w, 0, 4)
		} else {
			idx := NewMemoryIndex()
			err = ReconcileStreaming(context.Background(), "p", "ledger", "bank", ledgerPath, bank, ledgerCfg, singleCfg, pair, idx, w, 0)
			if closeErr := idx.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		// The two ledgers are different files; every other byte must match.
		return strings.ReplaceAll(buf.String(), ledgerPath, "LEDGER")
	}

	for _, partitioned := range []bool{false, true} {
		t.Run(fmt.Sprintf("partitioned=%v", partitioned), func(t *testing.T) {
			want := run(t, singleLedger, singleCfg, partitioned)
			got := run(t, splitLedger, splitCfg, partitioned)
			if got != want {
				t.Fatalf("split ledger result differs from single-column ledger\nsplit:\n%.2000s\nsingle:\n%.2000s", got, want)
			}
			for _, event := range []string{`"type":"match"`, `"type":"amount_diff"`, `"type":"unmatched_left"`, `"type":"unmatched_right"`} {
				if !strings.Contains(got, event) {
					t.Fatalf("fixture did not exercise %s:\n%s", event, got)
				}
			}
		})
	}
}
