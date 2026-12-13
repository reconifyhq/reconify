package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
)

// TestOnRowErrorSkipParity checks that under on_row_error: skip the streaming
// and partitioned backends emit the same events, keep each surviving row's
// original ID, and report the same skipped rows by their original row in the
// input. Partitioned staging must drop bad rows before they reach the
// positional spill sidecars, or every later ID would shift.
func TestOnRowErrorSkipParity(t *testing.T) {
	dir := t.TempDir()
	var ledger, bank strings.Builder
	ledger.WriteString("date,ref,amount\n")
	bank.WriteString("date,ref,amount\n")
	var wantSkipped []domain.SkippedRow
	ledgerPath := filepath.Join(dir, "ledger.csv")
	for i := 0; i < 60; i++ {
		date := fmt.Sprintf("2024-03-%02d", i%28+1)
		amount := fmt.Sprintf("%d.%02d", 10+i, i)
		physical := i + 2
		switch {
		case i%11 == 3: // draft with a blank amount
			fmt.Fprintf(&ledger, "%s,R%02d,\n", date, i)
			wantSkipped = append(wantSkipped, domain.SkippedRow{File: ledgerPath, Row: physical, Column: "amount", Reason: `amount column "amount" is empty`})
		case i%13 == 5: // date in the wrong layout
			fmt.Fprintf(&ledger, "03/%02d/2024,R%02d,%s\n", i%28+1, i, amount)
		default:
			fmt.Fprintf(&ledger, "%s,R%02d,%s\n", date, i, amount)
		}
		fmt.Fprintf(&bank, "%s,R%02d,%s\n", date, i, amount)
	}
	bankPath := filepath.Join(dir, "bank.csv")
	for path, data := range map[string]string{ledgerPath: ledger.String(), bankPath: bank.String()} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ledgerCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true, OnRowError: config.RowErrorSkip}
	bankCfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "ref", SkipRaw: true}
	pair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}

	run := func(t *testing.T, partitioned bool) ([]string, parser.InputCount) {
		stats := parser.NewInputStats()
		ctx := parser.WithInputStats(context.Background(), stats)
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if partitioned {
			err = ReconcilePartitioned(ctx, "p", "ledger", "bank", ledgerPath, bankPath, ledgerCfg, bankCfg, pair, w, 0, 4)
		} else {
			idx := NewMemoryIndex()
			err = ReconcileStreaming(ctx, "p", "ledger", "bank", ledgerPath, bankPath, ledgerCfg, bankCfg, pair, idx, w, 0)
			_ = idx.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		var events []string
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var ev struct {
				Type string `json:"type"`
				Data struct {
					Left  *domain.Transaction `json:"left"`
					Right *domain.Transaction `json:"right"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Type == "match" && ev.Data.Left != nil && ev.Data.Right != nil {
				// A surviving row keeps the ID and location of its physical row.
				if want := fmt.Sprintf("ledger-%d", ev.Data.Left.Location.Row-1); ev.Data.Left.ID != want {
					t.Fatalf("left %s reports location row %d", ev.Data.Left.ID, ev.Data.Left.Location.Row)
				}
				events = append(events, "match:"+ev.Data.Left.ID+"="+ev.Data.Right.ID)
			} else if ev.Type != "summary" {
				events = append(events, ev.Type)
			}
		}
		count, ok := stats.Lookup("ledger", ledgerPath)
		if !ok {
			t.Fatal("ledger input counts not recorded")
		}
		return events, count
	}

	streamEvents, streamCount := run(t, false)
	partEvents, partCount := run(t, true)
	sort.Strings(streamEvents)
	sort.Strings(partEvents)
	if !reflect.DeepEqual(streamEvents, partEvents) {
		t.Fatalf("partitioned events differ from streaming\nstreaming:   %v\npartitioned: %v", streamEvents, partEvents)
	}
	if !reflect.DeepEqual(streamCount, partCount) {
		t.Fatalf("partitioned input counts differ from streaming\nstreaming:   %+v\npartitioned: %+v", streamCount, partCount)
	}
	if streamCount.RowsRead != 60 || streamCount.RowsSkipped == 0 || streamCount.RowsKept != 60-streamCount.RowsSkipped {
		t.Fatalf("input counts = %+v", streamCount)
	}
	var blanks []domain.SkippedRow
	for _, row := range streamCount.Skipped {
		if row.Column == "amount" {
			blanks = append(blanks, row)
		}
	}
	if !reflect.DeepEqual(blanks, wantSkipped) {
		t.Fatalf("skipped blank-amount rows = %+v, want %+v", blanks, wantSkipped)
	}

	// Under the default fail policy the partitioned backend reports the
	// original file and physical row, never a spill file position.
	failCfg := ledgerCfg
	failCfg.OnRowError = ""
	var buf bytes.Buffer
	w, err := NewResultWriter("ndjson", &buf)
	if err != nil {
		t.Fatal(err)
	}
	err = ReconcilePartitioned(context.Background(), "p", "ledger", "bank", ledgerPath, bankPath, failCfg, bankCfg, pair, w, 0, 4)
	var rowErr *parser.RowError
	if !errors.As(err, &rowErr) || rowErr.File != ledgerPath || rowErr.Row != 5 || rowErr.Column != "amount" {
		t.Fatalf("partitioned fail-mode error = %v (%+v), want ledger.csv row 5 column amount", err, rowErr)
	}

	// skip_blank_amount alone skips the blank amount on row 5 in both
	// backends, then fails on the bad date at row 7 of the original file.
	blankCfg := ledgerCfg
	blankCfg.OnRowError = ""
	blankCfg.SkipBlankAmount = true
	for _, partitioned := range []bool{false, true} {
		var out bytes.Buffer
		w, err := NewResultWriter("ndjson", &out)
		if err != nil {
			t.Fatal(err)
		}
		if partitioned {
			err = ReconcilePartitioned(context.Background(), "p", "ledger", "bank", ledgerPath, bankPath, blankCfg, bankCfg, pair, w, 0, 4)
		} else {
			idx := NewMemoryIndex()
			err = ReconcileStreaming(context.Background(), "p", "ledger", "bank", ledgerPath, bankPath, blankCfg, bankCfg, pair, idx, w, 0)
			_ = idx.Close()
		}
		var dateErr *parser.RowError
		if !errors.As(err, &dateErr) || dateErr.File != ledgerPath || dateErr.Row != 7 || dateErr.Column != "date" {
			t.Fatalf("partitioned=%v: err = %v, want the bad date at ledger.csv row 7", partitioned, err)
		}
	}
}
