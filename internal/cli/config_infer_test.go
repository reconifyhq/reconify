package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

func writeInferInput(t *testing.T, refColumn string) string {
	t.Helper()
	return writeInferInputWithRefs(t, refColumn, "REF-")
}

// writeInferInputWithRefs prefixes reference values with refPrefix. Two files
// with different prefixes share no reference values, so an unknown header
// gets no cross-file evidence and inference stays ambiguous.
func writeInferInputWithRefs(t *testing.T, refColumn, refPrefix string) string {
	t.Helper()
	var rows strings.Builder
	rows.WriteString("date,amount," + refColumn + "\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&rows, "2024-01-%02d,%d.00,%s%03d\n", i%28+1, i+1, refPrefix, i)
	}
	path := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(path, []byte(rows.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigInferWritesReadyConfig(t *testing.T) {
	left, right := writeInferInput(t, "reference"), writeInferInput(t, "reference")
	outPath := filepath.Join(t.TempDir(), "inferred.yaml")
	root := newRootCmd("test", "test")
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetArgs([]string{"config", "infer", "--left", left, "--right", right, "--out", outPath})
	if err := root.Execute(); err != nil {
		t.Fatalf("infer: %v", err)
	}
	var proposal schemas.ConfigProposal
	if err := json.Unmarshal(stdout.Bytes(), &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.Status != "ready" {
		t.Fatalf("status = %q, reasons: %v", proposal.Status, proposal.Reasons)
	}
	data, err := os.ReadFile(outPath) // #nosec G304 -- test path is created above.
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != proposal.ProposedYAML {
		t.Fatal("written YAML differs from proposal")
	}
}

func TestConfigInferDoesNotWriteAmbiguousProposal(t *testing.T) {
	left, right := writeInferInputWithRefs(t, "external_key", "REF-"), writeInferInputWithRefs(t, "external_key", "OTHER-")
	outPath := filepath.Join(t.TempDir(), "inferred.yaml")
	root := newRootCmd("test", "test")
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetArgs([]string{"config", "infer", "--left", left, "--right", right, "--out", outPath})
	err := root.Execute()
	if err == nil || ExitCode(err) != ErrCodeConfig {
		t.Fatalf("expected config error, got %v", err)
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("ambiguous inference wrote output: %v", statErr)
	}
	var proposal schemas.ConfigProposal
	if err := json.Unmarshal(stdout.Bytes(), &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.Status != "needs_input" {
		t.Fatalf("status = %q", proposal.Status)
	}
}

func TestConfigInferMissingFileUsesUnreadableDiagnostic(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.csv")
	right := writeInferInput(t, "reference")
	root := newRootCmd("test", "test")
	root.SetArgs([]string{"config", "infer", "--left", missing, "--right", right})
	err := root.Execute()
	if err == nil {
		t.Fatal("expected missing input error")
	}
	var cliErr *Error
	if !errors.As(err, &cliErr) {
		t.Fatalf("error type = %T, want *Error", err)
	}
	if cliErr.Diagnostic.Code != diagnosticCodeInputUnreadable {
		t.Fatalf("diagnostic code = %q, want %q", cliErr.Diagnostic.Code, diagnosticCodeInputUnreadable)
	}
}

// TestConfigInferOutWritesPortablePatterns covers #160: with --out, each
// file_pattern is relative to the config's directory, so the saved config
// still runs after the whole directory is moved.
func TestConfigInferOutWritesPortablePatterns(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	inputs := filepath.Join(workspace, "inputs")
	if err := os.MkdirAll(inputs, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bank.csv", "ledger.csv"} {
		data, err := os.ReadFile(writeInferInput(t, "reference")) // #nosec G304 -- test path is created above.
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(inputs, name), data, 0o600); err != nil { // #nosec G703 -- test temp dir.
			t.Fatal(err)
		}
	}
	outPath := filepath.Join(workspace, "reconify.yaml")
	root1 := newRootCmd("test", "test")
	var stdout bytes.Buffer
	root1.SetOut(&stdout)
	root1.SetArgs([]string{"config", "infer", "--left", filepath.Join(inputs, "bank.csv"), "--right", filepath.Join(inputs, "ledger.csv"), "--out", outPath})
	if err := root1.Execute(); err != nil {
		t.Fatalf("infer: %v", err)
	}
	data, err := os.ReadFile(outPath) // #nosec G304 -- test path is created above.
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "file_pattern: inputs/bank.csv") || !strings.Contains(string(data), "file_pattern: inputs/ledger.csv") || strings.Contains(string(data), root) {
		t.Fatalf("file_pattern is not relative to the config directory:\n%s", data)
	}

	moved := filepath.Join(root, "moved")
	if err := os.Rename(workspace, moved); err != nil {
		t.Fatal(err)
	}
	resultPath := filepath.Join(root, "result.json")
	reconcile := newRootCmd("test", "test")
	reconcile.SetArgs([]string{"reconcile", "--config", filepath.Join(moved, "reconify.yaml"), "--format", "json", "--out", resultPath})
	if err := reconcile.Execute(); err != nil {
		t.Fatalf("reconcile after move: %v", err)
	}
	var result struct {
		Summary struct {
			Matched int `json:"matched"`
		} `json:"summary"`
	}
	raw, err := os.ReadFile(resultPath) // #nosec G304 -- test path is created above.
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Summary.Matched != 100 {
		t.Fatalf("matched = %d after move, want 100", result.Summary.Matched)
	}
}
