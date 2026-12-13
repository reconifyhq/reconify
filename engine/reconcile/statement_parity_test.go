package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
)

// TestStatementFormatsReconcileLikeTheirCSV is the acceptance check for bank
// statement parsers: the same statement as OFX (SGML and XML), camt.053 (two
// message versions), MT940, and CSV reconciles against one ledger with
// identical events and summary, once the file location of each row is set
// aside.
func TestStatementFormatsReconcileLikeTheirCSV(t *testing.T) {
	dir := filepath.Join("..", "parser", "testdata", "statements")
	ledgerPath := filepath.Join(dir, "ledger.csv")
	csvCfg := config.ParserCfg{
		Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100,
		CurrencyCol: "currency", RefCol: "reference", NameCol: "counterparty", SkipRaw: true,
	}
	pair := config.Pair{Left: "bank", Right: "ledger", DateWindow: "3d", NameMode: "tokens"}

	run := func(t *testing.T, bankPath string, bankCfg config.ParserCfg) ([]map[string]any, parser.InputCount) {
		t.Helper()
		stats := parser.NewInputStats()
		ctx := parser.WithInputStats(context.Background(), stats)
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		idx := NewMemoryIndex()
		defer func() { _ = idx.Close() }()
		if err := ReconcileStreaming(ctx, "p", "bank", "ledger", bankPath, ledgerPath, bankCfg, csvCfg, pair, idx, w, 0); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		var events []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var event map[string]any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("decode %q: %v", line, err)
			}
			events = append(events, stripKeys(event, "location", "raw").(map[string]any))
		}
		count, _ := stats.Lookup("bank", bankPath)
		return events, count
	}

	want, _ := run(t, filepath.Join(dir, "statement.csv"), csvCfg)
	if len(want) < 6 {
		t.Fatalf("CSV baseline produced %d events, want matches, a diff, and unmatched rows", len(want))
	}
	for _, tc := range []struct {
		name, file, parserType string
		opening                bool
	}{
		{"ofx 1.02 sgml", "statement.ofx", "ofx", false},
		{"ofx 2.1.1 xml", "statement_v2.ofx", "auto", false},
		{"camt.053.001.08", "camt053_v08.xml", "camt053", true},
		{"camt.053.001.02", "camt053_v02.xml", "auto", true},
		{"mt940", "statement.sta", "auto", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, count := run(t, filepath.Join(dir, tc.file), config.ParserCfg{Type: tc.parserType, SkipRaw: true})
			if !reflect.DeepEqual(got, want) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(want, "", "  ")
				t.Fatalf("events differ from the CSV statement\ngot:  %s\nwant: %s", gotJSON, wantJSON)
			}
			if count.Balance == nil || !count.Balance.Statement {
				t.Fatalf("statement balance not tallied: %+v", count)
			}
			summary := count.Balance.BalanceSummary("bank", nil)
			if summary.ClosingMinor == nil || *summary.ClosingMinor != 244475 || summary.MovementMinor != 144475 || summary.Currency != "EUR" {
				t.Fatalf("balance = %+v, want closing 244475 and movement 144475 EUR", summary)
			}
			if tc.opening {
				if summary.Status != "match" || *summary.OpeningMinor != 100000 || summary.OpeningFrom != "statement" {
					t.Fatalf("balance = %+v, want a statement opening of 100000 that matches", summary)
				}
			} else if summary.Status != "unchecked" || summary.Reason != "opening_unknown" {
				t.Fatalf("balance = %+v, want unchecked: OFX states no opening balance", summary)
			}
		})
	}
}

// stripKeys removes keys from every object in a decoded JSON value.
func stripKeys(v any, keys ...string) any {
	switch val := v.(type) {
	case map[string]any:
		for _, k := range keys {
			delete(val, k)
		}
		for k, child := range val {
			val[k] = stripKeys(child, keys...)
		}
	case []any:
		for i, child := range val {
			val[i] = stripKeys(child, keys...)
		}
	}
	return v
}
