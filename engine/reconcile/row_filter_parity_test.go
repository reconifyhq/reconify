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
	"github.com/reconifyhq/reconify/engine/parser"
)

// TestRowFilterMatchesPrefilteredFile checks that a full ledger filtered to
// the bank account reconciles like a file holding only the bank lines, in
// the streaming and partitioned backends, and that both backends record the
// same input counts.
func TestRowFilterMatchesPrefilteredFile(t *testing.T) {
	dir := t.TempDir()
	var full, bankOnly, bank strings.Builder
	full.WriteString("date,account,ref,amount\n")
	bankOnly.WriteString("date,account,ref,amount\n")
	bank.WriteString("date,ref,amount\n")
	for i := 0; i < 80; i++ {
		date := fmt.Sprintf("2024-02-%02d", i%28+1)
		amount := fmt.Sprintf("%d.%02d", 50+i, i)
		bankLine := fmt.Sprintf("%s,512000,R%02d,%s\n", date, i, amount)
		full.WriteString(bankLine)
		bankOnly.WriteString(bankLine)
		// The counterpart entry on another account shares the reference
		// and would create duplicates and false matches if kept.
		fmt.Fprintf(&full, "%s,411000,R%02d,-%s\n", date, i, amount)
		switch {
		case i%9 == 4: // missing from the bank
		case i%7 == 2:
			fmt.Fprintf(&bank, "%s,R%02d,%d.00\n", date, i, 999+i)
		default:
			fmt.Fprintf(&bank, "%s,R%02d,%s\n", date, i, amount)
		}
	}
	bank.WriteString("2024-02-01,EXTRA,1.00\n")
	write := func(name, data string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fullPath, bankOnlyPath, bankPath := write("full.csv", full.String()), write("bank_only.csv", bankOnly.String()), write("bank.csv", bank.String())

	ledgerCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true}
	filteredCfg := ledgerCfg
	equals := "512000"
	filteredCfg.Filter = []config.RowFilterCfg{{Column: "account", Equals: &equals}}
	bankCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true}
	pair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}

	type outcome struct {
		Summary map[string]any
		Refs    []string
	}
	run := func(t *testing.T, ledgerPath string, cfg config.ParserCfg, partitioned bool) (outcome, *parser.InputStats) {
		stats := parser.NewInputStats()
		ctx := parser.WithInputStats(context.Background(), stats)
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if partitioned {
			err = ReconcilePartitioned(ctx, "p", "ledger", "bank", ledgerPath, bankPath, cfg, bankCfg, pair, w, 0, 4)
		} else {
			idx := NewMemoryIndex()
			err = ReconcileStreaming(ctx, "p", "ledger", "bank", ledgerPath, bankPath, cfg, bankCfg, pair, idx, w, 0)
			_ = idx.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		// IDs carry the physical row, which differs between the two files;
		// compare event types, references, and the summary instead.
		var out outcome
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var ev struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Type == "summary" {
				out.Summary = ev.Data
				continue
			}
			out.Refs = append(out.Refs, ev.Type+":"+fmt.Sprint(refOf(ev.Data)))
		}
		return out, stats
	}

	for _, partitioned := range []bool{false, true} {
		t.Run(fmt.Sprintf("partitioned=%v", partitioned), func(t *testing.T) {
			want, _ := run(t, bankOnlyPath, ledgerCfg, partitioned)
			got, stats := run(t, fullPath, filteredCfg, partitioned)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("filtered result differs from pre-filtered result\ngot:  %+v\nwant: %+v", got, want)
			}
			if want.Summary["matched"] == float64(0) || want.Summary["amount_diff_count"] == float64(0) || want.Summary["unmatched_left"] == float64(0) {
				t.Fatalf("fixture does not exercise matches, diffs and unmatched: %v", want.Summary)
			}
			count, ok := stats.Lookup("ledger", fullPath)
			if !ok || count.RowsRead != 160 || count.RowsKept != 80 {
				t.Fatalf("ledger input count = %+v (recorded %v), want 160 read, 80 kept", count, ok)
			}
		})
	}
}

// refOf returns the reference of a single-row or paired event payload.
func refOf(data map[string]any) any {
	if ref, ok := data["reference"]; ok {
		return ref
	}
	if left, ok := data["left"].(map[string]any); ok {
		return left["reference"]
	}
	return nil
}
