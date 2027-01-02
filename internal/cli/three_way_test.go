package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

const threeWayFixtureDir = "../../engine/threeway/testdata"

// threeWayWorkspace copies the fixtures and the given config into a temp
// directory and returns the config path.
func threeWayWorkspace(t *testing.T, cfg string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"purchase_orders.csv", "goods_receipts.csv", "invoices.csv"} {
		data, err := os.ReadFile(filepath.Join(threeWayFixtureDir, name)) // #nosec G304 -- test fixture.
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil { // #nosec G703 -- fixed fixture names in a test temp dir.
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "reconify.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const threeWayConfig = `version: 1
three_way:
  purchase_orders:
    file_pattern: purchase_orders.csv
  goods_receipts:
    file_pattern: goods_receipts.csv
  invoices:
    file_pattern: invoices.csv
    parser:
      document_col: Invoice Number
  tolerances:
    price_percent: 2
`

func runThreeWayCmd(t *testing.T, args ...string) ([]byte, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	var stderr bytes.Buffer
	root := newRootCmd("test", "test")
	root.SetOut(&stderr)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"three-way", "--out", out}, args...))
	err := root.Execute()
	data, _ := os.ReadFile(out) // #nosec G304 -- test temp path.
	return data, stderr.String(), err
}

func decodeThreeWay(t *testing.T, data []byte) schemas.ThreeWay {
	t.Helper()
	var report schemas.ThreeWay
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, data)
	}
	return report
}

func TestThreeWayWithConfig(t *testing.T) {
	cfg := threeWayWorkspace(t, threeWayConfig)
	data, stderr, err := runThreeWayCmd(t, "--config", cfg)
	if err != nil {
		t.Fatalf("three-way: %v\n%s", err, stderr)
	}
	report := decodeThreeWay(t, data)
	s := report.Summary
	if report.Schema != schemas.ThreeWaySchemaV1 || s.Lines != 10 || s.Matched != 3 || s.Exceptions != 5 || s.NotInvoiced != 2 {
		t.Fatalf("summary = %+v", s)
	}
	if report.Documents.Invoices.File != "invoices.csv" || report.Documents.Invoices.Columns.Document != "Invoice Number" {
		t.Fatalf("invoices document = %+v", report.Documents.Invoices)
	}
	for _, f := range report.Documents.Invoices.Detected {
		if f == "document" {
			t.Fatal("a configured column must not be reported as detected")
		}
	}
	if !strings.Contains(stderr, "3 matched, 1 price variance, 1 quantity variance, 1 not received, 2 not ordered, 2 not invoiced") {
		t.Fatalf("stderr = %q", stderr)
	}
	if report.Tolerances.PricePercent != "2" {
		t.Fatalf("tolerances = %+v", report.Tolerances)
	}
}

func TestThreeWayFlagsWithoutConfig(t *testing.T) {
	fixtures, err := filepath.Abs(threeWayFixtureDir)
	if err != nil {
		t.Fatal(err)
	}
	// No reconify.yaml in the working directory: every column is detected.
	t.Setenv("RECONIFY_CONFIG", "")
	t.Chdir(t.TempDir())
	abs := func(name string) string { return filepath.Join(fixtures, name) }
	args := []string{"--purchase-orders", abs("purchase_orders.csv"), "--goods-receipts", abs("goods_receipts.csv"), "--invoices", abs("invoices.csv")}
	data, stderr, err := runThreeWayCmd(t, args...)
	if err != nil {
		t.Fatalf("three-way: %v\n%s", err, stderr)
	}
	// Without the 2% price tolerance the within-tolerance line is a variance.
	if s := decodeThreeWay(t, data).Summary; s.Matched != 2 || s.PriceVariance != 2 {
		t.Fatalf("summary = %+v", s)
	}
	data, _, err = runThreeWayCmd(t, append(args, "--price-tolerance-percent", "2")...)
	if err != nil {
		t.Fatal(err)
	}
	if s := decodeThreeWay(t, data).Summary; s.Matched != 3 || s.PriceVariance != 1 {
		t.Fatalf("summary with tolerance flag = %+v", s)
	}
	data, _, err = runThreeWayCmd(t, append(args, "--match-on", "item")...)
	if err != nil {
		t.Fatal(err)
	}
	if report := decodeThreeWay(t, data); report.MatchOn != "item" {
		t.Fatalf("match_on = %q", report.MatchOn)
	}
}

func TestThreeWayFlagsOverrideConfig(t *testing.T) {
	cfg := threeWayWorkspace(t, threeWayConfig)
	data, _, err := runThreeWayCmd(t, "--config", cfg, "--price-tolerance-percent", "5")
	if err != nil {
		t.Fatal(err)
	}
	if s := decodeThreeWay(t, data).Summary; s.Matched != 4 || s.PriceVariance != 0 {
		t.Fatalf("summary = %+v", s)
	}
}

func TestThreeWayOutputFormats(t *testing.T) {
	cfg := threeWayWorkspace(t, threeWayConfig)
	data, _, err := runThreeWayCmd(t, "--config", cfg, "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 11 || strings.Join(records[0], ",") != strings.Join(threeWayCSVHeader, ",") {
		t.Fatalf("csv header/rows = %d %v", len(records), records[0])
	}
	if got := records[2]; got[0] != "PO-1001" || got[4] != "matched" || got[18] != "GR-502;GR-507" {
		t.Fatalf("partial receipt row = %v", got)
	}
	if got := records[3]; got[12] != "within_tolerance" {
		t.Fatalf("within tolerance row = %v", got)
	}

	data, _, err = runThreeWayCmd(t, "--config", cfg, "--format", "table")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "PO_NUMBER") || !strings.Contains(string(data), "quantity_variance") {
		t.Fatalf("table = %q", data)
	}
}

func TestThreeWayFailIfExceptionsExitsFour(t *testing.T) {
	cfg := threeWayWorkspace(t, threeWayConfig)
	data, _, err := runThreeWayCmd(t, "--config", cfg, "--fail-if-exceptions")
	var cliErr *Error
	if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeExceptions || cliErr.Diagnostic.Code != diagnosticCodeThreeWayExceptions {
		t.Fatalf("error = %v, want exit 4 %s", err, diagnosticCodeThreeWayExceptions)
	}
	if cliErr.Diagnostic.Details["exceptions"] != 5 {
		t.Fatalf("details = %v", cliErr.Diagnostic.Details)
	}
	if decodeThreeWay(t, data).Summary.Exceptions != 5 {
		t.Fatal("the report must still be written when --fail-if-exceptions fires")
	}

	// Open (not_invoiced) lines alone are not exceptions.
	dir := filepath.Dir(cfg)
	for name, body := range map[string]string{
		"purchase_orders.csv": "po,line,qty,unit_price\nP1,1,2,5\nP1,2,1,5\n",
		"goods_receipts.csv":  "po,line,qty\nP1,1,2\n",
		"invoices.csv":        "Invoice Number,po,line,qty,unit_price\nI1,P1,1,2,5\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, stderr, err := runThreeWayCmd(t, "--config", cfg, "--fail-if-exceptions"); err != nil {
		t.Fatalf("open lines must exit 0: %v\n%s", err, stderr)
	}
}

func TestThreeWayInputErrors(t *testing.T) {
	cases := []struct {
		name, file, body, code string
	}{
		{"bad quantity", "goods_receipts.csv", "PO Number,Line,Qty Received\nPO-1001,1,lots\n", diagnosticCodeRowParseError},
		{"missing column", "goods_receipts.csv", "PO Number,Line,Shipped\nPO-1001,1,3\n", diagnosticCodeInputMismatch},
		{"duplicate line", "purchase_orders.csv", "PO Number,Line,Qty,Unit Price\nPO-1,1,1,5\nPO-1,1,1,5\n", diagnosticCodeInputMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := threeWayWorkspace(t, threeWayConfig)
			if err := os.WriteFile(filepath.Join(filepath.Dir(cfg), tc.file), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := runThreeWayCmd(t, "--config", cfg)
			var cliErr *Error
			if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeConfig || cliErr.Diagnostic.Code != tc.code {
				t.Fatalf("error = %v, want exit %d %s", err, ErrCodeConfig, tc.code)
			}
			if cliErr.Diagnostic.Details["document"] == nil {
				t.Fatalf("details = %v", cliErr.Diagnostic.Details)
			}
		})
	}
}

func TestThreeWayUsageAndConfigErrors(t *testing.T) {
	cfg := threeWayWorkspace(t, threeWayConfig)
	noFiles := threeWayWorkspace(t, "version: 1\nthree_way:\n  tolerances:\n    price_percent: 2\n")
	badTol := threeWayWorkspace(t, threeWayConfig+"    quantity: -1\n")
	for name, args := range map[string][]string{
		"argument":           {"--config", cfg, "extra"},
		"unknown format":     {"--config", cfg, "--format", "xml"},
		"unknown match key":  {"--config", cfg, "--match-on", "sku"},
		"negative tolerance": {"--config", cfg, "--price-tolerance-percent", "-1"},
		"no files":           {"--config", noFiles},
		"missing file":       {"--config", noFiles, "--purchase-orders", "nope.csv", "--goods-receipts", "nope.csv", "--invoices", "nope.csv"},
		"invalid config":     {"--config", badTol},
		"missing config":     {"--config", filepath.Join(t.TempDir(), "none.yaml")},
	} {
		_, _, err := runThreeWayCmd(t, args...)
		var cliErr *Error
		if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeConfig {
			t.Errorf("%s: error = %v, want exit %d", name, err, ErrCodeConfig)
		}
	}
}

func TestThreeWayPublishedSurface(t *testing.T) {
	root := newRootCmd("test", "test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"schema", "three-way"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), schemas.ThreeWayV1()) {
		t.Fatal("schema three-way output differs from the published artifact")
	}
	caps := buildCapabilities()
	if caps.Schemas["three_way"] != schemas.ThreeWaySchemaV1 {
		t.Fatalf("capabilities schemas = %v", caps.Schemas)
	}
	if caps.Commands["three-way"].Interactive || caps.Commands["schema three-way"].Description == "" {
		t.Fatalf("capabilities commands = %v", caps.Commands)
	}
	if got := caps.Formats["three-way"]; got.Default != "json" || len(got.Formats) != 3 {
		t.Fatalf("capabilities formats = %+v", got)
	}
	if caps.ErrorCodes[diagnosticCodeThreeWayExceptions].ExitCode != ErrCodeExceptions {
		t.Fatalf("%s = %+v", diagnosticCodeThreeWayExceptions, caps.ErrorCodes[diagnosticCodeThreeWayExceptions])
	}
}

func TestThreeWayRoundedTotals(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "po.csv"), "PO Number,Line,Quantity,Line Total\nP1,1,1,10.005\n")
	writeTestFile(t, filepath.Join(dir, "gr.csv"), "PO Number,Line,Quantity\nP1,1,1\n")
	writeTestFile(t, filepath.Join(dir, "inv.csv"), "PO Number,Line,Quantity,Line Total\nP1,1,1,10.01\n")
	cfg := filepath.Join(dir, "reconify.yaml")
	config := "version: 1\nthree_way:\n  purchase_orders: {file_pattern: po.csv, parser: {on_extra_precision: POLICY}}\n  goods_receipts: {file_pattern: gr.csv}\n  invoices: {file_pattern: inv.csv}\n"
	writeTestFile(t, cfg, strings.Replace(config, "POLICY", "round", 1))
	data, stderr, err := runThreeWayCmd(t, "--config", cfg)
	if err != nil {
		t.Fatal(err)
	}
	report := decodeThreeWay(t, data)
	if report.Documents.PurchaseOrders.RowsRounded != 1 || report.Summary.Matched != 0 || !strings.Contains(stderr, `warning: source "purchase_orders": rounded amounts in 1 row`) {
		t.Fatalf("report = %+v\nstderr = %s", report, stderr)
	}

	writeTestFile(t, cfg, strings.Replace(config, "POLICY", "fail", 1))
	_, _, err = runThreeWayCmd(t, "--config", cfg)
	var cliErr *Error
	if !errors.As(err, &cliErr) || cliErr.Diagnostic.Code != diagnosticCodeRowParseError || cliErr.Diagnostic.Details["value"] != "10.005" {
		t.Fatalf("err = %v, want ROW_PARSE_ERROR for 10.005", err)
	}
}
