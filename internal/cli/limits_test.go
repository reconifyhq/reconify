package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

type limitDetails struct {
	Limit  string `json:"limit"`
	Value  int64  `json:"value"`
	Max    int64  `json:"max"`
	Source string `json:"source"`
	File   string `json:"file"`
	Row    int64  `json:"row"`
}

// writeLimitWorkspace writes a two-source config whose left file has rows data
// rows and an optional extra YAML block (for example a limits block).
func writeLimitWorkspace(t *testing.T, rows int, extraYAML string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	var left strings.Builder
	left.WriteString("date,amount,ref\n")
	for i := 1; i <= rows; i++ {
		fmt.Fprintf(&left, "2024-01-01,%d.00,R%d\n", i, i)
	}
	writeTestFile(t, filepath.Join(dir, "left.csv"), left.String())
	writeTestFile(t, filepath.Join(dir, "right.csv"), "date,amount,ref\n2024-01-01,1.00,R1\n")
	configPath = filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
`+extraYAML+`sources:
  left:
    file_pattern: left.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
  right:
    file_pattern: right.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
pairs:
  p: {left: left, right: right, date_window: 1d}
`)
	return dir, configPath
}

func requireLimitDiagnostic(t *testing.T, err error, limit string, maxValue int64) limitDetails {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s breach, got success", limit)
	}
	var details limitDetails
	diagnostic := decodeDetails(t, err, &details)
	if diagnostic.Code != diagnosticCodeInputLimitExceeded || diagnostic.Category != diagnosticCategoryInput {
		t.Fatalf("diagnostic = %s/%s (%s), want INPUT_LIMIT_EXCEEDED/input", diagnostic.Code, diagnostic.Category, diagnostic.Message)
	}
	if ExitCode(err) != ErrCodeConfig {
		t.Fatalf("exit code = %d, want %d", ExitCode(err), ErrCodeConfig)
	}
	if details.Limit != limit || details.Max != maxValue || details.Value <= maxValue {
		t.Fatalf("details = %+v, want limit %s max %d", details, limit, maxValue)
	}
	return details
}

func TestReconcileConfigLimitFailsFastWithDiagnostic(t *testing.T) {
	dir, configPath := writeLimitWorkspace(t, 5, "limits:\n  max_rows: 3\n")
	out := filepath.Join(dir, "result.json")
	_, _, err := runCLI(t, "--agent", "--config", configPath, "reconcile", "--out", out)
	details := requireLimitDiagnostic(t, err, parser.LimitMaxRows, 3)
	if details.Source != "left" || details.Row != 4 || !strings.HasSuffix(details.File, "left.csv") {
		t.Fatalf("details = %+v, want source left, row 4", details)
	}

	// The flag overrides the config, and an explicit 0 disables the limit.
	if _, _, err := runCLI(t, "--agent", "--config", configPath, "reconcile", "--out", out, "--max-rows", "0"); err != nil {
		t.Fatalf("--max-rows 0 should disable the config limit: %v", err)
	}
	_, _, err = runCLI(t, "--agent", "--config", configPath, "reconcile", "--out", out, "--max-rows", "2")
	requireLimitDiagnostic(t, err, parser.LimitMaxRows, 2)
}

func TestNoLimitsConfiguredKeepsBehaviour(t *testing.T) {
	dir, configPath := writeLimitWorkspace(t, 5, "")
	if _, _, err := runCLI(t, "--config", configPath, "reconcile", "--out", filepath.Join(dir, "result.json")); err != nil {
		t.Fatalf("reconcile without limits: %v", err)
	}
}

func TestAgentDefaultLimitsApplyAndCanBeOverridden(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wide-cell.csv")
	writeTestFile(t, path, "date,amount,note\n2024-01-01,1.00,"+strings.Repeat("x", 2<<20)+"\n")

	if _, _, err := runCLI(t, "inspect", path); err != nil {
		t.Fatalf("inspect without --agent has no default limits: %v", err)
	}
	_, _, err := runCLI(t, "--agent", "inspect", path)
	details := requireLimitDiagnostic(t, err, parser.LimitMaxCellBytes, 1<<20)
	if details.Source != path {
		t.Fatalf("source = %q, want the file path when no source mapping applies", details.Source)
	}
	if _, _, err := runCLI(t, "--agent", "inspect", path, "--max-cell-bytes", "0", "--max-row-bytes", "0"); err != nil {
		t.Fatalf("explicit 0 should disable the agent defaults: %v", err)
	}
}

func TestParseAndCheckSourceReportLimitBreaches(t *testing.T) {
	dir, configPath := writeLimitWorkspace(t, 5, "")
	left := filepath.Join(dir, "left.csv")

	_, _, err := runCLI(t, "--config", configPath, "parse", "--source", "left", "--file", left, "--max-rows", "2")
	requireLimitDiagnostic(t, err, parser.LimitMaxRows, 2)

	_, _, err = runCLI(t, "--config", configPath, "config", "check-source", "--source", "left", "--file", left, "--max-input-bytes", "10")
	details := requireLimitDiagnostic(t, err, parser.LimitMaxInputBytes, 10)
	if details.Source != "left" {
		t.Fatalf("source = %q, want left", details.Source)
	}

	_, _, err = runCLI(t, "config", "infer", left, filepath.Join(dir, "right.csv"), "--max-columns", "2")
	requireLimitDiagnostic(t, err, parser.LimitMaxColumns, 2)
}

func TestVerifyAppliesLimitsToSourceChecks(t *testing.T) {
	_, configPath := writeLimitWorkspace(t, 5, "limits:\n  max_input_bytes: 20\n")
	stdout, _, err := runCLI(t, "--config", configPath, "verify", "--format", "json")
	if err == nil {
		t.Fatal("expected verify to fail on the limit")
	}
	var doc schemas.Verification
	if jsonErr := json.Unmarshal([]byte(stdout), &doc); jsonErr != nil {
		t.Fatalf("decode verification: %v\n%s", jsonErr, stdout)
	}
	for _, check := range doc.Checks {
		if check.Name == "source_check:left" {
			if check.Status != schemas.VerificationFail || !strings.Contains(check.Message, "max_input_bytes") {
				t.Fatalf("source_check:left = %+v", check)
			}
			return
		}
	}
	t.Fatalf("no source_check:left in %+v", doc.Checks)
}

func TestConfigValidateRejectsInvalidLimits(t *testing.T) {
	_, configPath := writeLimitWorkspace(t, 1, "limits:\n  max_rows: -1\n  xlsx: {max_unzip_bytes: 10, max_xml_bytes: 20}\n")
	_, _, err := runCLI(t, "--agent", "config", "validate", "-c", configPath)
	if err == nil {
		t.Fatal("expected validation failure")
	}
	var details validationDetails
	decodeDetails(t, err, &details)
	paths := map[string]bool{}
	for _, entry := range details.Errors {
		paths[entry.Path] = true
	}
	if !paths["limits.max_rows"] || !paths["limits.xlsx.max_xml_bytes"] {
		t.Fatalf("validation paths = %v", paths)
	}

	_, _, err = runCLI(t, "inspect", configPath, "--max-rows", "-5")
	if err == nil || DiagnosticEnvelope(err).Diagnostic.Code != diagnosticCodeUsageError {
		t.Fatalf("negative flag should be a usage error, got %v", err)
	}
}

func TestCapabilitiesPublishLimits(t *testing.T) {
	caps := buildCapabilities()
	if _, ok := caps.ErrorCodes[diagnosticCodeInputLimitExceeded]; !ok {
		t.Fatal("capabilities do not list INPUT_LIMIT_EXCEEDED")
	}
	if len(caps.Limits) != len(inputLimitSpecs) {
		t.Fatalf("capabilities list %d limits, want %d", len(caps.Limits), len(inputLimitSpecs))
	}
	unzip := caps.Limits[parser.LimitXLSXMaxUnzipBytes]
	if unzip.ConfigKey != "limits.xlsx.max_unzip_bytes" || unzip.Flag != "--xlsx-max-unzip-bytes" || unzip.AgentDefault != 2<<30 {
		t.Fatalf("xlsx.max_unzip_bytes capability = %+v", unzip)
	}
	for _, command := range []string{"inspect", "parse", "reconcile", "verify"} {
		cmd, _, err := newRootCmd("test", "test").Find([]string{command})
		if err != nil {
			t.Fatal(err)
		}
		if cmd.Flags().Lookup("max-rows") == nil {
			t.Fatalf("%s has no --max-rows flag", command)
		}
	}
	if !strings.Contains(string(schemas.DiagnosticV1()), "INPUT_LIMIT_EXCEEDED") {
		t.Fatal("diagnostic schema does not describe INPUT_LIMIT_EXCEEDED")
	}
}
