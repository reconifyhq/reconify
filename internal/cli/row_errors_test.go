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

type rowParseDetails struct {
	Source string `json:"source"`
	File   string `json:"file"`
	Row    int    `json:"row"`
	Column string `json:"column"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

// writeDraftInvoiceWorkspace writes the export from issue #158, where a draft
// invoice has a blank amount, and a bank file holding the two real invoices.
func writeDraftInvoiceWorkspace(t *testing.T, invoiceParserExtra string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	writeTestFile(t, filepath.Join(dir, "invoices.csv"), `Date,Description,Reference,Amount,Currency
2026-11-03,CLIENT,INV-1,100.00,EUR
2026-11-04,DRAFT,INV-2,,EUR
2026-11-05,CLIENT,INV-3,50.00,EUR
`)
	writeTestFile(t, filepath.Join(dir, "bank.csv"), `Date,Description,Reference,Amount,Currency
2026-11-03,CLIENT,INV-1,100.00,EUR
2026-11-05,CLIENT,INV-3,50.00,EUR
`)
	configPath = filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  invoices:
    file_pattern: invoices.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, currency_col: Currency, ref_col: Reference, multiplier: 100`+invoiceParserExtra+`}
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, currency_col: Currency, ref_col: Reference, multiplier: 100}
pairs:
  p: {left: invoices, right: bank, date_window: 0d}
`)
	return dir, configPath
}

func TestRowParseFailureIsAnInputDiagnostic(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, "")
	for name, args := range map[string][]string{
		"reconcile": {"--agent", "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json")},
		"parse":     {"--agent", "--config", configPath, "parse", "--source", "invoices", "--file", filepath.Join(dir, "invoices.csv")},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runCLI(t, args...)
			if err == nil {
				t.Fatal("expected the blank amount to fail the run")
			}
			var details rowParseDetails
			diagnostic := decodeDetails(t, err, &details)
			if diagnostic.Code != diagnosticCodeRowParseError || diagnostic.Category != diagnosticCategoryInput {
				t.Fatalf("diagnostic = %s/%s (%s), want ROW_PARSE_ERROR/input", diagnostic.Code, diagnostic.Category, diagnostic.Message)
			}
			if ExitCode(err) != ErrCodeConfig {
				t.Fatalf("exit code = %d, want %d", ExitCode(err), ErrCodeConfig)
			}
			if details.Source != "invoices" || details.Row != 3 || details.Column != "Amount" || details.Value != "" ||
				details.Reason != `amount column "Amount" is empty` || !strings.HasSuffix(details.File, "invoices.csv") {
				t.Fatalf("details = %+v", details)
			}
			if len(diagnostic.Suggestions) == 0 || !strings.Contains(diagnostic.Suggestions[0], "on_row_error: skip") {
				t.Fatalf("suggestions = %v, want a pointer to on_row_error: skip", diagnostic.Suggestions)
			}
		})
	}
}

func TestOnRowErrorSkipReconcilesAndReportsSkippedRows(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, ", on_row_error: skip")
	resultPath := filepath.Join(dir, "result.json")
	if _, stderr, err := runCLI(t, "--config", configPath, "reconcile", "--out", resultPath); err != nil {
		t.Fatalf("reconcile: %v\n%s", err, stderr)
	}
	data, err := os.ReadFile(resultPath) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	var result engine.Result
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Summary.TotalLeft != 2 || result.Summary.MatchedCount != 2 || result.Summary.UnmatchedLeft != 0 {
		t.Fatalf("summary = %+v, want the two real invoices matched", result.Summary)
	}
	if len(result.Summary.Inputs) != 2 {
		t.Fatalf("inputs = %+v, want one entry per source", result.Summary.Inputs)
	}
	invoices := result.Summary.Inputs[0]
	want := engine.InputSummary{
		Source: "invoices", RowsRead: 3, RowsKept: 2, RowsSkipped: 1,
		SkippedRows: []engine.SkippedRow{{File: "invoices.csv", Row: 3, Column: "Amount", Value: "", Reason: `amount column "Amount" is empty`}},
	}
	if invoices.Source != want.Source || invoices.RowsRead != want.RowsRead || invoices.RowsKept != want.RowsKept ||
		invoices.RowsFiltered != 0 || invoices.RowsSkipped != want.RowsSkipped || len(invoices.SkippedRows) != 1 ||
		invoices.SkippedRows[0] != want.SkippedRows[0] {
		t.Fatalf("invoices input = %+v, want %+v", invoices, want)
	}
	if bank := result.Summary.Inputs[1]; bank.Source != "bank" || bank.RowsSkipped != 0 || bank.SkippedRows != nil {
		t.Fatalf("bank input = %+v", bank)
	}

	// explain must not present the run as clean: it counts skipped rows as
	// a finding and carries the rows in its summary.
	stdout, stderr, err := runCLI(t, "explain", resultPath)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, stderr)
	}
	var explanation schemas.Explanation
	if err := json.Unmarshal([]byte(stdout), &explanation); err != nil {
		t.Fatalf("decode explanation: %v\n%s", err, stdout)
	}
	found := false
	for _, finding := range explanation.Findings {
		if finding.Category == "skipped_rows" {
			found = finding.Count == 1
		}
	}
	if !found {
		t.Fatalf("findings = %+v, want skipped_rows with count 1", explanation.Findings)
	}
	if len(explanation.Summary.Inputs) == 0 || len(explanation.Summary.Inputs[0].SkippedRows) != 1 {
		t.Fatalf("explanation summary inputs = %+v", explanation.Summary.Inputs)
	}
}

