package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

const duplicatesFixtureDir = "../../engine/duplicates/testdata"

const duplicatesConfig = `version: 1
sources:
  payments:
    file_pattern: "payments.csv"
    parser:
      type: csv
      date_col: date
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 100
      ref_col: reference
      name_col: payee
  refonly:
    file_pattern: "payments.csv"
    parser:
      type: csv
      date_col: date
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 100
      ref_col: reference
`

// duplicatesWorkspace writes the config and returns its path.
func duplicatesWorkspace(t *testing.T, config string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reconify.yaml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runDuplicates executes the command and returns the report file contents,
// stderr, and the error.
func runDuplicatesCmd(t *testing.T, args ...string) ([]byte, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	var stderr bytes.Buffer
	root := newRootCmd("test", "test")
	root.SetOut(&stderr)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"duplicates", "--out", out}, args...))
	err := root.Execute()
	data, _ := os.ReadFile(out) // #nosec G304 -- test temp path.
	return data, stderr.String(), err
}

func decodeDuplicates(t *testing.T, data []byte) schemas.Duplicates {
	t.Helper()
	var report schemas.Duplicates
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, data)
	}
	return report
}

func TestDuplicatesWithConfigSource(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "different_references.csv")
	data, stderr, err := runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file)
	if err != nil {
		t.Fatalf("duplicates: %v\n%s", err, stderr)
	}
	report := decodeDuplicates(t, data)
	if report.Schema != schemas.DuplicatesSchemaV1 || report.Source != "payments" || report.File != file {
		t.Fatalf("report header = %+v", report)
	}
	if report.Rules.Exact == nil || report.Rules.Fuzzy == nil || report.Rules.Fuzzy.DateWindowDays != 3 || report.Rules.Fuzzy.NameThreshold != 0.6 {
		t.Fatalf("rules = %+v", report.Rules)
	}
	if len(report.Groups) != 2 || report.Groups[0].Rule != schemas.DuplicateRuleFuzzy || report.Groups[0].Transactions[0].Location.File != file {
		t.Fatalf("groups = %+v", report.Groups)
	}
	if !strings.Contains(stderr, "2 duplicate groups") {
		t.Fatalf("status line missing from stderr: %q", stderr)
	}
}

func TestDuplicatesFlagsChangeTheRules(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "different_references.csv")

	data, _, err := runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--amount-tolerance-minor", "5")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(decodeDuplicates(t, data).Groups); got != 3 {
		t.Fatalf("groups with tolerance = %d, want 3", got)
	}

	data, _, err = runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--rule", "exact")
	if err != nil {
		t.Fatal(err)
	}
	if report := decodeDuplicates(t, data); report.Rules.Fuzzy != nil || len(report.Groups) != 0 {
		t.Fatalf("exact-only report = %+v", report)
	}

	data, _, err = runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--rule", "fuzzy", "--date-window", "1d")
	if err != nil {
		t.Fatal(err)
	}
	if report := decodeDuplicates(t, data); report.Rules.Exact != nil || len(report.Groups) != 0 {
		t.Fatalf("window 1d report = %+v", report)
	}
}

func TestDuplicatesKeyAndNameColumnOverrides(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "exact.csv")
	data, _, err := runDuplicatesCmd(t, "--config", cfg, "--source", "refonly", "--name-col", "payee", "--key", "payee", file, "--rule", "exact")
	if err != nil {
		t.Fatal(err)
	}
	report := decodeDuplicates(t, data)
	if report.Rules.Exact.Column != "payee" || report.Source != "refonly" {
		t.Fatalf("rules = %+v source = %q", report.Rules, report.Source)
	}
}

func TestDuplicatesOutputFormats(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "exact.csv")

	data, _, err := runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1+5 || strings.Join(records[0], ",") != strings.Join(duplicatesCSVHeader, ",") {
		t.Fatalf("csv records = %v", records)
	}
	if records[1][1] != "exact_key" || records[1][3] != "INV-1001" || records[1][12] != file || records[1][14] != "2" {
		t.Fatalf("first csv row = %v", records[1])
	}

	data, _, err = runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--format", "table")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "GROUP") {
		t.Fatalf("table = %q", data)
	}
}

func TestDuplicatesFailIfDuplicatesExitsFour(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "exact.csv")

	data, _, err := runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file)
	if err != nil || len(decodeDuplicates(t, data).Groups) == 0 {
		t.Fatalf("found duplicates must not fail by default: %v", err)
	}

	data, _, err = runDuplicatesCmd(t, "--config", cfg, "--source", "payments", file, "--fail-if-duplicates")
	var cliErr *Error
	if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeExceptions || cliErr.Diagnostic.Code != diagnosticCodeDuplicatesFound {
		t.Fatalf("error = %v, want exit 4 DUPLICATES_FOUND", err)
	}
	if len(decodeDuplicates(t, data).Groups) == 0 {
		t.Fatal("the report must still be written when --fail-if-duplicates fires")
	}

	clean := filepath.Join(duplicatesFixtureDir, "near_misses.csv")
	if _, _, err = runDuplicatesCmd(t, "--config", cfg, "--source", "payments", clean, "--fail-if-duplicates"); err != nil {
		t.Fatalf("no duplicates must exit 0: %v", err)
	}
}

