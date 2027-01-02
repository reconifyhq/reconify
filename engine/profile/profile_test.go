package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeWorkbook(t *testing.T, path string, rows [][]string) {
	t.Helper()
	f := excelize.NewFile()
	defer func() {
		_ = f.Close()
	}()
	for rowIdx, row := range rows {
		for colIdx, val := range row {
			cell, err := excelize.CoordinatesToCellName(colIdx+1, rowIdx+1)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.SetCellValue("Sheet1", cell, val); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
}

func columnByName(t *testing.T, p schemas.Profile, name string) schemas.ColumnProfile {
	t.Helper()
	for _, c := range p.Columns {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("column %q not found in profile columns %v", name, p.Columns)
	return schemas.ColumnProfile{}
}

func TestInspectFormats(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name       string
		file       string
		wantFormat string
	}{
		{
			name:       "csv",
			file:       writeFile(t, dir, "f.csv", "date,amount,ref\n2024-01-01,100.00,A1\n2024-01-02,200.00,A2\n"),
			wantFormat: "csv",
		},
		{
			name:       "json_array",
			file:       writeFile(t, dir, "f.json", `[{"date":"2024-01-01","amount":"100.00","ref":"A1"},{"date":"2024-01-02","amount":"200.00","ref":"A2"}]`),
			wantFormat: "json",
		},
		{
			name:       "ndjson",
			file:       writeFile(t, dir, "f.ndjson", "{\"date\":\"2024-01-01\",\"amount\":\"100.00\",\"ref\":\"A1\"}\n{\"date\":\"2024-01-02\",\"amount\":\"200.00\",\"ref\":\"A2\"}\n"),
			wantFormat: "json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Inspect(context.Background(), tt.file, config.ParserCfg{}, Options{SampleValues: DefaultSampleValues})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if p.Format != tt.wantFormat {
				t.Fatalf("format = %q, want %q", p.Format, tt.wantFormat)
			}
			if p.Schema != schemas.ProfileSchemaV1 {
				t.Fatalf("schema = %q, want %q", p.Schema, schemas.ProfileSchemaV1)
			}
			if len(p.Columns) != 3 {
				t.Fatalf("columns = %d, want 3", len(p.Columns))
			}
			date := columnByName(t, p, "date")
			if date.InferredType != typeDate {
				t.Fatalf("date inferred_type = %q, want %q", date.InferredType, typeDate)
			}
			if date.DateLayout != "2006-01-02" {
				t.Fatalf("date_layout = %q, want 2006-01-02", date.DateLayout)
			}
			amount := columnByName(t, p, "amount")
			if amount.InferredType != typeAmount {
				t.Fatalf("amount inferred_type = %q, want %q", amount.InferredType, typeAmount)
			}
		})
	}
}

func TestInspectXLSXAndXLSM(t *testing.T) {
	dir := t.TempDir()
	rows := [][]string{
		{"date", "amount", "ref"},
		{"2024-01-01", "100.00", "A1"},
		{"2024-01-02", "200.00", "A2"},
	}

	for _, ext := range []string{".xlsx", ".xlsm"} {
		t.Run(ext, func(t *testing.T) {
			path := filepath.Join(dir, "f"+ext)
			writeWorkbook(t, path, rows)
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{SampleValues: 3})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if p.Format != "xlsx" {
				t.Fatalf("format = %q, want xlsx", p.Format)
			}
			if len(p.Columns) != 3 {
				t.Fatalf("columns = %d, want 3", len(p.Columns))
			}
		})
	}
}

func TestInspectEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "empty.csv", "")
	if _, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{}); err == nil {
		t.Fatal("expected error for empty file, got nil")
	}
}

func TestInspectMalformedFile(t *testing.T) {
	dir := t.TempDir()

	t.Run("bad_json", func(t *testing.T) {
		path := writeFile(t, dir, "bad.json", `{"date": "2024-01-01",`)
		if _, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{}); err == nil {
			t.Fatal("expected error for malformed JSON, got nil")
		}
	})

	t.Run("ragged_csv", func(t *testing.T) {
		path := writeFile(t, dir, "ragged.csv", "a,b\n1,2,3\n")
		if _, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{}); err == nil {
			t.Fatal("expected error for ragged CSV row, got nil")
		}
	})
}

