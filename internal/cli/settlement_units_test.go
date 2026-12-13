package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestReconcileSettlementUnits runs issue #38's workflow through the CLI: a
// ledger and a bank export that share a batch column but no reference.
// Grouping by settlement_key reconciles each batch as one unit, and because
// settlement_col is not the duplicate key, rows in a batch are not flagged as
// duplicates under the default duplicate_policy.
func TestReconcileSettlementUnits(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger.csv")
	bank := filepath.Join(dir, "bank.csv")
	configPath := filepath.Join(dir, "reconify.yaml")
	resultPath := filepath.Join(dir, "result.json")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(ledger, "date,amount,invoice,batch\n"+
		"2026-02-02,120.00,INV-1,RUN-7\n2026-02-02,80.00,INV-2,RUN-7\n"+
		"2026-02-03,50.00,INV-3,RUN-8\n2026-02-03,25.00,INV-4,RUN-8\n")
	write(bank, "value_date,amount,bank_ref,payout\n"+
		"2026-02-03,200.00,BNK-1,RUN-7\n"+
		"2026-02-04,75.00,BNK-2,RUN-8\n")
	write(configPath, `version: 1
sources:
  ledger:
    file_pattern: `+ledger+`
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, multiplier: 100, ref_col: invoice, settlement_col: batch}
  bank:
    file_pattern: `+bank+`
    parser: {type: csv, date_col: value_date, date_layout: "2006-01-02", amount_col: amount, multiplier: 100, ref_col: bank_ref, settlement_col: payout}
pairs:
  ledger_vs_bank:
    left: ledger
    right: bank
    date_window: 2d
    passes:
      - type: many_to_many
        group_by: settlement_key
`)

	root := newRootCmd("test", "test")
	root.SetArgs([]string{"reconcile", "--config", configPath, "--pair", "ledger_vs_bank", "--format", "json", "--out", resultPath})
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	if err := root.Execute(); err != nil {
		t.Fatalf("reconcile failed: %v\n%s", err, stderr.String())
	}
	raw, err := os.ReadFile(resultPath) // #nosec G304 -- t.TempDir test file.
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Summary struct {
			ManyToManyMatched int `json:"many_to_many_matched_count"`
			UnmatchedLeft     int `json:"unmatched_left"`
			UnmatchedRight    int `json:"unmatched_right"`
		} `json:"summary"`
		ManyToManyMatched []struct {
			Lefts []struct {
				SettlementKey string `json:"settlement_key"`
			} `json:"lefts"`
		} `json:"many_to_many_matched"`
		Duplicates []json.RawMessage `json:"duplicates"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode result: %v\n%s", err, raw)
	}
	if result.Summary.ManyToManyMatched != 2 || result.Summary.UnmatchedLeft != 0 || result.Summary.UnmatchedRight != 0 {
		t.Fatalf("summary=%+v, want both batches matched and nothing unmatched\n%s", result.Summary, raw)
	}
	if got := result.ManyToManyMatched[0].Lefts[0].SettlementKey; got == "" {
		t.Fatalf("lefts[0].settlement_key is empty; result rows should carry the settlement key\n%s", raw)
	}
	if len(result.Duplicates) != 0 {
		t.Fatalf("duplicates=%d, want 0: rows sharing a batch are one settlement unit, not duplicates\n%s", len(result.Duplicates), raw)
	}
}
