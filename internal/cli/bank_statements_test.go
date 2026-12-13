package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/schemas"
)

const statementFixtures = "../../engine/parser/testdata/statements"

type statementDetails struct {
	Format string `json:"format"`
	Source string `json:"source"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

// copyStatementFixtures copies the statement fixtures into a temp dir.
func copyStatementFixtures(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(statementFixtures, name)) // #nosec G304 -- fixed test fixture path.
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, name), string(data))
	}
	return dir
}

const statementLedgerParser = `{type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, currency_col: currency, ref_col: reference, multiplier: 100}`

func TestReconcileReportsStatementBalancesWithoutConfig(t *testing.T) {
	dir := copyStatementFixtures(t, "camt053_v08.xml", "statement.sta", "statement.ofx", "ledger.csv")
	configPath := filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  camt:
    file_pattern: camt053_v08.xml
    parser: {type: camt053}
  mt:
    file_pattern: statement.sta
    parser: {}
  ofx:
    file_pattern: statement.ofx
    parser: {type: ofx, balance: {opening_minor: 100000}}
  ledger:
    file_pattern: ledger.csv
    parser: `+statementLedgerParser+`
pairs:
  camt: {left: camt, right: ledger, date_window: 3d}
  mt: {left: mt, right: ledger, date_window: 3d}
  ofx: {left: ofx, right: ledger, date_window: 3d}
`)
	for pair, opening := range map[string]string{"camt": "statement", "mt": "statement", "ofx": "config"} {
		t.Run(pair, func(t *testing.T) {
			data, stderr := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", pair)
			if strings.Contains(stderr, "balance_mismatch") {
				t.Fatalf("stderr = %q, want no mismatch", stderr)
			}
			var result engine.Result
			if err := json.Unmarshal([]byte(data), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Summary.Balances) != 1 {
				t.Fatalf("balances = %+v, want the statement's alone (the ledger has none)", result.Summary.Balances)
			}
			b := result.Summary.Balances[0]
			if b.Source != pair || b.Status != "match" || *b.OpeningMinor != 100000 || *b.ClosingMinor != 244475 ||
				b.OpeningFrom != opening || b.ClosingFrom != "statement" || b.Currency != "EUR" {
				t.Fatalf("balance = %+v", b)
			}
		})
	}
}

func TestStatementInvalidIsAnInputDiagnostic(t *testing.T) {
	dir := t.TempDir()
	bomb := filepath.Join(dir, "bank.xml")
	writeTestFile(t, bomb, `<?xml version="1.0"?>
<!DOCTYPE d [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;">]>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrStmt><Stmt><Ntry><AddtlNtryInf>&b;</AddtlNtryInf></Ntry></Stmt></BkToCstmrStmt></Document>
`)
	writeTestFile(t, filepath.Join(dir, "ledger.csv"), "date,amount,currency,reference\n2026-11-01,1.00,EUR,A\n")
	configPath := filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  bank:
    file_pattern: bank.xml
    parser: {type: camt053}
  ledger:
    file_pattern: ledger.csv
    parser: `+statementLedgerParser+`
pairs:
  p: {left: bank, right: ledger}
`)
	for name, args := range map[string][]string{
		"reconcile":    {"--agent", "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json")},
		"parse":        {"--agent", "--config", configPath, "parse", "--source", "bank", "--file", bomb},
		"duplicates":   {"--agent", "--config", configPath, "duplicates", "--source", "bank", bomb},
		"inspect":      {"--agent", "inspect", bomb},
		"config infer": {"--agent", "config", "infer", bomb, filepath.Join(dir, "ledger.csv")},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runCLI(t, args...)
			if err == nil {
				t.Fatal("expected the DOCTYPE to be refused")
			}
			var details statementDetails
			diagnostic := decodeDetails(t, err, &details)
			if diagnostic.Code != diagnosticCodeInputStatementInvalid || diagnostic.Category != diagnosticCategoryInput {
				t.Fatalf("diagnostic = %s/%s (%s), want INPUT_STATEMENT_INVALID/input", diagnostic.Code, diagnostic.Category, diagnostic.Message)
			}
			if ExitCode(err) != ErrCodeConfig {
				t.Fatalf("exit code = %d, want %d", ExitCode(err), ErrCodeConfig)
			}
			if details.Format != "camt053" || details.Reason != "doctype_forbidden" || details.Line != 2 ||
				!strings.HasSuffix(details.File, "bank.xml") || details.Source == "" || details.Detail == "" {
				t.Fatalf("details = %+v", details)
			}
		})
	}
}

func TestCapabilitiesListInputTypes(t *testing.T) {
	stdout := mustRun(t, "capabilities")
	var got schemas.Capabilities
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	types := map[string]schemas.InputTypeCapability{}
	for _, it := range got.Parser.InputTypes {
		types[it.Type] = it
	}
	for _, typ := range config.StatementTypes {
		if types[typ].ColumnMapping != "optional" || len(types[typ].Extensions) == 0 {
			t.Errorf("%s = %+v, want optional column mapping and extensions", typ, types[typ])
		}
	}
	if types["csv"].ColumnMapping != "required" {
		t.Errorf("csv = %+v", types["csv"])
	}
	if strings.Join(got.Parser.StatementFields, ",") != strings.Join(config.StatementFields, ",") {
		t.Errorf("statement_fields = %v", got.Parser.StatementFields)
	}
	if code, ok := got.ErrorCodes[diagnosticCodeInputStatementInvalid]; !ok || code.ExitCode != ErrCodeConfig {
		t.Errorf("error code = %+v, want INPUT_STATEMENT_INVALID with exit 2", code)
	}
}

func TestConfigInferProposesStatementType(t *testing.T) {
	dir := copyStatementFixtures(t, "statement.ofx", "ledger.csv")
	stdout := mustRun(t, "config", "infer", filepath.Join(dir, "statement.ofx"), filepath.Join(dir, "ledger.csv"))
	var proposal schemas.ConfigProposal
	if err := json.Unmarshal([]byte(stdout), &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.Status != "ready" || proposal.Sources[0].Format != "ofx" {
		t.Fatalf("proposal = %s", stdout)
	}
	if !strings.Contains(proposal.ProposedYAML, "type: ofx") || strings.Contains(proposal.ProposedYAML, "date_layout: \"\"") {
		t.Fatalf("proposed yaml = %s", proposal.ProposedYAML)
	}
	configPath := filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, proposal.ProposedYAML)
	mustRun(t, "--config", configPath, "config", "validate")
	_, stderr, err := runCLI(t, "--config", configPath, "config", "check-source", "--source", "left", "--file", filepath.Join(dir, "statement.ofx"))
	if err != nil || !strings.Contains(stderr, `[ok] ref_col "reference" found`) {
		t.Fatalf("check-source: %v\n%s", err, stderr)
	}
}
