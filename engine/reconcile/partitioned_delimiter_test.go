//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package reconcile

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/output"
	"github.com/reconifyhq/reconify/engine/parser"
)

// delimiterVariant is one rendering of the same ledger and bank statement.
type delimiterVariant struct {
	name string
	ext  string
	// delim separates the rendered fields; cfgDelimiter is what the source
	// config says (empty to rely on the extension or detection).
	delim        rune
	cfgDelimiter string
	// european renders amounts as "1 234,56" (decimal comma, space
	// thousands) instead of "1234.56".
	european bool
	// preamble is written above the header of both files (title lines);
	// headerRow is then the parser.header_row of both sources.
	preamble  string
	headerRow int
}

// writeDelimitedFixture renders a ledger and a bank statement whose cells
// exercise every way a staged row can be mangled: amounts with a decimal
// comma, names holding commas, semicolons, pipes, and line breaks, empty
// fields between non-empty ones (a tab reader that trims leading space
// collapses them), cells with leading spaces, blank lines, repeated
// references, and rows excluded by a filter.
func writeDelimitedFixture(t *testing.T, v delimiterVariant) (left, right string) {
	t.Helper()
	amount := func(minor int) string {
		if !v.european {
			return fmt.Sprintf("%d.%02d", minor/100, minor%100)
		}
		units := minor / 100
		whole := fmt.Sprintf("%d", units)
		if units >= 1000 {
			whole = fmt.Sprintf("%d %03d", units/1000, units%1000)
		}
		return fmt.Sprintf("%s,%02d", whole, minor%100)
	}
	render := func(rows [][]string, blankEvery int) string {
		var buf bytes.Buffer
		for i, row := range rows {
			var line bytes.Buffer
			w := csv.NewWriter(&line)
			w.Comma = v.delim
			if err := w.Write(row); err != nil {
				t.Fatal(err)
			}
			w.Flush()
			buf.Write(line.Bytes())
			if blankEvery > 0 && i > 0 && i%blankEvery == 0 {
				buf.WriteString("\n")
			}
		}
		return buf.String()
	}

	ledger := [][]string{{"date", "memo", "amount", "reference", "name", "account"}}
	bank := [][]string{{"date", "memo", "amount", "reference", "name"}}
	for i := 0; i < 60; i++ {
		ref := fmt.Sprintf("R%02d", i)
		if i%10 == 9 {
			ref = fmt.Sprintf("R%02d", i-1) // a duplicate reference
		}
		name := "plain"
		switch i % 4 {
		case 0:
			name = "Shop, Paris; north | east"
		case 1:
			name = "spans\ntwo lines"
		case 2:
			name = " padded"
		}
		memo := ""
		if i%3 == 0 {
			memo = "note"
		}
		account := "512000"
		if i%7 == 0 {
			account = "401000" // excluded by the filter
		}
		minor := 100_000 + i*12_345
		date := fmt.Sprintf("2024-01-%02d", i%28+1)
		ledger = append(ledger, []string{date, memo, amount(minor), ref, name, account})
		if i%4 != 3 {
			if i%6 == 0 {
				minor++ // an amount difference
			}
			bank = append(bank, []string{date, memo, amount(minor), ref, name})
		}
	}
	dir := t.TempDir()
	left, right = filepath.Join(dir, "ledger"+v.ext), filepath.Join(dir, "bank"+v.ext)
	if err := os.WriteFile(left, []byte(v.preamble+render(ledger, 5)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(right, []byte(v.preamble+render(bank, 0)), 0o600); err != nil {
		t.Fatal(err)
	}
	return left, right
}

func delimiterParserCfgs(v delimiterVariant) (left, right config.ParserCfg) {
	right = config.ParserCfg{
		Type: "auto", Delimiter: v.cfgDelimiter, DateCol: "date", DateLayout: "2006-01-02",
		AmountCol: "amount", Multiplier: 100, RefCol: "reference", NameCol: "name",
		HeaderRow: v.headerRow,
		// Streaming paths do not keep Raw on right-side rows; staged raw cells
		// are checked by TestPartitionStagingPreservesDelimitedCells.
		SkipRaw: true,
	}
	if v.european {
		right.Decimal, right.Thousands = ",", " "
	}
	left = right
	left.Filter = []config.RowFilterCfg{{Column: "account", Equals: ptrString("512000")}}
	return left, right
}

// TestPartitionedSpillDelimiterParity forces the partitioned backend, which
// stages rows to comma-separated spill files and parses them back, on sources
// separated by semicolons, tabs, and pipes. Every partitioned path must
// produce exactly the result of the in-memory path on the same source, and
// every rendering must reconcile to the same summary as the comma CSV.
//
// Staged files must never be read with the source delimiter: a source
// configured with delimiter ";" would otherwise be split on ";" in its comma
// spill files, which only the partitioned (large-file) path reads.
func TestPartitionedSpillDelimiterParity(t *testing.T) {
	variants := []delimiterVariant{
		{name: "comma_csv", ext: ".csv", delim: ','},
		{name: "semicolon_csv_explicit", ext: ".csv", delim: ';', cfgDelimiter: ";", european: true},
		{name: "tab_tsv_explicit", ext: ".tsv", delim: '\t', cfgDelimiter: "\t", european: true},
		{name: "tab_tsv_by_extension", ext: ".tsv", delim: '\t'},
		{name: "tab_txt_explicit", ext: ".txt", delim: '\t', cfgDelimiter: "\t"},
		{name: "pipe_txt_detected", ext: ".txt", delim: '|', european: true},
		// Title lines above the header, one with a stray quote that
		// encoding/csv would reject: staging must skip them as text and
		// restore physical rows, as the in-memory parser does.
		{name: "semicolon_title_block", ext: ".csv", delim: ';', cfgDelimiter: ";", european: true,
			preamble: "ACME SARL - Relevé de compte\nCompte;\"FR76 \"1234\n\n", headerRow: 4},
	}
	referencePair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d"}
	groupedPair := config.Pair{Left: "ledger", Right: "bank", DateWindow: "0d", Passes: []config.PassConfig{
		{Type: config.PassTypeReferenceOneToOne}, {Type: config.PassTypeOneToMany, GroupBy: "reference"},
	}}

	var commaSummary *Summary
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			leftPath, rightPath := writeDelimitedFixture(t, v)
			leftCfg, rightCfg := delimiterParserCfgs(v)
			// Name both files the same in every variant, so locations compare.
			ctx := parser.WithLocationNames(context.Background(), map[string]string{leftPath: "ledger", rightPath: "bank"})

			parse := func(source, path string, cfg config.ParserCfg) []Transaction {
				var txns []Transaction
				if err := parser.ParseEach(ctx, source, path, cfg, func(tx Transaction, _ int) error {
					txns = append(txns, tx)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return txns
			}
			left, right := parse("ledger", leftPath, leftCfg), parse("bank", rightPath, rightCfg)
			if len(left) != 51 || len(right) != 45 {
				t.Fatalf("parsed %d ledger and %d bank rows, want 51 and 45", len(left), len(right))
			}
			if want := max(v.headerRow, 1) + 1; right[0].Location.Row != want || right[0].ID != "bank-1" {
				t.Fatalf("first bank row = %s at row %d, want bank-1 at physical row %d", right[0].ID, right[0].Location.Row, want)
			}

			for _, pair := range []struct {
				name string
				pair config.Pair
			}{{"reference", referencePair}, {"grouped", groupedPair}} {
				batch, err := Reconcile("parity", "ledger", "bank", left, right, pair.pair)
				if err != nil {
					t.Fatal(err)
				}
				if pair.name == "reference" {
					summary := batch.Summary
					summary.Inputs = nil // names the variant's own files
					if commaSummary == nil {
						commaSummary = &summary
					} else if !reflect.DeepEqual(summary, *commaSummary) {
						t.Fatalf("summary differs from the comma CSV:\n got  %+v\n want %+v", summary, *commaSummary)
					}
				}
				want := marshalParityResult(t, batch)

				runs := map[string]func(w *output.JSONWriter) error{
					"partitioned": func(w *output.JSONWriter) error {
						return ReconcilePartitioned(ctx, "parity", "ledger", "bank", leftPath, rightPath, leftCfg, rightCfg, pair.pair, w, 0, 3)
					},
					"partitioned_parallel": func(w *output.JSONWriter) error {
						return ReconcilePartitionedWithOptions(ctx, "parity", "ledger", "bank", leftPath, rightPath, leftCfg, rightCfg, pair.pair, w, PartitionedOptions{
							Partitions: 4, Workers: 3, QueueCapacity: 1, SpillDir: t.TempDir(),
						})
					},
				}
				if pair.name == "reference" {
					runs["partitioned_multisource"] = func(w *output.JSONWriter) error {
						return ReconcilePartitionedMultiSource(ctx, "parity", "ledger", leftPath, leftCfg,
							[]PartitionedCounterpartInput{{SourceName: "bank", RightPath: rightPath, ParserCfg: rightCfg}}, pair.pair, w, 0, 3)
					}
					runs["streaming_memory"] = func(w *output.JSONWriter) error {
						idx := NewMemoryIndex()
						defer func() { _ = idx.Close() }()
						return ReconcileStreaming(ctx, "parity", "ledger", "bank", leftPath, rightPath, leftCfg, rightCfg, pair.pair, idx, w, 0)
					}
				}
				for name, run := range runs {
					got := runParityWriter(t, "ledger", "bank", run)
					if name == "partitioned_multisource" {
						// The multi-source writer adds a per-source breakdown;
						// everything else must match.
						assertSameOutcomes(t, pair.name+"/"+name, want, got)
						continue
					}
					assertJSONParity(t, pair.name+"/"+name, want, got)
				}
			}
		})
	}
}

// assertSameOutcomes compares two JSON results key by key, ignoring the
// per-counterpart breakdown only the multi-source writer emits.
func assertSameOutcomes(t *testing.T, path string, want, got []byte) {
	t.Helper()
	decode := func(data []byte) map[string]any {
		var value map[string]any
		if err := json.Unmarshal([]byte(canonicalParityJSON(t, data)), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	w, g := decode(want), decode(got)
	delete(g, "by_source")
	for key := range g {
		if _, ok := w[key]; !ok {
			t.Errorf("%s: extra key %q", path, key)
		}
	}
	for key, wv := range w {
		if !reflect.DeepEqual(wv, g[key]) {
			wj, _ := json.Marshal(wv)
			gj, _ := json.Marshal(g[key])
			t.Errorf("%s: %q differs\nwant: %s\ngot:  %s", path, key, wj, gj)
		}
	}
}

// TestPartitionStagingPreservesDelimitedCells stages semicolon- and
// tab-separated sources and parses the spill files back: each staged row must
// equal the source row it came from, raw cells included, and the spill files
// must be comma-separated whatever the source delimiter.
func TestPartitionStagingPreservesDelimitedCells(t *testing.T) {
	for _, v := range []delimiterVariant{
		{name: "semicolon", ext: ".csv", delim: ';', cfgDelimiter: ";", european: true},
		{name: "tab", ext: ".tsv", delim: '\t', cfgDelimiter: "\t", european: true},
		{name: "semicolon_title_block", ext: ".csv", delim: ';', cfgDelimiter: ";", european: true,
			preamble: "Relevé\n\"unbalanced\n\n", headerRow: 4},
	} {
		t.Run(v.name, func(t *testing.T) {
			path, _ := writeDelimitedFixture(t, v)
			cfg, _ := delimiterParserCfgs(v)
			cfg.SkipRaw = false

			want := map[string]Transaction{}
			if err := parser.ParseEach(context.Background(), "ledger", path, cfg, func(tx Transaction, _ int) error {
				want[tx.ID] = tx
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			parts, duplicateParts, err := partitionCSVWithDuplicateSpill(context.Background(), "ledger", path, cfg,
				"reference", "reference", filepath.Join(t.TempDir(), "stage"), 3, nil)
			if err != nil {
				t.Fatal(err)
			}
			quotedAmount := false
			for _, set := range []groupedPartitionFiles{parts, duplicateParts} {
				got := map[string]Transaction{}
				for i, dataPath := range set.data {
					data, err := os.ReadFile(dataPath) // #nosec G304 -- staging output under t.TempDir.
					if err != nil {
						t.Fatal(err)
					}
					if header, _, _ := bytes.Cut(data, []byte("\n")); string(header) != "date,memo,amount,reference,name,account" {
						t.Fatalf("spill header = %q, want the comma-separated source header", header)
					}
					quotedAmount = quotedAmount || bytes.Contains(data, []byte(`"1 740,70"`))
					rows, err := readPartitionRows(set.rows[i])
					if err != nil {
						t.Fatal(err)
					}
					n := 0
					if err := parser.ParseEach(context.Background(), "ledger", dataPath, spillParserCfg(cfg), func(tx Transaction, _ int) error {
						rows[n].restore(&tx, "ledger", path)
						n++
						got[tx.ID] = tx
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				if !reflect.DeepEqual(got, want) {
					for id, tx := range want {
						if !reflect.DeepEqual(got[id], tx) {
							t.Fatalf("staged %s = %+v\nsource row  %+v", id, got[id], tx)
						}
					}
					t.Fatalf("staged %d rows, want %d", len(got), len(want))
				}
			}
			if !quotedAmount {
				t.Fatal(`no spill file holds the quoted amount "1 740,70"`)
			}
		})
	}
}
