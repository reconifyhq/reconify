package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

// writeFrenchExports writes a bank statement and a general ledger the way
// French accounting tools export them: delimited by delim, dates as
// DD/MM/YYYY, and amounts with a decimal comma and a space thousands
// separator, written bare (never quoted).
func writeFrenchExports(t *testing.T, dir, ext, delim string) (bank, ledger string) {
	t.Helper()
	var b, l strings.Builder
	b.WriteString(strings.Join([]string{"Date opération", "Libellé", "Montant", "Référence"}, delim) + "\n")
	l.WriteString(strings.Join([]string{"Date", "Journal", "Pièce", "Compte", "Libellé", "Montant"}, delim) + "\n")
	for i := 0; i < 120; i++ {
		date := fmt.Sprintf("%02d/11/2024", i%28+1)
		minor := 100_000 + i*7_919
		amount := fmt.Sprintf("-%d %03d,%02d", minor/100_000, minor/100%1000, minor%100)
		ref := fmt.Sprintf("VIR2411%04d", i)
		b.WriteString(strings.Join([]string{date, fmt.Sprintf("VIR SEPA %d", i), amount, ref}, delim) + "\n")
		l.WriteString(strings.Join([]string{date, "BQ", ref, "512000", fmt.Sprintf("Facture %d", i), amount}, delim) + "\n")
	}
	bank, ledger = filepath.Join(dir, "banque"+ext), filepath.Join(dir, "grand_livre"+ext)
	for path, data := range map[string]string{bank: b.String(), ledger: l.String()} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return bank, ledger
}

// TestDelimitedInputsInspectInferReconcile is the issue #156 workflow: a
// semicolon-separated export with decimal commas, and a .tsv export, are
// inspected, inferred, and reconciled without being rewritten or renamed,
// and the proposed config runs as is on every backend.
func TestDelimitedInputsInspectInferReconcile(t *testing.T) {
	tests := []struct {
		name, ext, delim string
		wantProfile      string // the profile's delimiter
		wantYAML         string // the proposal's parser.delimiter line, if any
	}{
		{name: "semicolon csv", ext: ".csv", delim: ";", wantProfile: ";", wantYAML: "delimiter: ;"},
		{name: "tsv", ext: ".tsv", delim: "\t", wantProfile: "\t"},
		{name: "tab txt", ext: ".txt", delim: "\t", wantProfile: "\t", wantYAML: `delimiter: "\t"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			bank, ledger := writeFrenchExports(t, dir, tt.ext, tt.delim)

			var stdout bytes.Buffer
			inspect := newRootCmd("test", "test")
			inspect.SetOut(&stdout)
			inspect.SetArgs([]string{"inspect", bank})
			if err := inspect.Execute(); err != nil {
				t.Fatalf("inspect: %v", err)
			}
			var profile schemas.Profile
			if err := json.Unmarshal(stdout.Bytes(), &profile); err != nil {
				t.Fatal(err)
			}
			if profile.Format != "csv" || profile.Delimiter != tt.wantProfile || len(profile.Columns) != 4 {
				t.Fatalf("profile format %q delimiter %q with %d columns", profile.Format, profile.Delimiter, len(profile.Columns))
			}
			for _, col := range profile.Columns {
				if col.Name == "Montant" && (col.AmountFormat == nil || col.AmountFormat.Decimal != "," || col.AmountFormat.Thousands != " ") {
					t.Fatalf("Montant amount format = %+v, want decimal \",\" and thousands \" \"", col.AmountFormat)
				}
			}

			configPath := filepath.Join(dir, "reconify.yaml")
			stdout.Reset()
			infer := newRootCmd("test", "test")
			infer.SetOut(&stdout)
			infer.SetArgs([]string{"config", "infer", bank, ledger, "--out", configPath})
			if err := infer.Execute(); err != nil {
				t.Fatalf("infer: %v\n%s", err, stdout.String())
			}
			data, err := os.ReadFile(configPath) // #nosec G304 -- test path is created above.
			if err != nil {
				t.Fatal(err)
			}
			yaml := string(data)
			if tt.wantYAML != "" && strings.Count(yaml, tt.wantYAML) != 2 {
				t.Fatalf("proposal does not set %q on both sources:\n%s", tt.wantYAML, yaml)
			}
			if tt.wantYAML == "" && strings.Contains(yaml, "delimiter") {
				t.Fatalf("proposal sets a delimiter the extension implies:\n%s", yaml)
			}

			summaries := map[string]string{}
			for _, backend := range []string{"memory", "partitioned"} {
				path := configPath
				if backend != "memory" {
					path = filepath.Join(dir, backend+".yaml")
					if err := os.WriteFile(path, []byte(yaml+"index:\n  backend: "+backend+"\n"), 0o600); err != nil { // #nosec G703 -- path is under t.TempDir.
						t.Fatal(err)
					}
				}
				resultPath := filepath.Join(dir, backend+"-result.json")
				reconcile := newRootCmd("test", "test")
				reconcile.SetArgs([]string{"reconcile", "--config", path, "--format", "json", "--out", resultPath})
				if err := reconcile.Execute(); err != nil {
					t.Fatalf("reconcile (%s): %v", backend, err)
				}
				raw, err := os.ReadFile(resultPath) // #nosec G304 -- test path is created above.
				if err != nil {
					t.Fatal(err)
				}
				var result struct {
					Summary map[string]any `json:"summary"`
				}
				if err := json.Unmarshal(raw, &result); err != nil {
					t.Fatal(err)
				}
				if result.Summary["matched"] != float64(120) || result.Summary["unmatched_left"] != float64(0) {
					t.Fatalf("%s summary = %v, want 120 matched and none unmatched", backend, result.Summary)
				}
				delete(result.Summary, "inputs")
				canonical, err := json.Marshal(result.Summary)
				if err != nil {
					t.Fatal(err)
				}
				summaries[backend] = string(canonical)
			}
			if summaries["memory"] != summaries["partitioned"] {
				t.Fatalf("partitioned summary differs from memory:\n memory      %s\n partitioned %s", summaries["memory"], summaries["partitioned"])
			}
		})
	}
}

// TestInspectDelimiterFlag checks that --delimiter overrides detection and
// that an unsupported value is a usage error.
func TestInspectDelimiterFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank.txt")
	if err := os.WriteFile(path, []byte("a;b|c\n1;2|3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for flag, want := range map[string]int{"": 2, "|": 2, ";": 2, ",": 1} {
		var stdout bytes.Buffer
		root := newRootCmd("test", "test")
		root.SetOut(&stdout)
		args := []string{"inspect", path}
		if flag != "" {
			args = append(args, "--delimiter", flag)
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("--delimiter %q: %v", flag, err)
		}
		var profile schemas.Profile
		if err := json.Unmarshal(stdout.Bytes(), &profile); err != nil {
			t.Fatal(err)
		}
		if len(profile.Columns) != want {
			t.Fatalf("--delimiter %q: %d columns, want %d", flag, len(profile.Columns), want)
		}
	}
	root := newRootCmd("test", "test")
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"inspect", path, "--delimiter", ":"})
	if err := root.Execute(); err == nil || ExitCode(err) != ErrCodeUsage {
		t.Fatalf("--delimiter \":\": err = %v, want a usage error", err)
	}
}
