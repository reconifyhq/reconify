package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadConfigFile(t *testing.T, yaml string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reconify.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func unknownKeyStrings(cfg *Config) []string {
	var got []string
	for _, key := range cfg.UnknownKeys {
		got = append(got, key.String())
	}
	return got
}

func TestLoadReportsUnknownKeys(t *testing.T) {
	cfg := loadConfigFile(t, `version: 1
x-parser: &csv {type: csv, date_col: Date, amout_col: Amount}
sources:
  bank:
    file_pattern: bank.csv
    parser:
      <<: *csv
      multiplier: 100
      filter:
        - {column: Kind, equal: PAYMENT}
      financials:
        fields: {fee: Fee, anything: Other}
        expectations:
          fee: {percentage: {of: gross, rat: 2}}
  books:
    file_pattern: books.csv
    parser: {type: csv, skip_blank_amounts: true, zzz: 1}
pairs:
  p: {left: bank, right: books, amount_tolerance_minors: 5, passes: [{type: reference_one_to_one, max_candidate: 3}]}
`)
	got := unknownKeyStrings(cfg)
	for _, want := range []string{
		`sources.bank.parser.amout_col: unknown key, ignored (did you mean "amount_col"?)`,
		`sources.bank.parser.filter[0].equal: unknown key, ignored (did you mean "equals"?)`,
		`sources.books.parser.skip_blank_amounts: unknown key, ignored (did you mean "skip_blank_amount"?)`,
		`sources.books.parser.zzz: unknown key, ignored`,
		`pairs.p.amount_tolerance_minors: unknown key, ignored (did you mean "amount_tolerance_minor"?)`,
	} {
		found := false
		for _, line := range got {
			found = found || line == want
		}
		if !found {
			t.Errorf("missing %q in\n%s", want, strings.Join(got, "\n"))
		}
	}
	for _, line := range got {
		// Names a user chooses are not keys Reconify has to know.
		if strings.HasPrefix(line, "x-parser") || strings.Contains(line, "fields.") {
			t.Errorf("reported a user-chosen name: %s", line)
		}
	}
	if line := cfg.UnknownKeys[0].Line; line == 0 {
		t.Errorf("first unknown key has no line: %+v", cfg.UnknownKeys[0])
	}
}

func TestLoadAcceptsEveryKnownKey(t *testing.T) {
	cfg := loadConfigFile(t, `version: 1
x-shared: {anything: goes}
sources:
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, multiplier: 100, currency: USD, on_extra_precision: fail}
pairs: {}
`)
	if cfg.UnknownKeys != nil {
		t.Fatalf("unknown keys = %v", unknownKeyStrings(cfg))
	}
	parser := cfg.Sources["bank"].Parser
	if parser.Currency != "USD" || parser.OnExtraPrecision != ExtraPrecisionFail {
		t.Fatalf("parser = %+v", parser)
	}
}

// TestRepositoryConfigsHaveNoUnknownKeys keeps the configs we ship, which
// users copy, free of keys that do nothing.
func TestRepositoryConfigsHaveNoUnknownKeys(t *testing.T) {
	checked := 0
	for _, dir := range []string{"../examples", "../evals"} {
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasPrefix(entry.Name(), "reconify") || filepath.Ext(path) != ".yaml" {
				return err
			}
			cfg, loadErr := Load(path)
			if loadErr != nil {
				return loadErr
			}
			checked++
			if got := unknownKeyStrings(cfg); got != nil {
				t.Errorf("%s: %v", path, got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no configs found")
	}
}

func TestValidateThreeWayCurrencyAndExtraPrecision(t *testing.T) {
	cfg := loadConfigFile(t, `version: 1
three_way:
  purchase_orders: {parser: {currency: USD, on_extra_precision: fail}}
  invoices: {parser: {currency: "$", on_extra_precision: reject}}
`)
	if len(cfg.UnknownKeys) != 0 {
		t.Fatalf("unknown keys: %v", cfg.UnknownKeys)
	}
	var got []string
	for _, e := range ValidationErrors(cfg.Validate()) {
		got = append(got, e.Path)
	}
	if want := []string{"three_way.invoices.parser.currency", "three_way.invoices.parser.on_extra_precision"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("errors at %v, want %v", got, want)
	}
}

func TestValidateCurrencyAndExtraPrecision(t *testing.T) {
	base := func(extra string) *Config {
		return loadConfigFile(t, `version: 1
sources:
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, multiplier: 100, `+extra+`}
pairs: {}
`)
	}
	paths := func(cfg *Config) []string {
		var got []string
		for _, e := range ValidationErrors(cfg.Validate()) {
			if strings.HasPrefix(e.Path, "sources.") {
				got = append(got, e.Path)
			}
		}
		return got
	}
	for extra, want := range map[string][]string{
		"currency: USD":              nil,
		"currency: XOF":              nil,
		"currency: usd":              {"sources.bank.parser.currency"},
		"currency: USDT":             {"sources.bank.parser.currency"},
		`currency: "$"`:              {"sources.bank.parser.currency"},
		"on_extra_precision: round":  nil,
		"on_extra_precision: fail":   nil,
		"on_extra_precision: reject": {"sources.bank.parser.on_extra_precision"},
	} {
		if got := paths(base(extra)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: errors at %v, want %v", extra, got, want)
		}
	}
}
