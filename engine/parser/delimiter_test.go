package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
)

func TestDetectDelimiterSample(t *testing.T) {
	tests := []struct {
		name   string
		sample string
		want   rune
	}{
		{"comma", "date,amount,ref\n2024-01-01,10.00,A\n2024-01-02,11.00,B\n", ','},
		{"semicolon with decimal commas", "Date;Libellé;Montant\n2024-01-01;Loyer;4 150,00\n2024-01-02;Café;3,20\n", ';'},
		{"tab", "Date\tDescription\tAmount\n2024-01-01\tRent, May\t-1200.00\n", '\t'},
		{"tab with empty fields", "Date\tMemo\tAmount\n2024-01-01\t\t-1200.00\n2024-01-02\t\t5.00\n", '\t'},
		{"pipe", "date|amount|ref\n2024-01-01|10.00|A\n", '|'},
		{"comma with quoted semicolons", "date,name,amount\n2024-01-01,\"a;b;c\",1\n2024-01-02,\"d;e;f\",2\n", ','},
		{"semicolon with quoted commas", "\"Date\";\"Name\";\"Amount\"\n\"2024-01-01\";\"Shop, Paris\";\"4 150,00\"\n", ';'},
		{"quoted delimiters in header", "\"date;x\",\"amount|y\"\n2024-01-01,1\n", ','},
		{"multi-line quoted field", "date;note;amount\n2024-01-01;\"line one\nline two, more\";1,00\n2024-01-02;plain;2,00\n", ';'},
		{"tie goes to comma", "a|b,c\n1|2,3\n", ','},
		{"more consistent fields wins", "a,b,c\td,e\n1,2,3\t4,5\n", ','},
		{"consistent beats inconsistent", "a,b;c;d\n1,2;3;4\n5;6;7;8\n", ';'},
		{"header only", "date;amount;ref\n", ';'},
		{"single column", "amount\n1\n2\n", ','},
		{"empty", "", ','},
		{"byte order mark", "\xef\xbb\xbfDate;Montant\n2024-01-01;1,00\n", ';'},
		{"crlf", "date;amount\r\n2024-01-01;1,00\r\n", ';'},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DetectDelimiterSample([]byte(tt.sample)); got != tt.want {
				t.Fatalf("DetectDelimiterSample() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDetectDelimiterReadsBoundedSample checks that a file larger than the
// sample is detected from its first lines, with the cut-off line dropped.
func TestDetectDelimiterReadsBoundedSample(t *testing.T) {
	var b strings.Builder
	b.WriteString("date;name;amount\n")
	for b.Len() < 3*delimiterSampleBytes {
		b.WriteString("2024-01-01;\"Shop, Paris\";4 150,00\n")
	}
	path := filepath.Join(t.TempDir(), "large.txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := DetectDelimiter(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != ';' {
		t.Fatalf("DetectDelimiter() = %q, want ';'", got)
	}
	if _, err := DetectDelimiter(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Fatal("DetectDelimiter on a missing file: want an error")
	}
}

func TestResolveDelimiter(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	semicolonCSV := write("bank.csv", "Date;Montant\n2024-01-01;1,00\n")
	semicolonTSV := write("bank.tsv", "Date;Montant\n2024-01-01;1,00\n")
	pipeTXT := write("bank.txt", "Date|Amount\n2024-01-01|1.00\n")
	tests := []struct {
		name string
		path string
		cfg  config.ParserCfg
		want rune
	}{
		{"csv defaults to comma without sniffing", semicolonCSV, config.ParserCfg{}, ','},
		{"tsv defaults to tab", semicolonTSV, config.ParserCfg{}, '\t'},
		{"txt is detected", pipeTXT, config.ParserCfg{}, '|'},
		{"explicit wins over csv", semicolonCSV, config.ParserCfg{Delimiter: ";"}, ';'},
		{"explicit wins over tsv", semicolonTSV, config.ParserCfg{Delimiter: ";"}, ';'},
		{"explicit wins over detection", pipeTXT, config.ParserCfg{Delimiter: ","}, ','},
		{"tab character", semicolonCSV, config.ParserCfg{Delimiter: "\t"}, '\t'},
		{"tab escape", semicolonCSV, config.ParserCfg{Delimiter: `\t`}, '\t'},
		{"uppercase extension", write("BANK.TSV", "a\tb\n"), config.ParserCfg{}, '\t'},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveDelimiter(tt.path, tt.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("ResolveDelimiter() = %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := ResolveDelimiter(semicolonCSV, config.ParserCfg{Delimiter: ":"}); err == nil {
		t.Fatal(`ResolveDelimiter with delimiter ":": want an error`)
	}
}

func TestSingleColumnHint(t *testing.T) {
	if hint := singleColumnHint([]string{"Date;Montant"}, ',', config.ParserCfg{}); !strings.Contains(hint, `set parser.delimiter to ";"`) {
		t.Fatalf("hint = %q, want a parser.delimiter suggestion", hint)
	}
	for name, tc := range map[string]struct {
		headers []string
		cfg     config.ParserCfg
	}{
		"several columns":    {[]string{"Date", "Montant"}, config.ParserCfg{}},
		"no candidate":       {[]string{"Amount"}, config.ParserCfg{}},
		"explicit delimiter": {[]string{"Date;Montant"}, config.ParserCfg{Delimiter: ","}},
	} {
		if hint := singleColumnHint(tc.headers, ',', tc.cfg); hint != "" {
			t.Fatalf("%s: hint = %q, want none", name, hint)
		}
	}
}