func TestInspectAmbiguousColumn(t *testing.T) {
	dir := t.TempDir()
	// Pure digit strings parse equally well as "integer" and "amount".
	path := writeFile(t, dir, "f.csv", "id\n100\n200\n300\n")
	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	id := columnByName(t, p, "id")
	if !id.Ambiguous {
		t.Fatalf("expected id column to be flagged ambiguous, candidates=%v", id.Candidates)
	}
}

func TestInspectAmountFormats(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name    string
		content string
	}{
		{"comma_decimal", "amount\n\"1.234,56\"\n\"2.345,67\"\n\"3.456,78\"\n"},
		{"parens_negative", "amount\n(100.00)\n200.00\n300.00\n"},
		{"currency_symbol", "amount\n$100.00\n$200.00\n$300.00\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, dir, tt.name+".csv", tt.content)
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			amount := columnByName(t, p, "amount")
			if amount.InferredType != typeAmount {
				t.Fatalf("inferred_type = %q, want amount (candidates=%v)", amount.InferredType, amount.Candidates)
			}
			if amount.AmountFormat == nil {
				t.Fatal("expected amount_format to be set")
			}
		})
	}
}

func TestInspectBoundedAndFullScan(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	sb.WriteString("id,date,amount\n")
	const total = 1500
	for i := 0; i < total; i++ {
		fmt.Fprintf(&sb, "%d,2024-01-%02d,%d.00\n", i, (i%28)+1, i)
	}
	path := writeFile(t, dir, "big.csv", sb.String())

	bounded, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatalf("Inspect (bounded): %v", err)
	}
	if bounded.Scan.Full {
		t.Fatal("expected Scan.Full = false")
	}
	if bounded.Scan.RowsScanned != DefaultScanLimit {
		t.Fatalf("rows_scanned = %d, want %d", bounded.Scan.RowsScanned, DefaultScanLimit)
	}
	if !bounded.Scan.Truncated {
		t.Fatal("expected truncated = true for a file larger than the scan limit")
	}

	full, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{Full: true})
	if err != nil {
		t.Fatalf("Inspect (full): %v", err)
	}
	if !full.Scan.Full {
		t.Fatal("expected Scan.Full = true")
	}
	if full.Scan.RowsScanned != total {
		t.Fatalf("rows_scanned = %d, want %d", full.Scan.RowsScanned, total)
	}
	if full.Scan.Truncated {
		t.Fatal("expected truncated = false for a full scan")
	}

	// The incremental-counter refactor (finding 3) must not change
	// classification output: uniform data yields the same match ratios
	// whether 1,000 or 1,500 rows are scanned.
	for _, name := range []string{"id", "date", "amount"} {
		b := columnByName(t, bounded, name)
		f := columnByName(t, full, name)
		if b.InferredType != f.InferredType {
			t.Fatalf("column %q: bounded inferred_type = %q, full = %q", name, b.InferredType, f.InferredType)
		}
		if b.Ambiguous != f.Ambiguous {
			t.Fatalf("column %q: bounded ambiguous = %v, full = %v", name, b.Ambiguous, f.Ambiguous)
		}
		if b.DateLayout != f.DateLayout {
			t.Fatalf("column %q: bounded date_layout = %q, full = %q", name, b.DateLayout, f.DateLayout)
		}
		if len(b.Candidates) != len(f.Candidates) {
			t.Fatalf("column %q: bounded candidates = %v, full = %v", name, b.Candidates, f.Candidates)
		}
		for i := range b.Candidates {
			if b.Candidates[i] != f.Candidates[i] {
				t.Fatalf("column %q: bounded candidates[%d] = %v, full = %v", name, i, b.Candidates[i], f.Candidates[i])
			}
		}
	}
}

func TestInspectSampleValuesDisabled(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "f.csv", "ref\nA1\nA2\nA3\n")

	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{SampleValues: 0})
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	ref := columnByName(t, p, "ref")
	if len(ref.SampleValues) != 0 {
		t.Fatalf("expected no sample values when SampleValues=0, got %v", ref.SampleValues)
	}
}

