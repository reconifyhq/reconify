package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/index"
	"github.com/reconifyhq/reconify/engine/parser"
)

// locationFixture writes a ledger and a bank statement whose records span
// lines, include blank lines, repeat references, and are partly filtered, so
// physical rows, CSV lines, and data-row IDs all diverge.
func locationFixture(t *testing.T) (left, right string) {
	t.Helper()
	var l, r strings.Builder
	l.WriteString("date,amount,reference,name,account\n")
	r.WriteString("date,amount,reference,name\n")
	for i := 0; i < 60; i++ {
		ref := fmt.Sprintf("R%02d", i)
		if i%10 == 9 {
			ref = fmt.Sprintf("R%02d", i-1) // a duplicate reference
		}
		name := "plain"
		if i%3 == 0 {
			name = "\"spans\ntwo lines\""
		}
		account := "512000"
		if i%7 == 0 {
			account = "401000" // excluded by the filter
		}
		fmt.Fprintf(&l, "2024-01-%02d,%d.00,%s,%s,%s\n", i%28+1, 100+i, ref, name, account)
		if i%5 == 0 {
			l.WriteString("\n")
		}
		if i%4 != 3 {
			amount := 100 + i
			if i%6 == 0 {
				amount++ // an amount difference
			}
			fmt.Fprintf(&r, "2024-01-%02d,%d.00,%s,%s\n", i%28+1, amount, ref, name)
		}
	}
	dir := t.TempDir()
	left, right = filepath.Join(dir, "ledger.csv"), filepath.Join(dir, "bank.csv")
	for path, data := range map[string]string{left: l.String(), right: r.String()} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return left, right
}

// eventTransactions returns every transaction object in an NDJSON result.
func eventTransactions(t *testing.T, data []byte) []domain.Transaction {
	t.Helper()
	var txns []domain.Transaction
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if _, ok := x["id"]; ok {
				if _, ok := x["source"]; ok {
					raw, _ := json.Marshal(x)
					var tx domain.Transaction
					if err := json.Unmarshal(raw, &tx); err != nil {
						t.Fatal(err)
					}
					txns = append(txns, tx)
					return
				}
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		walk(event["data"])
	}
	return txns
}

// TestLocationIdenticalInEveryBackend checks that every transaction in every
// event, from every backend, carries the location the parser assigns to that
// row of the original file, under its configured name.
func TestLocationIdenticalInEveryBackend(t *testing.T) {
	left, right := locationFixture(t)
	leftCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "reference", NameCol: "name", SkipRaw: true,
		Filter: []config.RowFilterCfg{{Column: "account", Equals: ptrString("512000")}}}
	rightCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "reference", NameCol: "name", SkipRaw: true}
	names := map[string]string{left: "data/ledger.csv", right: "data/bank.csv"}
	ctx := parser.WithLocationNames(context.Background(), names)

	want := map[string]domain.Location{}
	multiline := 0
	for path, cfg := range map[string]config.ParserCfg{left: leftCfg, right: rightCfg} {
		source := map[string]string{left: "ledger", right: "bank"}[path]
		if err := parser.ParseEach(ctx, source, path, cfg, func(tx domain.Transaction, _ int) error {
			want[tx.ID] = tx.Location
			if tx.Location.Line != 0 {
				multiline++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if multiline == 0 {
		t.Fatal("fixture has no rows whose line differs from their row")
	}

	referencePair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}
	groupedPair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d", Passes: []config.PassConfig{
		{Type: config.PassTypeReferenceOneToOne}, {Type: config.PassTypeOneToMany, GroupBy: "reference"},
	}}
	runs := map[string]func(w ResultWriter) error{
		"memory": func(w ResultWriter) error {
			idx := NewMemoryIndex()
			defer func() { _ = idx.Close() }()
			return ReconcileStreaming(ctx, "p", "ledger", "bank", left, right, leftCfg, rightCfg, referencePair, idx, w, 0)
		},
		"disk": func(w ResultWriter) error {
			idx, err := index.NewDiskIndex(t.TempDir())
			if err != nil {
				return err
			}
			defer func() { _ = idx.Close() }()
			return ReconcileStreaming(ctx, "p", "ledger", "bank", left, right, leftCfg, rightCfg, referencePair, idx, w, 0)
		},
		"partitioned": func(w ResultWriter) error {
			return ReconcilePartitioned(ctx, "p", "ledger", "bank", left, right, leftCfg, rightCfg, referencePair, w, 0, 4)
		},
		"partitioned-grouped": func(w ResultWriter) error {
			return ReconcilePartitioned(ctx, "p", "ledger", "bank", left, right, leftCfg, rightCfg, groupedPair, w, 0, 4)
		},
		"partitioned-multisource": func(w ResultWriter) error {
			return ReconcilePartitionedMultiSource(ctx, "p", "ledger", left, leftCfg,
				[]PartitionedCounterpartInput{{SourceName: "bank", RightPath: right, ParserCfg: rightCfg}}, referencePair, w, 0, 4)
		},
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			w, err := NewResultWriter("ndjson", &buf)
			if err != nil {
				t.Fatal(err)
			}
			if err := run(w); err != nil {
				t.Fatal(err)
			}
			txns := eventTransactions(t, buf.Bytes())
			if len(txns) == 0 {
				t.Fatal("no transactions in output")
			}
			seenLine := false
			for _, tx := range txns {
				loc, ok := want[tx.ID]
				if !ok {
					t.Fatalf("output transaction %q was not parsed from the inputs", tx.ID)
				}
				if tx.Location != loc {
					t.Fatalf("%s location = %+v, want %+v", tx.ID, tx.Location, loc)
				}
				seenLine = seenLine || loc.Line != 0
			}
			if !seenLine {
				t.Fatal("output exercised no row whose line differs from its row")
			}
		})
	}
}

func ptrString(s string) *string { return &s }