func TestParseWithOnRowErrorSkipWarnsOnStderr(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, ", on_row_error: skip")
	_, stderr, err := runCLI(t, "--config", configPath, "parse", "--source", "invoices", "--file", filepath.Join(dir, "invoices.csv"), "--format", "json")
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, `source "invoices": skipped 1 row that failed to parse`) || !strings.Contains(stderr, `row 3 column "Amount"`) {
		t.Fatalf("stderr = %q, want a skipped-row warning naming row 3", stderr)
	}
}

func TestCheckSourceWithOnRowErrorSkip(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, ", on_row_error: skip")
	file := filepath.Join(dir, "invoices.csv")
	_, stderr, err := runCLI(t, "--config", configPath, "config", "check-source", "--source", "invoices", "--file", file)
	if err != nil {
		t.Fatalf("check-source should pass when some rows parse under skip: %v\n%s", err, stderr)
	}
	// check-source numbers sampled rows by data row (row 2 is physical row 3).
	if !strings.Contains(stderr, `[!] row 2: amount column "Amount" is empty`) || !strings.Contains(stderr, "would be skipped") {
		t.Fatalf("stderr = %q, want the bad row reported as a warning", stderr)
	}

	// When no sampled row parses the mapping is wrong; skipping would drop
	// the whole file, so check-source still fails.
	writeTestFile(t, file, "Date,Description,Reference,Amount,Currency\n03/11/2026,CLIENT,INV-1,100.00,EUR\n")
	if _, _, err := runCLI(t, "--config", configPath, "config", "check-source", "--source", "invoices", "--file", file); err == nil {
		t.Fatal("check-source should fail when every sampled row fails to parse")
	}
}

func TestOnRowErrorRejectsUnknownPolicy(t *testing.T) {
	_, configPath := writeDraftInvoiceWorkspace(t, ", on_row_error: ignore")
	_, _, err := runCLI(t, "config", "validate", "-c", configPath)
	if err == nil {
		t.Fatal("expected an unknown on_row_error to fail validation")
	}
	var details validationDetails
	decodeDetails(t, err, &details)
	for _, entry := range details.Errors {
		if entry.Path == "sources.invoices.parser.on_row_error" && strings.Contains(entry.Message, "must be one of [fail, skip]") {
			return
		}
	}
	t.Fatalf("validation errors = %+v, want sources.invoices.parser.on_row_error", details.Errors)
}

func TestDuplicatesWithOnRowErrorSkipWarnsOnStderr(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, ", on_row_error: skip")
	_, stderr, err := runCLI(t, "--config", configPath, "duplicates", "--source", "invoices", "--rule", "exact", filepath.Join(dir, "invoices.csv"))
	if err != nil {
		t.Fatalf("duplicates: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, `source "invoices": skipped 1 row that failed to parse`) {
		t.Fatalf("stderr = %q, want a skipped-row warning", stderr)
	}
}

func TestSkipBlankAmountInCSVResultAndCheckSource(t *testing.T) {
	dir, configPath := writeDraftInvoiceWorkspace(t, ", skip_blank_amount: true")
	data := captureCSVResult(t, configPath, dir)
	if !strings.Contains(data, "skipped_row,") || !strings.Contains(data, `invoices.csv,,3,,`) ||
		!strings.Contains(data, `"amount column ""Amount"" is empty"`) {
		t.Fatalf("csv result does not list the skipped row:\n%s", data)
	}

	file := filepath.Join(dir, "invoices.csv")
	_, stderr, err := runCLI(t, "--config", configPath, "config", "check-source", "--source", "invoices", "--file", file)
	if err != nil || !strings.Contains(stderr, "[!] row 2") {
		t.Fatalf("check-source should warn about the blank amount: %v\n%s", err, stderr)
	}
	// A bad date is not a blank amount, so it still fails check-source.
	writeTestFile(t, file, "Date,Description,Reference,Amount,Currency\n2026-11-03,CLIENT,INV-1,100.00,EUR\n2026-11-04,DRAFT,INV-2,,EUR\n03/11/2026,CLIENT,INV-3,50.00,EUR\n")
	_, stderr, err = runCLI(t, "--config", configPath, "config", "check-source", "--source", "invoices", "--file", file)
	if err == nil || !strings.Contains(stderr, "[!] row 2") || !strings.Contains(stderr, "[x] row 3") {
		t.Fatalf("check-source: err = %v\n%s; want the blank amount as a warning and the bad date as an error", err, stderr)
	}
}

// captureCSVResult reconciles to a CSV file and returns its contents.
func captureCSVResult(t *testing.T, configPath, dir string) string {
	t.Helper()
	out := filepath.Join(dir, "result.csv")
	if _, stderr, err := runCLI(t, "--config", configPath, "reconcile", "--format", "csv", "--out", out); err != nil {
		t.Fatalf("reconcile: %v\n%s", err, stderr)
	}
	data, err := os.ReadFile(out) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
