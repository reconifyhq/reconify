package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

type mixedCurrencyDetails struct {
	Source   string `json:"source"`
	File     string `json:"file"`
	Column   string `json:"column"`
	Row      int    `json:"row"`
	First    string `json:"first"`
	FirstRow int    `json:"first_row"`
	Found    string `json:"found"`
}

// writeCurrencyWorkspace writes a reconcile workspace whose left file holds
// leftAmounts (one CSV cell each, quoted) and whose right file is plain.
func writeCurrencyWorkspace(t *testing.T, parserExtra string, leftAmounts ...string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	var left strings.Builder
	left.WriteString("date,amount,ref\n")
	var right strings.Builder
	right.WriteString("date,amount,ref\n")
	for i, amount := range leftAmounts {
		ref := "R" + string(rune('1'+i))
		left.WriteString("2024-01-01,\"" + amount + "\"," + ref + "\n")
		right.WriteString("2024-01-01,1.00," + ref + "\n")
	}
	writeTestFile(t, filepath.Join(dir, "left.csv"), left.String())
	writeTestFile(t, filepath.Join(dir, "right.csv"), right.String())
	configPath = filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  left:
    file_pattern: left.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100, thousands: ","`+parserExtra+`}
  right:
    file_pattern: right.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
pairs:
  p: {left: left, right: right, date_window: 1d}
`)
	return dir, configPath
}

func TestReconcileRejectsMixedCurrencyWithRowDiagnostic(t *testing.T) {
	dir, configPath := writeCurrencyWorkspace(t, "", "$1,000.00", "5.00", "€3.00")
	_, _, err := runCLI(t, "--agent", "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json"))
	if err == nil {
		t.Fatal("expected a mixed currency failure")
	}
	var details mixedCurrencyDetails
	diagnostic := decodeDetails(t, err, &details)
	if diagnostic.Code != diagnosticCodeInputMixedCurrency || diagnostic.Category != diagnosticCategoryInput {
		t.Fatalf("diagnostic = %s/%s (%s), want INPUT_MIXED_CURRENCY/input", diagnostic.Code, diagnostic.Category, diagnostic.Message)
	}
	if ExitCode(err) != ErrCodeConfig {
		t.Fatalf("exit code = %d, want %d (exit codes are frozen)", ExitCode(err), ErrCodeConfig)
	}
	if details.Source != "left" || details.Column != "amount" || details.Row != 4 || details.FirstRow != 2 ||
		details.First != "$" || details.Found != "EUR" || !strings.HasSuffix(details.File, "left.csv") {
		t.Fatalf("details = %+v", details)
	}
	if !strings.Contains(diagnostic.Message, "row 4") {
		t.Fatalf("message %q does not name the row", diagnostic.Message)
	}
}

func TestReconcileAcceptsConsistentCurrencySymbols(t *testing.T) {
	dir, configPath := writeCurrencyWorkspace(t, ", currency: USD", "$1.00", "-$1,000.00", "USD 2.00")
	if _, _, err := runCLI(t, "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json")); err != nil {
		t.Fatalf("reconcile with one consistent currency: %v", err)
	}
}

func TestStrictAmountsKeepsSymbolsAsParseErrors(t *testing.T) {
	dir, configPath := writeCurrencyWorkspace(t, ", strict_amounts: true", "$1.00")
	_, _, err := runCLI(t, "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json"))
	if err == nil || !strings.Contains(err.Error(), "not a number") {
		t.Fatalf("err = %v, want a not-a-number parse error under strict_amounts", err)
	}
	if mixedCurrencyErr(err) != nil {
		t.Fatal("strict_amounts must not run currency detection")
	}
	if _, _, err := runCLI(t, "config", "validate", "-c", configPath); err != nil {
		t.Fatalf("strict_amounts should be a valid config key: %v", err)
	}
}

func TestCheckSourceReportsMixedCurrency(t *testing.T) {
	_, configPath := writeCurrencyWorkspace(t, "", "$1.00", "€2.00")
	_, _, err := runCLI(t, "--agent", "--config", configPath, "config", "check-source", "--source", "left", "--file", filepath.Join(filepath.Dir(configPath), "left.csv"))
	if err == nil {
		t.Fatal("expected check-source to fail")
	}
	var details mixedCurrencyDetails
	diagnostic := decodeDetails(t, err, &details)
	if diagnostic.Code != diagnosticCodeInputMixedCurrency || details.Row != 3 || details.FirstRow != 2 || details.Source != "left" {
		t.Fatalf("diagnostic = %s, details = %+v; want INPUT_MIXED_CURRENCY at row 3 (first at row 2) of left", diagnostic.Code, details)
	}
}

func TestInspectReportsCurrencyColumnsAsAmounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "euro.csv")
	writeTestFile(t, path, "date,amount,ref\n2024-01-01,\"1 234,56 €\",A\n2024-01-02,\"-45,00 €\",B\n2024-01-03,\"12,00 €\",C\n")
	stdout, _, err := runCLI(t, "inspect", path, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var profile schemas.Profile
	if err := json.Unmarshal([]byte(stdout), &profile); err != nil {
		t.Fatalf("decode profile: %v\n%s", err, stdout)
	}
	for _, column := range profile.Columns {
		if column.Name != "amount" {
			continue
		}
		format := column.AmountFormat
		if column.InferredType != "amount" || format == nil || format.Decimal != "," || format.Thousands != " " ||
			format.Currency != "EUR" || format.CurrencySymbol != "€" {
			t.Fatalf("amount column = %s %+v", column.InferredType, format)
		}
		return
	}
	t.Fatal("no amount column in profile")
}

func TestConfigInferReportsSourceCurrency(t *testing.T) {
	dir := t.TempDir()
	var left, right strings.Builder
	left.WriteString("date,amount,ref\n")
	right.WriteString("date,amount,ref\n")
	for i := 1; i <= 100; i++ {
		left.WriteString("2024-01-01,\"$" + strings.Repeat("1", 1) + "." + "00\",REF-" + string(rune('A'+i%26)) + string(rune('a'+i/26)) + "\n")
		right.WriteString("2024-01-01,1.00,REF-" + string(rune('A'+i%26)) + string(rune('a'+i/26)) + "\n")
	}
	leftPath, rightPath := filepath.Join(dir, "left.csv"), filepath.Join(dir, "right.csv")
	writeTestFile(t, leftPath, left.String())
	writeTestFile(t, rightPath, right.String())
	stdout, _, err := runCLI(t, "config", "infer", leftPath, rightPath)
	if err != nil {
		t.Fatal(err)
	}
	var proposal schemas.ConfigProposal
	if err := json.Unmarshal([]byte(stdout), &proposal); err != nil {
		t.Fatalf("decode proposal: %v\n%s", err, stdout)
	}
	if len(proposal.Sources) != 2 || proposal.Sources[0].Currency != "$" || proposal.Sources[1].Currency != "" {
		t.Fatalf("currencies = %+v, want left $ as written and right unset", proposal.Sources)
	}
}
