package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/schemas"
)

// writeQualityWorkspace writes a one-row bank and books file and a config
// whose books parser carries extra settings.
func writeQualityWorkspace(t *testing.T, bank, books, booksExtra string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	writeTestFile(t, filepath.Join(dir, "bank.csv"), "Date,Amount,Ref,Currency\n"+bank+"\n")
	writeTestFile(t, filepath.Join(dir, "books.csv"), "Date,Amount,Ref,Currency\n"+books+"\n")
	configPath = filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, multiplier: 100, ref_col: Ref, currency_col: Currency}
  books:
    file_pattern: books.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, multiplier: 100, ref_col: Ref, currency_col: Currency`+booksExtra+`}
pairs:
  p: {left: bank, right: books}
`)
	return dir, configPath
}

func reconcileResult(t *testing.T, configPath string, args ...string) engine.Result {
	t.Helper()
	out := filepath.Join(filepath.Dir(configPath), "result.json")
	args = append(append([]string{"--config", configPath}, args...), "--out", out)
	if _, stderr, err := runCLI(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	data, err := os.ReadFile(out) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	var result engine.Result
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// TestReconcileReportsRoundedAmounts is the case from issue #187: 1.005 and
// 1.01 become the same minor units, and the result must say one was rounded.
func TestReconcileReportsRoundedAmounts(t *testing.T) {
	_, configPath := writeQualityWorkspace(t, "2027-01-01,1.0100,A,USD", "2027-01-01,1.005,A,USD", "")
	result := reconcileResult(t, configPath, "reconcile")
	if result.Summary.MatchedCount != 1 || len(result.Summary.Inputs) != 2 || len(result.Warnings) != 1 {
		t.Fatalf("summary = %+v, warnings = %q", result.Summary, result.Warnings)
	}
	bank, books := result.Summary.Inputs[0], result.Summary.Inputs[1]
	if bank.RowsRounded != 0 || books.RowsRounded != 1 || len(books.RoundedRows) != 1 ||
		books.RoundedRows[0] != (engine.RoundedRow{File: "books.csv", Row: 2, Column: "Amount", Value: "1.005"}) {
		t.Fatalf("inputs = %+v", result.Summary.Inputs)
	}
}

func TestReconcileRefusesExtraPrecision(t *testing.T) {
	_, configPath := writeQualityWorkspace(t, "2027-01-01,1.01,A,USD", "2027-01-01,1.005,A,USD", ", on_extra_precision: fail")
	_, _, err := runCLI(t, "--config", configPath, "reconcile")
	if err == nil {
		t.Fatal("expected the amount to be refused")
	}
	var details rowParseDetails
	diagnostic := decodeDetails(t, err, &details)
	if diagnostic.Code != diagnosticCodeRowParseError || ExitCode(err) != ErrCodeConfig || details.Row != 2 || details.Column != "Amount" || details.Value != "1.005" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	if !strings.Contains(diagnostic.Suggestions[0], "parser.multiplier") {
		t.Fatalf("suggestion = %q", diagnostic.Suggestions[0])
	}
}

// TestReconcileReportsEmptyCurrency is the case from issue #189, through the
// streaming and the batch path, which report warnings separately.
func TestReconcileReportsEmptyCurrency(t *testing.T) {
	for name, pairExtra := range map[string]string{"streaming": "", "batch": ", passes: [{type: one_to_many}]"} {
		t.Run(name, func(t *testing.T) {
			_, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,USD", "2027-01-01,1.00,A,", "")
			raw, err := os.ReadFile(configPath) // #nosec G304 -- path is under t.TempDir().
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, configPath, strings.Replace(string(raw), "right: books}", "right: books"+pairExtra+"}", 1))
			result := reconcileResult(t, configPath, "reconcile")
			if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], `source "books": 1 row(s) had an empty currency`) {
				t.Fatalf("warnings = %q", result.Warnings)
			}
			if inputs := result.Summary.Inputs; len(inputs) != 2 || inputs[0].RowsWithoutCurrency != 0 || inputs[1].RowsWithoutCurrency != 1 {
				t.Fatalf("inputs = %+v", inputs)
			}
		})
	}
}

// TestReconcileStaysQuietOnCleanInputs checks that runs with nothing to report
// keep their output: no inputs, no warnings, even if no row names a currency.
func TestReconcileStaysQuietOnCleanInputs(t *testing.T) {
	for _, currency := range []string{"USD", ""} {
		_, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,"+currency, "2027-01-01,1.00,A,"+currency, "")
		if result := reconcileResult(t, configPath, "reconcile"); result.Summary.Inputs != nil || result.Warnings != nil {
			t.Errorf("currency %q: inputs = %+v, warnings = %q", currency, result.Summary.Inputs, result.Warnings)
		}
	}
	_, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,USD", "2027-01-01,1.00,A,", ", currency: USD")
	if result := reconcileResult(t, configPath, "reconcile"); result.Summary.Inputs != nil || result.Warnings != nil || result.Summary.Currency != "USD" {
		t.Errorf("stated currency: summary = %+v, warnings = %q", result.Summary, result.Warnings)
	}
}

func TestParseAndDuplicatesWarnAboutRounding(t *testing.T) {
	dir, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,USD", "2027-01-01,1.005,A,USD", "")
	books := filepath.Join(dir, "books.csv")
	for _, args := range [][]string{
		{"parse", "--source", "books", "--file", books},
		{"duplicates", books, "--source", "books", "--out", filepath.Join(dir, "d.json")},
	} {
		_, stderr, err := runCLI(t, append([]string{"--config", configPath}, args...)...)
		if err != nil || !strings.Contains(stderr, `warning: source "books": rounded amounts in 1 row`) {
			t.Errorf("%s: err = %v, stderr = %s", args[0], err, stderr)
		}
	}
}

const typoWarning = `sources.books.parser.skip_blank_amounts: unknown key, ignored (did you mean "skip_blank_amount"?)`

// TestCommandsNameUnknownKeys is the case from issue #188: every command that
// loads the config names the key that has no effect, and still runs.
func TestCommandsNameUnknownKeys(t *testing.T) {
	dir, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,USD", "2027-01-01,1.00,A,USD", ", skip_blank_amounts: true")
	books := filepath.Join(dir, "books.csv")
	for _, args := range [][]string{
		{"config", "validate"},
		{"config", "check-source", "--source", "books", "--file", books},
		{"parse", "--source", "books", "--file", books},
		{"duplicates", books, "--source", "books", "--out", filepath.Join(dir, "d.json")},
		{"reconcile", "--out", filepath.Join(dir, "r.json")},
	} {
		_, stderr, err := runCLI(t, append([]string{"--config", configPath}, args...)...)
		if err != nil || strings.Count(stderr, "warning: "+typoWarning) != 1 {
			t.Errorf("%v: err = %v, stderr = %s", args, err, stderr)
		}
		if strings.Contains(stderr, "✅") {
			t.Errorf("%v: reports a clean config: %s", args, stderr)
		}
	}
}

func TestConfigValidateReportsUnknownKeysToAgents(t *testing.T) {
	_, configPath := writeQualityWorkspace(t, "", "", ", skip_blank_amounts: true")
	stdout, stderr, err := runCLI(t, "--agent", "--config", configPath, "config", "validate")
	if err != nil || stderr != "" {
		t.Fatalf("err = %v, stderr = %q", err, stderr)
	}
	var report configValidation
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	if !report.Valid || report.Config != configPath || len(report.Warnings) != 1 ||
		report.Warnings[0].Path != "sources.books.parser.skip_blank_amounts" || report.Warnings[0].DidYouMean != "skip_blank_amount" {
		t.Fatalf("report = %+v", report)
	}

	// When the config is also invalid, the diagnostic still names the key.
	_, configPath = writeQualityWorkspace(t, "", "", ", skip_blank_amounts: true, currency: dollars")
	_, _, err = runCLI(t, "--agent", "--config", configPath, "config", "validate")
	if err == nil {
		t.Fatal("expected an invalid currency to fail")
	}
	var details struct {
		Errors   []validationDetail `json:"errors"`
		Warnings []configWarning    `json:"warnings"`
	}
	decodeDetails(t, err, &details)
	if len(details.Errors) != 1 || details.Errors[0].Path != "sources.books.parser.currency" ||
		len(details.Warnings) != 1 || details.Warnings[0].Path != "sources.books.parser.skip_blank_amounts" {
		t.Fatalf("details = %+v", details)
	}
}

func TestConfigValidateStrictRejectsUnknownKeys(t *testing.T) {
	_, clean := writeQualityWorkspace(t, "", "", "")
	if _, stderr, err := runCLI(t, "--config", clean, "config", "validate", "--strict"); err != nil || !strings.Contains(stderr, "is valid") {
		t.Fatalf("clean config: err = %v, stderr = %q", err, stderr)
	}

	_, configPath := writeQualityWorkspace(t, "", "", ", skip_blank_amounts: true, currency: dollars")
	stdout, _, err := runCLI(t, "--agent", "--config", configPath, "config", "validate", "--strict")
	if err == nil || ExitCode(err) != ErrCodeConfig || stdout != "" {
		t.Fatalf("err = %v, stdout = %q; want exit 2 and no report", err, stdout)
	}
	var details struct {
		Errors   []validationDetail `json:"errors"`
		Warnings []configWarning    `json:"warnings"`
	}
	if diagnostic := decodeDetails(t, err, &details); diagnostic.Code != "CONFIG_INVALID" {
		t.Fatalf("code = %s", diagnostic.Code)
	}
	if len(details.Warnings) != 0 || len(details.Errors) != 2 || details.Errors[0].Path != "sources.books.parser.currency" ||
		details.Errors[1] != (validationDetail{Path: "sources.books.parser.skip_blank_amounts", Message: `unknown key (did you mean "skip_blank_amount"?)`, DidYouMean: "skip_blank_amount"}) {
		t.Fatalf("details = %+v", details)
	}

	_, configPath = writeQualityWorkspace(t, "", "", ", skip_blank_amounts: true")
	_, stderr, err := runCLI(t, "--config", configPath, "config", "validate", "--strict")
	if err == nil || !strings.Contains(stderr, `sources.books.parser.skip_blank_amounts: unknown key (did you mean "skip_blank_amount"?)`) || strings.Contains(stderr, "ignored") {
		t.Fatalf("err = %v, stderr = %q", err, stderr)
	}
}

// TestVerifyNamesUnknownKeys checks that verify passes a config with an
// unknown key, and names the key on the config_valid check.
func TestVerifyNamesUnknownKeys(t *testing.T) {
	dir, configPath := writeQualityWorkspace(t, "2027-01-01,1.00,A,USD", "2027-01-01,1.005,A,", ", skip_blank_amounts: true")
	result := filepath.Join(dir, "result.json")
	explanation := filepath.Join(dir, "explanation.json")
	mustRun(t, "--agent", "--config", configPath, "reconcile", "--out", result)
	writeTestFile(t, explanation, mustRun(t, "--agent", "explain", result))
	stdout, stderr, err := runCLI(t, "--agent", "--config", configPath, "verify", "--result", result, "--explanation", explanation)
	if err != nil {
		t.Fatalf("verify: %v\n%s\n%s", err, stdout, stderr)
	}
	var doc schemas.Verification
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.OK || doc.Checks[0].Name != "config_valid" || doc.Checks[0].Message != typoWarning {
		t.Fatalf("checks = %+v", doc.Checks)
	}
}