func TestDuplicatesUsageAndConfigErrors(t *testing.T) {
	cfg := duplicatesWorkspace(t, duplicatesConfig)
	file := filepath.Join(duplicatesFixtureDir, "exact.csv")
	for name, args := range map[string][]string{
		"no file":                 {"--config", cfg},
		"missing file":            {"--config", cfg, "--source", "payments", "nope.csv"},
		"several sources":         {"--config", cfg, file},
		"unknown source":          {"--config", cfg, "--source", "nope", file},
		"unknown rule":            {"--config", cfg, "--source", "payments", "--rule", "maybe", file},
		"unknown format":          {"--config", cfg, "--source", "payments", "--format", "xml", file},
		"bad window":              {"--config", cfg, "--source", "payments", "--date-window", "soon", file},
		"threshold out of range":  {"--config", cfg, "--source", "payments", "--name-threshold", "2", file},
		"fuzzy flag without name": {"--config", cfg, "--source", "refonly", "--date-window", "2d", file},
		"fuzzy rule without name": {"--config", cfg, "--source", "refonly", "--rule", "fuzzy", file},
		"auto with source":        {"--auto", "--source", "payments", file},
		"missing config":          {"--config", filepath.Join(t.TempDir(), "none.yaml"), "--source", "payments", file},
	} {
		_, _, err := runDuplicatesCmd(t, args...)
		var cliErr *Error
		if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeConfig {
			t.Errorf("%s: error = %v, want exit %d", name, err, ErrCodeConfig)
		}
	}
}

// duplicatesAutoFile writes a 120-row payments file with planted duplicates.
func duplicatesAutoFile(t *testing.T, header string) string {
	t.Helper()
	payees := []string{"Acme Supplies Ltd", "Blue Bottle Coffee", "Northwind Traders", "Globex Corporation", "Initech Software"}
	var data strings.Builder
	data.WriteString(header + "\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&data, "2024-01-%02d,-%d.00,INV-%03d,%s\n", i%28+1, 100+i, i, payees[i%5])
	}
	// Same payee and amount as row 2, two days later, under a new reference.
	data.WriteString("2024-01-03,-100.00,INV-900,Acme Supplies Ltd\n")
	path := filepath.Join(t.TempDir(), "payments.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDuplicatesAuto(t *testing.T) {
	file := duplicatesAutoFile(t, "date,amount,reference,payee")
	data, stderr, err := runDuplicatesCmd(t, "--auto", file)
	if err != nil {
		t.Fatalf("duplicates --auto: %v\n%s", err, stderr)
	}
	report := decodeDuplicates(t, data)
	if report.Source != "input" || report.Rules.Exact == nil || report.Rules.Fuzzy == nil || report.Rules.Fuzzy.NameColumn != "payee" {
		t.Fatalf("rules = %+v source = %q", report.Rules, report.Source)
	}
	if len(report.Groups) != 1 || report.Groups[0].Rule != schemas.DuplicateRuleFuzzy || report.Groups[0].Transactions[0].Location.Row != 2 {
		t.Fatalf("groups = %+v", report.Groups)
	}
	if !strings.Contains(stderr, `counterparty="payee"`) {
		t.Fatalf("inferred columns not reported on stderr: %q", stderr)
	}

	// Without a confident counterparty only the exact rule runs, and fuzzy
	// flags are rejected instead of being ignored.
	file = duplicatesAutoFile(t, "date,amount,reference,col_x")
	data, _, err = runDuplicatesCmd(t, "--auto", file)
	if err != nil {
		t.Fatal(err)
	}
	if report = decodeDuplicates(t, data); report.Rules.Fuzzy != nil || report.Rules.Exact == nil {
		t.Fatalf("rules = %+v", report.Rules)
	}
	if _, _, err = runDuplicatesCmd(t, "--auto", "--date-window", "2d", file); err == nil {
		t.Fatal("a fuzzy flag without a fuzzy rule must be rejected")
	}
}

func TestDuplicatesAutoNeedsConfidentDateAndAmount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "odd.csv")
	if err := os.WriteFile(path, []byte("when,sum\nx,y\nz,w\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := runDuplicatesCmd(t, "--auto", path)
	var cliErr *Error
	if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeConfig || cliErr.Diagnostic.Code != diagnosticCodeInferenceAmbiguous {
		t.Fatalf("error = %v, want INFERENCE_AMBIGUOUS", err)
	}
}

func TestDuplicatesPublishedSurface(t *testing.T) {
	root := newRootCmd("test", "test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"schema", "duplicates"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), schemas.DuplicatesV1()) {
		t.Fatal("schema duplicates output differs from the published artifact")
	}

	caps := buildCapabilities()
	if caps.Schemas["duplicates"] != schemas.DuplicatesSchemaV1 {
		t.Fatalf("capabilities schemas = %v", caps.Schemas)
	}
	if caps.Commands["duplicates"].Interactive || caps.Commands["schema duplicates"].Description == "" {
		t.Fatalf("capabilities commands = %v", caps.Commands)
	}
	if got := caps.Formats["duplicates"]; got.Default != "json" || len(got.Formats) != 3 {
		t.Fatalf("capabilities formats = %+v", got)
	}
	if caps.ErrorCodes["DUPLICATES_FOUND"].ExitCode != ErrCodeExceptions {
		t.Fatalf("DUPLICATES_FOUND = %+v", caps.ErrorCodes["DUPLICATES_FOUND"])
	}
}
