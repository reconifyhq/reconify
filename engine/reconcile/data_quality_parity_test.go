package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
)

// warningEvents returns the warning events of an NDJSON result, as
// "code message", and the number of matches.
func warningEvents(t *testing.T, data []byte) (warnings []string, matches int) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev struct {
			Type string         `json:"type"`
			Data domain.Warning `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.Type {
		case "warning":
			warnings = append(warnings, ev.Data.Code+" "+ev.Data.Message)
		case "match", "grouped_match":
			matches++
		}
	}
	return warnings, matches
}

// TestDataQualityParity checks that every backend counts the same rounded
// amounts and rows without a currency, and warns about the currency once for
// the whole run. The partitioned backend runs the matcher once per partition,
// so it must not report partial counts.
func TestDataQualityParity(t *testing.T) {
	dir := t.TempDir()
	const rows, blanks, rounded = 40, 8, 10
	var ledger, bank, psp strings.Builder
	ledger.WriteString("date,ref,amount,cur\n")
	bank.WriteString("date,ref,amount,cur\n")
	psp.WriteString("date,ref,amount,cur\n")
	for i := 0; i < rows; i++ {
		cur, amount := "USD", fmt.Sprintf("%d.50", i+1)
		if i%5 == 2 {
			cur = ""
		}
		if i%4 == 1 {
			amount = fmt.Sprintf("%d.499", i+1)
		}
		fmt.Fprintf(&ledger, "2024-03-01,R%02d,%s,%s\n", i, amount, cur)
		fmt.Fprintf(&bank, "2024-03-01,R%02d,%d.50,USD\n", i, i+1)
		if i < 4 {
			fmt.Fprintf(&psp, "2024-03-01,S%02d,1.00,\n", i)
		}
	}
	paths := map[string]string{"ledger": ledger.String(), "bank": bank.String(), "psp": psp.String()}
	for name, data := range paths {
		paths[name] = filepath.Join(dir, name+".csv")
		if err := os.WriteFile(paths[name], []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", CurrencyCol: "cur", SkipRaw: true}
	pair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}
	grouped := pair
	grouped.Passes = []config.PassConfig{{Type: config.PassTypeOneToMany}}
	multi := config.Pair{Left: "ledger", Rights: []string{"bank", "psp"}, DateWindow: "0d"}

	currencyWarning := func(source string, n int) string {
		return fmt.Sprintf(`empty_currency source %q: %d row(s) had an empty currency and were included in monetary totals alongside currency "USD"`, source, n)
	}
	ledgerOnly := []string{currencyWarning("ledger", blanks)}
	both := []string{currencyWarning("ledger", blanks), currencyWarning("psp", 4)}

	for _, tt := range []struct {
		name string
		want []string
		run  func(ctx context.Context, w ResultWriter) error
	}{
		{"memory", ledgerOnly, func(ctx context.Context, w ResultWriter) error {
			idx := NewMemoryIndex()
			defer func() { _ = idx.Close() }()
			return ReconcileStreaming(ctx, "p", "ledger", "bank", paths["ledger"], paths["bank"], cfg, cfg, pair, idx, w, 0)
		}},
		{"partitioned", ledgerOnly, func(ctx context.Context, w ResultWriter) error {
			return ReconcilePartitioned(ctx, "p", "ledger", "bank", paths["ledger"], paths["bank"], cfg, cfg, pair, w, 0, 4)
		}},
		{"partitioned grouped", ledgerOnly, func(ctx context.Context, w ResultWriter) error {
			return ReconcilePartitioned(ctx, "p", "ledger", "bank", paths["ledger"], paths["bank"], cfg, cfg, grouped, w, 0, 4)
		}},
		{"multi-source", both, func(ctx context.Context, w ResultWriter) error {
			streams := []CounterpartStream{
				{SourceName: "bank", RightPath: paths["bank"], RightCfg: cfg, Index: NewMemoryIndex()},
				{SourceName: "psp", RightPath: paths["psp"], RightCfg: cfg, Index: NewMemoryIndex()},
			}
			return ReconcileStreamingMultiSource(ctx, "p", "ledger", paths["ledger"], cfg, streams, multi, w, 0)
		}},
		{"partitioned multi-source", both, func(ctx context.Context, w ResultWriter) error {
			return ReconcilePartitionedMultiSource(ctx, "p", "ledger", paths["ledger"], cfg, []PartitionedCounterpartInput{
				{SourceName: "bank", RightPath: paths["bank"], ParserCfg: cfg},
				{SourceName: "psp", RightPath: paths["psp"], ParserCfg: cfg},
			}, multi, w, 0, 4)
		}},
		{"multi-source batch", both, func(ctx context.Context, w ResultWriter) error {
			txns := map[string][]domain.Transaction{}
			for name, path := range paths {
				err := parser.ParseEach(ctx, name, path, cfg, func(tx domain.Transaction, _ int) error {
					txns[name] = append(txns[name], tx)
					return nil
				})
				if err != nil {
					return err
				}
			}
			res, err := ReconcileMultiSource("p", "ledger", txns["ledger"], []CounterpartInput{
				{SourceName: "bank", Transactions: txns["bank"]}, {SourceName: "psp", Transactions: txns["psp"]},
			}, multi)
			if err != nil {
				return err
			}
			return WriteResultEvents(w, res, false)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stats := parser.NewInputStats()
			var buf bytes.Buffer
			w, err := NewResultWriter("ndjson", &buf)
			if err != nil {
				t.Fatal(err)
			}
			if err := tt.run(parser.WithInputStats(context.Background(), stats), w); err != nil {
				t.Fatal(err)
			}
			warnings, matches := warningEvents(t, buf.Bytes())
			if !reflect.DeepEqual(warnings, tt.want) {
				t.Errorf("warnings = %q\nwant %q", warnings, tt.want)
			}
			if matches != rows {
				t.Errorf("%d matches, want %d", matches, rows)
			}
			count, _ := stats.Lookup("ledger", paths["ledger"])
			if count.RowsKept != rows || count.RowsWithoutCurrency != blanks || count.RowsRounded != rounded || len(count.Rounded) != rounded {
				t.Fatalf("ledger count = %+v", count)
			}
			if want := (domain.RoundedRow{File: paths["ledger"], Row: 3, Column: "amount", Value: "2.499"}); count.Rounded[0] != want {
				t.Errorf("first rounded cell = %+v, want %+v", count.Rounded[0], want)
			}
		})
	}
}

// TestStatedCurrencyIsCheckedBeforeMatching checks that a source stated to be
// EUR cannot match one whose rows say USD.
func TestStatedCurrencyIsCheckedBeforeMatching(t *testing.T) {
	dir := t.TempDir()
	bankPath, booksPath := filepath.Join(dir, "bank.csv"), filepath.Join(dir, "books.csv")
	for path, data := range map[string]string{
		bankPath:  "date,ref,amount,cur\n2024-03-01,A,1.00,USD\n",
		booksPath: "date,ref,amount\n2024-03-01,A,1.00\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bankCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", CurrencyCol: "cur"}
	pair := config.Pair{Left: "bank", Right: "books", DateWindow: "0d"}
	for currency, wantErr := range map[string]bool{"USD": false, "EUR": true} {
		booksCfg := bankCfg
		booksCfg.CurrencyCol, booksCfg.Currency = "", currency
		for _, partitioned := range []bool{false, true} {
			var buf bytes.Buffer
			w, err := NewResultWriter("ndjson", &buf)
			if err != nil {
				t.Fatal(err)
			}
			if partitioned {
				err = ReconcilePartitioned(context.Background(), "p", "bank", "books", bankPath, booksPath, bankCfg, booksCfg, pair, w, 0, 2)
			} else {
				idx := NewMemoryIndex()
				err = ReconcileStreaming(context.Background(), "p", "bank", "books", bankPath, booksPath, bankCfg, booksCfg, pair, idx, w, 0)
				_ = idx.Close()
			}
			if wantErr != (err != nil && strings.Contains(err.Error(), "mixed currencies")) {
				t.Errorf("books stated %s, partitioned %v: err = %v", currency, partitioned, err)
			}
			if warnings, _ := warningEvents(t, append(buf.Bytes(), `{"type":""}`...)); len(warnings) != 0 {
				t.Errorf("books stated %s, partitioned %v: warnings = %q", currency, partitioned, warnings)
			}
		}
	}
}
