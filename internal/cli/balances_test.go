package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/schemas"
)

// writeBalanceWorkspace writes a bank statement with a running balance, a
// ledger with stated balances, and a PSP export without any, reconciled as
// bank against ledger and psp. bankRows replaces the statement's rows.
func writeBalanceWorkspace(t *testing.T, ledgerClosing string, bankRows ...string) (dir, configPath string) {
	t.Helper()
	dir = t.TempDir()
	if len(bankRows) == 0 {
		bankRows = []string{
			"2026-11-01,A1,100.00,1100.00",
			"2026-11-02,A2,-30.50,1069.50",
			"2026-11-03,A3,200.00,1269.50",
		}
	}
	writeTestFile(t, filepath.Join(dir, "bank.csv"), "Date,Ref,Amount,Balance\n"+strings.Join(bankRows, "\n")+"\n")
	writeTestFile(t, filepath.Join(dir, "ledger.csv"), "date,ref,amount\n2026-11-01,A1,100.00\n2026-11-02,A2,-30.50\n")
	writeTestFile(t, filepath.Join(dir, "psp.csv"), "date,ref,amount\n2026-11-03,A3,200.00\n")
	configPath = filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: Date, date_layout: "2006-01-02", amount_col: Amount, ref_col: Ref, multiplier: 100, balance: {running_col: Balance}}
  ledger:
    file_pattern: ledger.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100, balance: {opening_minor: 0, closing_minor: `+ledgerClosing+`}}
  psp:
    file_pattern: psp.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
  psp_copy:
    file_pattern: psp.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
pairs:
  multi: {left: bank, rights: [ledger, psp], date_window: 0d}
  plain: {left: psp, right: psp_copy, date_window: 0d}
