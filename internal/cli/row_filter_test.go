package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRowFilterWorkspace(t *testing.T, filter string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	ledger := "date,account,ref,amount\n2024-01-01,512000,A,1.00\n2024-01-01,411000,A,-1.00\n2024-01-02,512000,B,2.00\n2024-01-02,401000,B,-2.00\n2024-01-03,512000,C,3.00\n"
	bank := "date,ref,amount\n2024-01-01,A,1.00\n2024-01-02,B,2.00\n2024-01-03,C,3.00\n"
	for name, data := range map[string]string{"ledger.csv": ledger, "bank.csv": bank} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configPath = filepath.Join(dir, "reconify.yaml")
	cfg := `version: 1
sources:
  ledger:
    file_pattern: ledger.csv
    parser:
      type: csv
      date_col: date
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 100
      ref_col: ref
` + filter + `
  bank:
    file_pattern: bank.csv
    parser:
      type: csv
      date_col: date
      date_layout: "2006-01-02"
      amount_col: amount
      multiplier: 100
      ref_col: ref
pairs:
  ledger_vs_bank:
    left: ledger
    right: bank
    date_window: 0d
`
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, configPath
}

func TestReconcileReportsFilteredInputs(t *testing.T) {
	for _, backend := range []string{"memory", "disk", "partitioned"} {
		t.Run(backend, func(t *testing.T) {
			dir, configPath := writeRowFilterWorkspace(t, "      filter:\n        - column: account\n          equals: 512000")
			cfg, err := os.ReadFile(configPath) // #nosec G304 -- t.TempDir test file.
			if err != nil {
				t.Fatal(err)
			}
			cfg = []byte(strings.Replace(string(cfg), "version: 1\n", "version: 1\nindex:\n  backend: "+backend+"\n", 1))
			if err := os.WriteFile(configPath, cfg, 0o600); err != nil { // #nosec G703 -- configPath is under t.TempDir().
				t.Fatal(err)
			}
			out := filepath.Join(dir, "result.json")
			root := newRootCmd("test", "test")
			root.SetArgs([]string{"reconcile", "--config", configPath, "--format", "json", "--out", out})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			var result struct {
				Summary struct {
					Matched int `json:"matched"`
					Inputs  []struct {
						Source       string `json:"source"`
						RowsRead     int    `json:"rows_read"`
						RowsKept     int    `json:"rows_kept"`
						RowsFiltered int    `json:"rows_filtered"`
					} `json:"inputs"`
				} `json:"summary"`
			}
			data, err := os.ReadFile(out) // #nosec G304 -- t.TempDir test file.
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if result.Summary.Matched != 3 {
				t.Fatalf("matched = %d, want 3", result.Summary.Matched)
			}
			inputs := result.Summary.Inputs
			if len(inputs) != 2 || inputs[0].Source != "ledger" || inputs[0].RowsRead != 5 || inputs[0].RowsKept != 3 || inputs[0].RowsFiltered != 2 ||
				inputs[1].Source != "bank" || inputs[1].RowsRead != 3 || inputs[1].RowsFiltered != 0 {
				t.Fatalf("inputs = %+v", inputs)
			}
		})
	}
}

func TestReconcileWithoutFilterOmitsInputs(t *testing.T) {
	dir, configPath := writeRowFilterWorkspace(t, "")
	out := filepath.Join(dir, "result.json")
	root := newRootCmd("test", "test")
	root.SetArgs([]string{"reconcile", "--config", configPath, "--format", "json", "--out", out})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out) // #nosec G304 -- t.TempDir test file.
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"inputs"`) {
		t.Fatalf("unfiltered run should not report inputs:\n%s", data)
	}
}

func TestCheckSourceReportsMissingFilterColumn(t *testing.T) {
	dir, configPath := writeRowFilterWorkspace(t, "      filter:\n        - column: Compte\n          equals: 512000")
	root := newRootCmd("test", "test")
	root.SetArgs([]string{"config", "check-source", "--config", configPath, "--source", "ledger", "--file", filepath.Join(dir, "ledger.csv")})
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	root.SetOut(&stderr)
	if err := root.Execute(); err == nil {
		t.Fatal("expected check-source to fail")
	}
	if !strings.Contains(stderr.String(), `filter column "Compte" not found`) {
		t.Fatalf("output missing filter column message:\n%s", stderr.String())
	}
}
