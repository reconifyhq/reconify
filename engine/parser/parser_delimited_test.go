//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// delimitedRows is one table rendered with each delimiter below. It holds
// cells containing every candidate delimiter, a line break, an empty field
// between two non-empty ones, and an amount with a decimal comma.
var delimitedRows = [][]string{
	{"Date", "Memo", "Libellé", "Montant", "Réf"},
	{"2024-01-15", "", "Loyer, mai; juin | juillet", "4 150,00", "R1"},
	{"2024-01-16", "note", "deux\nlignes", "-3,20", "R2"},
	{"2024-01-17", "", "plain", "12,00", "R3"},
}

func writeDelimited(t *testing.T, name string, delim rune, rows [][]string) string {
	t.Helper()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = delim
	if err := w.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseEachDelimiters parses the same table written with each supported
// delimiter, explicitly configured or implied by the extension, and expects
// the same transactions and raw cells.
func TestParseEachDelimiters(t *testing.T) {
	base := config.ParserCfg{
		DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Montant", Decimal: ",", Thousands: " ",
		Multiplier: 100, RefCol: "Réf", NameCol: "Libellé",
	}
	tests := []struct {
		name      string
		file      string
		delim     rune
		typ       string
		delimiter string
	}{
		{"comma csv", "bank.csv", ',', "", ""},
		{"comma csv explicit", "bank.csv", ',', "csv", ","},
		{"semicolon csv", "bank.csv", ';', "", ";"},
		{"semicolon auto txt", "bank.txt", ';', "auto", ""},
		{"tab tsv by extension", "bank.tsv", '\t', "", ""},
		{"tab tsv auto", "bank.tsv", '\t', "auto", ""},
		{"tab csv explicit", "bank.csv", '\t', "csv", "\t"},
		{"tab escape", "bank.dat", '\t', "csv", `\t`},
		{"pipe csv", "bank.csv", '|', "csv", "|"},
		{"pipe txt detected", "bank.txt", '|', "", ""},
	}
	var want []Transaction
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeDelimited(t, tt.file, tt.delim, delimitedRows)
			cfg := base
			cfg.Type, cfg.Delimiter = tt.typ, tt.delimiter
			got, err := Parse("bank", path, cfg)
			if err != nil {
				t.Fatal(err)
			}
			for i := range got {
				got[i].Location.File = ""
			}
			if len(got) != 3 || got[0].Amount != 415000 || got[1].Amount != -320 || got[0].Raw["Memo"] != "" || got[1].Raw["Memo"] != "note" {
				t.Fatalf("unexpected transactions: %+v", got)
			}
			if got[0].Name != "Loyer, mai; juin | juillet" || got[1].Name != "deux\nlignes" {
				t.Fatalf("quoted cells not preserved: %q, %q", got[0].Name, got[1].Name)
			}
			if want == nil {
				want = got
			} else if !reflect.DeepEqual(got, want) {
				t.Fatalf("transactions differ from the comma CSV:\n got  %+v\n want %+v", got, want)
			}

			headers, err := ReadInputHeaders(context.Background(), path, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(headers, delimitedRows[0]) {
				t.Fatalf("headers = %q, want %q", headers, delimitedRows[0])
			}
			var raw []map[string]string
			if _, _, err := RawRowsEach(context.Background(), path, cfg, 0, func(row map[string]string, _ int) error {
				raw = append(raw, row)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(raw) != 3 || raw[0]["Montant"] != "4 150,00" || raw[2]["Memo"] != "" || raw[2]["Libellé"] != "plain" {
				t.Fatalf("raw rows = %q", raw)
			}
		})
	}
}

// TestParseEachTabKeepsEmptyFields guards against encoding/csv's
// TrimLeadingSpace, which treats a tab as leading space and would shift the
// fields after an empty one.
func TestParseEachTabKeepsEmptyFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank.tsv")
	if err := os.WriteFile(path, []byte("Date\tMemo\tAmount\n2024-01-15\t\t12.50\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Parse("bank", path, config.ParserCfg{DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Amount", Multiplier: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Amount != 1250 || got[0].Raw["Memo"] != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestResolveParserTypeDelimitedExtensions(t *testing.T) {
	for _, path := range []string{"a.csv", "a.tsv", "a.TSV", "a.txt", "a.Txt"} {
		for _, typ := range []string{"", "auto"} {
			got, err := ResolveParserType(path, config.ParserCfg{Type: typ})
			if err != nil || got != "csv" {
				t.Fatalf("ResolveParserType(%q, type %q) = %q, %v; want csv", path, typ, got, err)
			}
		}
	}
	_, err := ResolveParserType("a.dat", config.ParserCfg{})
	if err == nil || !strings.Contains(err.Error(), ".tsv, .txt") {
		t.Fatalf("unknown extension error = %v, want it to list .tsv and .txt", err)
	}
}

// TestParseEachSemicolonWithoutDelimiterHints checks that a semicolon file
// read as comma CSV fails with a pointer to parser.delimiter: comma stays the
// .csv default, so existing sources are never re-detected.
func TestParseEachSemicolonWithoutDelimiterHints(t *testing.T) {
	path := writeDelimited(t, "bank.csv", ';', delimitedRows)
	cfg := config.ParserCfg{DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Montant", Decimal: ",", Multiplier: 100}
	_, err := Parse("bank", path, cfg)
	if err == nil || !strings.Contains(err.Error(), `set parser.delimiter to ";"`) {
		t.Fatalf("err = %v, want a parser.delimiter hint", err)
	}
}

func TestParseEachRejectsUnsupportedDelimiter(t *testing.T) {
	path := writeDelimited(t, "bank.csv", ',', delimitedRows)
	_, err := Parse("bank", path, config.ParserCfg{Delimiter: ":", DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Montant", Multiplier: 100})
	if err == nil || !strings.Contains(err.Error(), "parser.delimiter") {
		t.Fatalf("err = %v, want an unsupported delimiter error", err)
	}
	if _, err := OpenDelimited(context.Background(), "", path, ':'); err == nil {
		t.Fatal("OpenDelimited with ':': want an error")
	}
}

// TestOpenDelimitedGuardMatchesEncodingCSV runs the limit guard's RFC 4180
// edge cases with each delimiter: under limits that are exactly met, the
// guarded reader returns the same records as an unguarded one, and columns
// are counted by the configured delimiter only.
func TestOpenDelimitedGuardMatchesEncodingCSV(t *testing.T) {
	for _, delim := range []rune{',', ';', '\t', '|'} {
		t.Run(string(delim), func(t *testing.T) {
			d := string(delim)
			other := ";"
			if delim == ';' {
				other = ","
			}
			content := "id" + d + "note\r\n" +
				"1" + d + "\"a" + d + "b\"\r\n" +
				"\r\n" +
				"2" + d + "\"line1\nline2\"\n" +
				"3" + d + "\"say \"\"hi\"\"\"\n" +
				"4" + d + "x" + other + "y\n"
			path := writeLimitFile(t, "edge.txt", content)
			read := func(limits InputLimits) ([][]string, error) {
				in, err := OpenDelimited(WithLimits(context.Background(), limits), "", path, delim)
				if err != nil {
					return nil, err
				}
				defer func() { _ = in.Close() }()
				var records [][]string
				for {
					record, err := in.Read()
					if err == io.EOF {
						return records, nil
					}
					if err != nil {
						return records, err
					}
					records = append(records, record)
				}
			}
			want, err := read(InputLimits{})
			if err != nil {
				t.Fatal(err)
			}
			if len(want) != 5 || want[1][1] != "a"+d+"b" || want[2][1] != "line1\nline2" || want[4][1] != "x"+other+"y" {
				t.Fatalf("unexpected baseline records: %q", want)
			}
			tight := InputLimits{MaxRows: 4, MaxColumns: 2, MaxCellBytes: int64(len("line1\nline2")), MaxRowBytes: 64}
			got, err := read(tight)
			if err != nil {
				t.Fatalf("limits exactly met must not breach: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("guarded records differ:\n got %q\nwant %q", got, want)
			}
			wide := writeLimitFile(t, "wide.txt", "a"+d+"b"+d+"c\n1"+d+"2"+d+"3\n")
			in, err := OpenDelimited(WithLimits(context.Background(), InputLimits{MaxColumns: 2}), "", wide, delim)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = in.Close() }()
			_, err = in.Read()
			requireLimit(t, err, LimitMaxColumns, 2)
		})
	}
}
