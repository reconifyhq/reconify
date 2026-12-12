//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

func parseAll(t *testing.T, ctx context.Context, path string, cfg config.ParserCfg) []Transaction {
	t.Helper()
	var txns []Transaction
	if err := ParseEach(ctx, "src", path, cfg, func(tx Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return txns
}

// TestCSVLocationPointsAtPhysicalRow reads each reported location back from
// the file: the record must start on Line (or Row when Line is unset).
func TestCSVLocationPointsAtPhysicalRow(t *testing.T) {
	content := "date,amount,currency,ref_id,description\n" +
		"2024-01-01,10.00,USD,R1,\"spans\ntwo lines\"\n" +
		"2024-01-02,11.00,EUR,R2,excluded by filter\n" +
		"2024-01-03,12.00,USD,R3,plain\n" +
		"\n" +
		"2024-01-04,13.00,USD,R4,after a blank line\n"
	path := filepath.Join(t.TempDir(), "ledger.csv")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := baseParserCfg("csv")
	cfg.Filter = []config.RowFilterCfg{{Column: "currency", Equals: ptr("USD")}}

	txns := parseAll(t, context.Background(), path, cfg)
	want := map[string]Location{
		"R1": {File: path, Row: 2},
		"R3": {File: path, Row: 4, Line: 5},
		"R4": {File: path, Row: 5, Line: 7},
	}
	if len(txns) != len(want) {
		t.Fatalf("parsed %d rows, want %d", len(txns), len(want))
	}
	lines := strings.Split(content, "\n")
	for _, tx := range txns {
		if tx.Location != want[tx.Reference] {
			t.Errorf("%s location = %+v, want %+v", tx.Reference, tx.Location, want[tx.Reference])
		}
		line := tx.Location.Line
		if line == 0 {
			line = tx.Location.Row
		}
		if !strings.Contains(lines[line-1], ","+tx.Reference+",") {
			t.Errorf("%s: line %d is %q", tx.Reference, line, lines[line-1])
		}
		// The ID stays the data-row key it always was.
		if wantID := "src-" + strconv.Itoa(tx.Location.Row-1); tx.ID != wantID {
			t.Errorf("%s id = %q, want %q", tx.Reference, tx.ID, wantID)
		}
	}
}

func TestXLSXLocationReportsSheetAndRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.xlsx")
	writeWorkbook(t, path, "Ledger", [][]string{
		{"date", "amount", "currency", "ref_id", "description"},
		{"2024-01-01", "10.00", "USD", "R1", "first"},
		{"2024-01-02", "11.00", "EUR", "R2", "excluded by filter"},
		{"2024-01-03", "12.00", "USD", "R3", "third"},
	})
	cfg := baseParserCfg("xlsx")
	cfg.Sheet = "Ledger"
	cfg.Filter = []config.RowFilterCfg{{Column: "currency", Equals: ptr("USD")}}

	txns := parseAll(t, context.Background(), path, cfg)
	if len(txns) != 2 {
		t.Fatalf("parsed %d rows, want 2", len(txns))
	}
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for _, tx := range txns {
		if tx.Location.File != path || tx.Location.Sheet != "Ledger" || tx.Location.Line != 0 {
			t.Errorf("%s location = %+v", tx.Reference, tx.Location)
		}
		cell, err := f.GetCellValue(tx.Location.Sheet, "D"+strconv.Itoa(tx.Location.Row))
		if err != nil {
			t.Fatal(err)
		}
		if cell != tx.Reference {
			t.Errorf("%s: sheet %q row %d holds %q", tx.Reference, tx.Location.Sheet, tx.Location.Row, cell)
		}
	}
}

func TestJSONLocationIsObjectPosition(t *testing.T) {
	objects := []string{
		`{"date":"2024-01-01","amount":"10.00","currency":"USD","ref_id":"R1"}`,
		`{"date":"2024-01-02","amount":"11.00","currency":"EUR","ref_id":"R2"}`,
		`{"date":"2024-01-03","amount":"12.00","currency":"USD","ref_id":"R3"}`,
	}
	dir := t.TempDir()
	files := map[string]string{
		"json":   "[\n" + strings.Join(objects, ",\n") + "\n]\n",
		"ndjson": strings.Join(objects, "\n") + "\n",
	}
	for format, content := range files {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(dir, "ledger."+format)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := baseParserCfg("json") // NDJSON is read by the json parser
			cfg.Filter = []config.RowFilterCfg{{Column: "currency", Equals: ptr("USD")}}
			got := map[string]Location{}
			for _, tx := range parseAll(t, context.Background(), path, cfg) {
				got[tx.Reference] = tx.Location
			}
			want := map[string]Location{"R1": {File: path, Row: 1}, "R3": {File: path, Row: 3}}
			if len(got) != len(want) || got["R1"] != want["R1"] || got["R3"] != want["R3"] {
				t.Fatalf("locations = %+v, want %+v", got, want)
			}
		})
	}
}

func TestLocationNamesReportConfiguredFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.csv")
	if err := os.WriteFile(path, []byte("date,amount,currency,ref_id,description\n2024-01-01,10.00,USD,R1,x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := WithLocationNames(context.Background(), map[string]string{path: "data/ledger.csv"})
	txns := parseAll(t, ctx, path, baseParserCfg("csv"))
	if len(txns) != 1 || txns[0].Location != (Location{File: "data/ledger.csv", Row: 2}) {
		t.Fatalf("location = %+v", txns[0].Location)
	}
	if got := LocationFile(context.Background(), path); got != path {
		t.Fatalf("LocationFile without names = %q, want %q", got, path)
	}
}