func TestInspectSampleValuesDistinct(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "f.csv", "ref\nA1\nA1\nA2\nA1\nA3\nA4\n")

	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{SampleValues: 3})
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	ref := columnByName(t, p, "ref")
	if len(ref.SampleValues) != 3 {
		t.Fatalf("sample_values = %v, want 3 distinct entries", ref.SampleValues)
	}
	want := []string{"A1", "A2", "A3"}
	for i, v := range want {
		if ref.SampleValues[i] != v {
			t.Fatalf("sample_values[%d] = %q, want %q", i, ref.SampleValues[i], v)
		}
	}
}

func TestInspectJSONColumnOrderIsDeterministic(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "f.ndjson", `{"date":"1","amount":"2","ref":"3","memo":"4","cur":"5","fee":"6"}`+"\n")

	want := []string{"amount", "cur", "date", "fee", "memo", "ref"}
	for run := 0; run < 20; run++ {
		p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if len(p.Columns) != len(want) {
			t.Fatalf("columns = %d, want %d", len(p.Columns), len(want))
		}
		for i, col := range p.Columns {
			if col.Name != want[i] {
				t.Fatalf("run %d: columns[%d] = %q, want %q (order not deterministic)", run, i, col.Name, want[i])
			}
		}
	}
}

func TestInspectDecimalCommaWithoutThousands(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name, content, decimal, thousands string
	}{
		{"french_plain", "amount\n\"1234,56\"\n\"12,50\"\n\"0,99\"\n", ",", "."},
		{"french_grouped", "amount\n\"1.234,56\"\n\"12,50\"\n", ",", "."},
		{"us_grouped", "amount\n\"1,234.56\"\n12.50\n", ".", ","},
		{"us_plain", "amount\n1234.56\n12.50\n", ".", ","},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, dir, tt.name+".csv", tt.content)
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			format := columnByName(t, p, "amount").AmountFormat
			if format == nil || format.Decimal != tt.decimal || format.Thousands != tt.thousands {
				t.Fatalf("amount_format = %+v, want decimal %q thousands %q", format, tt.decimal, tt.thousands)
			}
		})
	}
}

func TestInspectValueCountsForCategoricalColumns(t *testing.T) {
	var b strings.Builder
	b.WriteString("date,account,ref,journal\n")
	for i := 0; i < 120; i++ {
		account := []string{"512000", "411000", "401000", "512000"}[i%4]
		fmt.Fprintf(&b, "2024-01-%02d, %s ,REF-%03d,BQ\n", i%28+1, account, i)
	}
	path := writeFile(t, t.TempDir(), "ledger.csv", b.String())
	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	account := columnByName(t, p, "account")
	if account.DistinctCount != 3 || len(account.ValueCounts) != 3 ||
		account.ValueCounts[0] != (schemas.ValueCount{Value: "512000", Count: 60}) ||
		account.ValueCounts[1] != (schemas.ValueCount{Value: "401000", Count: 30}) {
		t.Fatalf("account value counts = %d %+v (want trimmed, most frequent first, ties by value)", account.DistinctCount, account.ValueCounts)
	}
	for _, name := range []string{"date", "ref"} {
		if col := columnByName(t, p, name); col.ValueCounts != nil {
			t.Fatalf("%s should not report value counts: %+v", name, col.ValueCounts)
		}
	}
	if journal := columnByName(t, p, "journal"); journal.DistinctCount != 1 {
		t.Fatalf("journal distinct = %d", journal.DistinctCount)
	}
}

func TestInspectValueCountsStopAtTrackingLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("code\n")
	for i := 0; i < maxTrackedDistinct+1; i++ {
		fmt.Fprintf(&b, "C%d\nC%d\nC%d\nC%d\nC%d\n", i, i, i, i, i)
	}
	path := writeFile(t, t.TempDir(), "codes.csv", b.String())
	p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if col := columnByName(t, p, "code"); col.DistinctCount != 0 || col.ValueCounts != nil {
		t.Fatalf("high-cardinality column reported %d distinct", col.DistinctCount)
	}
}

