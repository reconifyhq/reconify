package inference

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/reconifyhq/reconify/config"
)

// rewriteDelimited copies a comma CSV fixture into dir/name separated by
// delim. encoding/csv quotes only cells that need it, so "-1905,81" is
// written bare in a semicolon file, as French bank exports do.
func rewriteDelimited(t *testing.T, src, dir, name string, delim rune) string {
	t.Helper()
	data, err := os.ReadFile(src) // #nosec G304 -- test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = delim
	if err := w.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestInferDelimitedFiles infers configs for the French bank and ledger
// fixtures written with each delimiter. The proposal names the delimiter
// unless the extension already implies it, and its YAML loads back to a
// valid config with the same parser settings.
func TestInferDelimitedFiles(t *testing.T) {
	bank := filepath.Join("testdata", "small", "fr_bank_nov.csv")
	ledger := filepath.Join("testdata", "small", "fr_grand_livre_nov.csv")
	tests := []struct {
		name  string
		ext   string
		delim rune
		want  string // proposed parser.delimiter
	}{
		{"comma csv", ".csv", ',', ""},
		{"semicolon csv", ".csv", ';', ";"},
		{"semicolon txt", ".txt", ';', ";"},
		{"tab tsv", ".tsv", '\t', ""},
		{"comma tsv", ".tsv", ',', ","},
		{"pipe txt", ".txt", '|', "|"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			left := rewriteDelimited(t, bank, dir, "bank"+tt.ext, tt.delim)
			right := rewriteDelimited(t, ledger, dir, "ledger"+tt.ext, tt.delim)
			got, cfg, err := InferWithConfig(context.Background(), left, right)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "ready" {
				t.Fatalf("status = %q, reasons %v", got.Status, got.Reasons)
			}
			for _, name := range []string{"left", "right"} {
				p := cfg.Sources[name].Parser
				if p.Delimiter != tt.want {
					t.Fatalf("%s delimiter = %q, want %q", name, p.Delimiter, tt.want)
				}
				if p.Decimal != "," || p.AmountCol != "Montant" {
					t.Fatalf("%s amount = %q decimal %q, want Montant with a decimal comma", name, p.AmountCol, p.Decimal)
				}
			}
			if cfg.Sources["left"].Parser.RefCol != "Reference" || cfg.Sources["right"].Parser.RefCol != "Piece" {
				t.Fatalf("ref_col = %q / %q", cfg.Sources["left"].Parser.RefCol, cfg.Sources["right"].Parser.RefCol)
			}
			if tt.want == "" && strings.Contains(got.ProposedYAML, "delimiter") {
				t.Fatalf("proposal names a delimiter the extension implies:\n%s", got.ProposedYAML)
			}
			var loaded config.Config
			if err := yaml.Unmarshal([]byte(got.ProposedYAML), &loaded); err != nil {
				t.Fatalf("proposed YAML does not load: %v\n%s", err, got.ProposedYAML)
			}
			if errs := loaded.Validate(); len(errs) > 0 {
				t.Fatalf("proposed config is invalid: %v", errs)
			}
			if d := loaded.Sources["left"].Parser.Delimiter; d != tt.want {
				t.Fatalf("delimiter after a YAML round trip = %q, want %q", d, tt.want)
			}
			for _, source := range got.Sources {
				if source.Format != "csv" || source.Validation.SuccessfulRows != 15 || source.Validation.ParseErrorCount != 0 {
					t.Fatalf("%s = %+v", source.Name, source)
				}
			}
		})
	}
}