`)
	return dir, configPath
}

// reconcileWithStderr runs reconcile with --out under dir and returns the
// written result and what the run printed on stderr, where reconcile writes
// warnings directly.
func reconcileWithStderr(t *testing.T, dir string, args ...string) (result, stderr string) {
	t.Helper()
	outPath := filepath.Join(dir, "out.txt")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = w
	_, _, runErr := runCLI(t, append(args, "--out", outPath)...)
	os.Stderr = origStderr
	_ = w.Close()
	var errOut bytes.Buffer
	_, _ = errOut.ReadFrom(r)
	_ = r.Close()
	if runErr != nil {
		t.Fatalf("reconcile %v: %v\n%s", args, runErr, errOut.String())
	}
	data, err := os.ReadFile(outPath) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	return string(data), errOut.String()
}

func TestReconcileReportsBalancesInJSON(t *testing.T) {
	dir, configPath := writeBalanceWorkspace(t, "6950")
	data, stderr := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "multi")
	if strings.Contains(stderr, "balance") {
		t.Fatalf("stderr = %q, want no balance warning when every balance agrees", stderr)
	}
	var result engine.Result
	if err := json.Unmarshal([]byte(data), &result); err != nil {
		t.Fatal(err)
	}
	balances := result.Summary.Balances
	if len(balances) != 2 || balances[0].Source != "bank" || balances[1].Source != "ledger" {
		t.Fatalf("balances = %+v, want bank then ledger, and none for psp", balances)
	}
	bank := balances[0]
	if *bank.OpeningMinor != 100000 || bank.MovementMinor != 26950 || *bank.ClosingMinor != 126950 ||
		*bank.DifferenceMinor != 0 || bank.Status != "match" || bank.OpeningFrom != "running_balance" || bank.RunningOrder != "oldest_first" {
		t.Fatalf("bank balance = %+v", bank)
	}
	ledger := balances[1]
	if *ledger.OpeningMinor != 0 || ledger.MovementMinor != 6950 || *ledger.ClosingMinor != 6950 || ledger.Status != "match" || ledger.OpeningFrom != "config" {
		t.Fatalf("ledger balance = %+v", ledger)
	}

	// Each counterpart's summary carries the left source's balance and its
	// own; psp has none of its own.
	if got := result.BySource["ledger"].Balances; len(got) != 2 || got[0].Source != "bank" || got[1].Source != "ledger" {
		t.Fatalf("by_source.ledger balances = %+v", got)
	}
	if got := result.BySource["psp"].Balances; len(got) != 1 || got[0].Source != "bank" {
		t.Fatalf("by_source.psp balances = %+v", got)
	}
}

func TestReconcileReportsBalanceMismatchInNDJSONAndExplain(t *testing.T) {
	// A2 is missing from the bank export: its balances no longer add up.
	dir, configPath := writeBalanceWorkspace(t, "7000",
		"2026-11-01,A1,100.00,1100.00",
		"2026-11-03,A3,200.00,1269.50",
	)
	stdout, stderr := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "multi", "--format", "ndjson")
	for _, want := range []string{
		`warning: source "bank": closing balance 126950 (running_balance) differs from opening 100000 + movement 30000 of 2 rows = 130000 by -3050 minor units`,
		`warning: source "ledger": closing balance 7000 (config) differs from opening 0 + movement 6950 of 2 rows = 6950 by 50 minor units`,
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	var summary engine.Summary
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		var event struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "summary" {
			if err := json.Unmarshal(event.Data, &summary); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(summary.Balances) != 2 || summary.Balances[0].Status != "diff" || *summary.Balances[0].DifferenceMinor != -3050 ||
		summary.Balances[1].Status != "diff" || *summary.Balances[1].DifferenceMinor != 50 {
		t.Fatalf("summary balances = %+v", summary.Balances)
	}

	resultPath := filepath.Join(dir, "result.json")
	if _, stderr, err := runCLI(t, "--config", configPath, "reconcile", "--pair", "multi", "--out", resultPath); err != nil {
		t.Fatalf("reconcile: %v\n%s", err, stderr)
	}
	stdout, stderr, err := runCLI(t, "explain", resultPath)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, stderr)
	}
	var explanation schemas.Explanation
	if err := json.Unmarshal([]byte(stdout), &explanation); err != nil {
		t.Fatalf("decode explanation: %v\n%s", err, stdout)
	}
	for _, finding := range explanation.Findings {
		if finding.Category == "balance_mismatch" && finding.Count == 2 {
			return
		}
	}
	t.Fatalf("findings = %+v, want balance_mismatch with count 2", explanation.Findings)
}

func TestReconcileOmitsBalancesWhenNotConfigured(t *testing.T) {
	dir, configPath := writeBalanceWorkspace(t, "6950")
	for _, format := range []string{"json", "ndjson"} {
		stdout, _ := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "plain", "--format", format)
		if strings.Contains(stdout, `"balances"`) {
			t.Fatalf("%s output has balances without parser.balance:\n%s", format, stdout)
		}
	}
}

func TestReconcileTableSummaryNotesBalances(t *testing.T) {
	dir, configPath := writeBalanceWorkspace(t, "7000")
	stdout, _ := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "multi", "--format", "table")
	if !strings.Contains(stdout, "balances=bank:match,ledger:diff(50)") {
		t.Fatalf("table = %s, want a balances note", stdout)
	}
}

func TestReconcileCSVReportsBalanceEvents(t *testing.T) {
	dir, configPath := writeBalanceWorkspace(t, "7000")
	out, _ := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "multi", "--format", "csv")
	var balances []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(line, "balance,") {
			cells := strings.Split(line, ",")
			balances = append(balances, cells[15]+":"+strings.Join(cells[len(cells)-7:], "/"))
		}
	}
	want := []string{"bank:100000/26950/126950/126950/0/match/", "ledger:0/6950/7000/6950/50/diff/"}
	if strings.Join(balances, " ") != strings.Join(want, " ") {
		t.Fatalf("balance events = %v, want %v\n%s", balances, want, out)
	}
}