// TestInspectDetectsDelimiter profiles the same bank export written with
// each delimiter. The profile reports a non-comma delimiter, and the columns
// and amount format are those of the comma file.
func TestInspectDetectsDelimiter(t *testing.T) {
	rows := []string{
		"Date{d}Libellé{d}Montant{d}Référence",
		"03/11/2024{d}VIR SEPA LOYER{d}-1 905,81{d}VIR24110001",
		"05/11/2024{d}CB CARREFOUR{d}-34,73{d}VIR24110002",
		"17/11/2024{d}PRLV URSSAF{d}4 150,00{d}VIR24110003",
	}
	render := func(delim string) string {
		return strings.ReplaceAll(strings.Join(rows, "\n")+"\n", "{d}", delim)
	}
	tests := []struct {
		name, file, delim string
		cfg               config.ParserCfg
		want              string
	}{
		{name: "semicolon csv", file: "bank.csv", delim: ";", want: ";"},
		{name: "tab tsv", file: "bank.tsv", delim: "\t", want: "\t"},
		{name: "tab txt", file: "bank.txt", delim: "\t", want: "\t"},
		{name: "pipe csv", file: "bank.csv", delim: "|", want: "|"},
		{name: "explicit semicolon", file: "bank.tsv", delim: ";", cfg: config.ParserCfg{Delimiter: ";"}, want: ";"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), tt.file, render(tt.delim))
			p, err := Inspect(context.Background(), path, tt.cfg, Options{SampleValues: 1})
			if err != nil {
				t.Fatal(err)
			}
			if p.Format != "csv" || p.Delimiter != tt.want {
				t.Fatalf("format %q delimiter %q, want csv and %q", p.Format, p.Delimiter, tt.want)
			}
			if len(p.Columns) != 4 || p.Columns[0].Name != "Date" || p.Columns[3].Name != "Référence" {
				t.Fatalf("columns = %+v", p.Columns)
			}
			amount := columnByName(t, p, "Montant")
			if amount.InferredType != "amount" || amount.AmountFormat == nil || amount.AmountFormat.Decimal != "," {
				t.Fatalf("Montant = %+v (format %+v), want an amount with a decimal comma", amount, amount.AmountFormat)
			}
			if date := columnByName(t, p, "Date"); date.DateLayout != "02/01/2006" {
				t.Fatalf("Date layout = %q", date.DateLayout)
			}
		})
	}
}

func TestInspectCurrencyAmounts(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name, content      string
		decimal, thousands string
		currency, symbol   string
		mixed              bool
	}{
		{"dollar_grouped", "amount\n\"$1,234.56\"\n-$45.00\n$10.00\n", ".", ",", "$", "$", false},
		{"euro_suffix_space_thousands", "amount\n\"1 234,56 €\"\n\"-45,00 €\"\n\"12,00 €\"\n", ",", " ", "EUR", "€", false},
		{"iso_prefix", "amount\n\"EUR 1 234,56\"\n\"EUR 12,00\"\n\"EUR -45,00\"\n", ",", " ", "EUR", "EUR", false},
		{"iso_suffix", "amount\n\"1,234.56 GBP\"\n\"12.00 GBP\"\n", ".", ",", "GBP", "GBP", false},
		{"naira", "amount\n₦1500.00\n₦20.50\n", ".", ",", "NGN", "₦", false},
		{"yen_unmapped", "amount\n¥1500\n¥20\n", ".", ",", "¥", "¥", false},
		{"trailing_minus", "amount\n45.00-\n12.00\n3.50\n", ".", ",", "", "", false},
		{"partial_symbol", "amount\n$10.00\n20.00\n30.00\n", ".", ",", "", "$", false},
		{"mixed", "amount\n$10.00\n€20.00\n$30.00\n", ".", ",", "", "$", true},
		{"symbol_and_code_agree", "amount\n€10.00\nEUR 20.00\n", ".", ",", "EUR", "€", false},
		{"shared_symbol_and_code", "amount\n$10.00\nUSD 20.00\n", ".", ",", "", "$", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, dir, tt.name+".csv", tt.content)
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			amount := columnByName(t, p, "amount")
			if amount.InferredType != typeAmount {
				t.Fatalf("inferred_type = %q, want amount (candidates=%v)", amount.InferredType, amount.Candidates)
			}
			format := amount.AmountFormat
			if format == nil {
				t.Fatal("expected amount_format")
			}
			if format.Decimal != tt.decimal || format.Thousands != tt.thousands {
				t.Errorf("separators = %q/%q, want %q/%q", format.Decimal, format.Thousands, tt.decimal, tt.thousands)
			}
			if format.Currency != tt.currency || format.CurrencySymbol != tt.symbol || format.MixedCurrency != tt.mixed {
				t.Errorf("currency = %q symbol = %q mixed = %v, want %q %q %v",
					format.Currency, format.CurrencySymbol, format.MixedCurrency, tt.currency, tt.symbol, tt.mixed)
			}
		})
	}
}

