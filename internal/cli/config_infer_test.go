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

// writeInferInputAt writes the same fixture as writeInferInput at dir/name.
func writeInferInputAt(t *testing.T, dir, name string) {
	t.Helper()
	data, err := os.ReadFile(writeInferInput(t, "reference")) // #nosec G304 -- fixture path from t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil { // #nosec G703 -- test-controlled path.
		t.Fatal(err)
	}
}

func inferProposedYAML(t *testing.T, args ...string) string {
	t.Helper()
	root := newRootCmd("test", "test")
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetArgs(append([]string{"config", "infer"}, args...))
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
	return proposal.ProposedYAML
}

func TestConfigInferKeepsRelativeFilePatterns(t *testing.T) {
	dir := t.TempDir()
	writeInferInputAt(t, dir, "a.csv")
	writeInferInputAt(t, dir, "b.csv")
	t.Chdir(dir)

	yaml := inferProposedYAML(t, "--left", "a.csv", "--right", "b.csv")
	for _, want := range []string{"file_pattern: a.csv", "file_pattern: b.csv"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("proposed YAML lacks %q:\n%s", want, yaml)
		}
	}
	if strings.Contains(yaml, dir) {
		t.Fatalf("proposed YAML leaks the working directory:\n%s", yaml)
	}
}

func TestConfigInferOutWritesPatternsRelativeToOutputDir(t *testing.T) {
	dir := t.TempDir()
	writeInferInputAt(t, dir, "a.csv")
	writeInferInputAt(t, dir, "b.csv")
	other := t.TempDir()
	t.Chdir(other)

	// Absolute inputs, config written beside them: patterns become bare names.
	yaml := inferProposedYAML(t, filepath.Join(dir, "a.csv"), filepath.Join(dir, "b.csv"), "--out", filepath.Join(dir, "reconify.yaml"))
	data, err := os.ReadFile(filepath.Join(dir, "reconify.yaml")) // #nosec G304 -- test path.
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != yaml {
		t.Fatal("written YAML differs from proposal")
	}
	for _, want := range []string{"file_pattern: a.csv", "file_pattern: b.csv"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("proposed YAML lacks %q:\n%s", want, yaml)
		}
	}

	// The saved config keeps working after its directory is moved.
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd("test", "test")
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"reconcile", "--config", filepath.Join(moved, "reconify.yaml"), "--format", "ndjson", "--out", filepath.Join(t.TempDir(), "result.ndjson")})
	if err := root.Execute(); err != nil {
		t.Fatalf("reconcile after move: %v", err)
	}
}

func TestPortableFilePatternKeepsPathsOutsideConfigDir(t *testing.T) {
	base := t.TempDir()
	cfgDir := filepath.Join(base, "cfg")
	tests := []struct {
		name, file, want string
	}{
		{"inside", filepath.Join(cfgDir, "data", "a.csv"), "data/a.csv"},
		// reconcile rejects a relative file_pattern that leaves the config
		// directory, and re-reads a relative one against the config directory
		// rather than the working directory, so these become absolute.
		{"sibling absolute", filepath.Join(base, "a.csv"), filepath.ToSlash(filepath.Join(base, "a.csv"))},
		{"outside relative", "../a.csv", filepath.ToSlash(filepath.Join(filepath.Dir(base), "a.csv"))},
		{"relative to cwd, outside config dir", "data/a.csv", filepath.ToSlash(filepath.Join(base, "data", "a.csv"))},
	}
	t.Chdir(base)
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := portableFilePattern(cfgDir, tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("portableFilePattern = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConfigInferOutDifferentDirResolvesRelativeInputs(t *testing.T) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeInferInputAt(t, filepath.Join(work, "data"), "a.csv")
	writeInferInputAt(t, filepath.Join(work, "data"), "b.csv")
	if err := os.MkdirAll(filepath.Join(work, "cfg"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	inferProposedYAML(t, "--left", "data/a.csv", "--right", "data/b.csv", "--out", "cfg/reconify.yaml")

	root := newRootCmd("test", "test")
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"reconcile", "--config", "cfg/reconify.yaml", "--format", "ndjson", "--out", filepath.Join(t.TempDir(), "result.ndjson")})
	if err := root.Execute(); err != nil {
		t.Fatalf("reconcile with config in another directory: %v", err)
	}
}
