package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// resultLocations returns "file:row" for every transaction anywhere in a
// JSON result, keyed by transaction ID.
func resultLocations(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- t.TempDir test file.
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	locations := map[string]string{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if id, ok := x["id"].(string); ok {
				if loc, ok := x["location"].(map[string]any); ok {
					locations[id] = fmt.Sprintf("%v:%v", loc["file"], loc["row"])
				}
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(doc)
	return locations
}

func TestReconcileReportsLocationAsConfigured(t *testing.T) {
	for _, backend := range []string{"memory", "disk", "partitioned"} {
		t.Run(backend, func(t *testing.T) {
			dir, configPath := writeRowFilterWorkspace(t, "")
			if err := os.Mkdir(filepath.Join(dir, "data"), 0o750); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"ledger.csv", "bank.csv"} {
				if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, "data", name)); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := os.ReadFile(configPath) // #nosec G304 -- t.TempDir test file.
			if err != nil {
				t.Fatal(err)
			}
			text := strings.Replace(string(cfg), "version: 1\n", "version: 1\nindex:\n  backend: "+backend+"\n", 1)
			text = strings.ReplaceAll(text, "file_pattern: ledger.csv", "file_pattern: data/ledger.*")
			text = strings.ReplaceAll(text, "file_pattern: bank.csv", "file_pattern: data/bank.csv")
			if err := os.WriteFile(configPath, []byte(text), 0o600); err != nil { // #nosec G703 -- configPath is under t.TempDir().
				t.Fatal(err)
			}

			out := filepath.Join(dir, "result.json")
			root := newRootCmd("test", "test")
			root.SetArgs([]string{"reconcile", "--config", configPath, "--format", "json", "--out", out})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			got := resultLocations(t, out)
			want := map[string]string{
				"ledger-1": "data/ledger.csv:2", "ledger-3": "data/ledger.csv:4", "ledger-5": "data/ledger.csv:6",
				"bank-1": "data/bank.csv:2", "bank-2": "data/bank.csv:3", "bank-3": "data/bank.csv:4",
			}
			for id, loc := range want {
				if got[id] != loc {
					t.Errorf("%s location = %q, want %q (all: %v)", id, got[id], loc, got)
				}
			}

			// An explicit --left-file is reported exactly as passed.
			explicit := filepath.Join(dir, "data", "ledger.csv")
			root = newRootCmd("test", "test")
			root.SetArgs([]string{"reconcile", "--config", configPath, "--format", "json", "--out", out, "--left-file", explicit})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := resultLocations(t, out)["ledger-1"]; got != explicit+":2" {
				t.Fatalf("explicit left location = %q, want %q", got, explicit+":2")
			}
		})
	}
}