// TestInspectCommaProfileUnchanged checks that a comma CSV profile carries no
// delimiter key, so existing profiles are byte-identical, and that an
// explicit delimiter overrides detection.
func TestInspectCommaProfileUnchanged(t *testing.T) {
	dir := t.TempDir()
	comma := writeFile(t, dir, "bank.csv", "date,amount\n2024-01-01,1.00\n")
	p, err := Inspect(context.Background(), comma, config.ParserCfg{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Delimiter != "" || strings.Contains(string(data), "delimiter") {
		t.Fatalf("comma profile names a delimiter: %s", data)
	}
	semicolon := writeFile(t, dir, "fr.csv", "date;amount\n2024-01-01;100\n")
	p, err = Inspect(context.Background(), semicolon, config.ParserCfg{Delimiter: ","}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Delimiter != "" || len(p.Columns) != 1 {
		t.Fatalf("explicit comma: delimiter %q, %d columns; want comma and one column", p.Delimiter, len(p.Columns))
	}
}

func TestInspectTiedDateLayoutsAreAmbiguous(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name           string
		content        string
		wantLayout     string
		wantCandidates []string
	}{
		{
			// Every day is 12 or less: day first and month first read every value.
			name:           "day_first_all_days_at_most_12",
			content:        "Date\n01/12/2026\n02/12/2026\n11/12/2026\n",
			wantLayout:     "01/02/2006",
			wantCandidates: []string{"01/02/2006", "02/01/2006"},
		},
		{
			// 13/12/2026 parses day first only, which settles the column.
			name:       "one_day_above_12",
			content:    "Date\n01/12/2026\n02/12/2026\n13/12/2026\n",
			wantLayout: "02/01/2006",
		},
		{
			name:       "month_first_with_day_above_12",
			content:    "Date\n12/01/2026\n12/02/2026\n12/13/2026\n",
			wantLayout: "01/02/2006",
		},
		{
			name:       "iso",
			content:    "Date\n2026-12-01\n2026-12-02\n2026-12-11\n",
			wantLayout: "2006-01-02",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, dir, tt.name+".csv", tt.content)
			p, err := Inspect(context.Background(), path, config.ParserCfg{}, Options{})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			col := columnByName(t, p, "Date")
			if col.InferredType != "date" || col.DateLayout != tt.wantLayout {
				t.Fatalf("type=%q layout=%q, want date %q", col.InferredType, col.DateLayout, tt.wantLayout)
			}
			var got []string
			for _, candidate := range col.DateLayoutCandidates {
				if candidate.Confidence != 1 {
					t.Fatalf("candidate %+v: want confidence 1", candidate)
				}
				got = append(got, candidate.Layout)
			}
			if strings.Join(got, ",") != strings.Join(tt.wantCandidates, ",") {
				t.Fatalf("date_layout_candidates = %v, want %v", got, tt.wantCandidates)
			}
			if col.Ambiguous != (len(tt.wantCandidates) > 1) {
				t.Fatalf("ambiguous = %v with candidates %v", col.Ambiguous, got)
			}
		})
	}
}
