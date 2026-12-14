package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/engine"
)

func TestReconcileMissingReference(t *testing.T) {
	const configYAML = `version: 1
index:
  backend: BACKEND
sources:
  bank:
    file_pattern: bank.csv
    parser:
      date_col: Date
      date_layout: "2006-01-02"
      amount_col: Amount
      multiplier: 1
      ref_col: Description
      ref_pattern: '(\d{6})$'
      name_col: Description
  ledger:
    file_pattern: ledger.csv
    parser:
      date_col: Date
      date_layout: "2006-01-02"
      amount_col: Amount
      multiplier: 1
      ref_col: Voucher
      name_col: Name
pairs:
  pair:
    left: bank
    right: ledger
    date_window: 1d
    amount_tolerance_minor: 1
    passes: PASSES
`
	const bank = "Date,Amount,Description\n2026-12-01,900,BACS STOCK EXCHA 350096\n" +
		"2026-12-02,200,DESIGN CO\n2026-12-06,300,OFFICE SHOP\n"
	const ledger = "Date,Amount,Voucher,Name\n2026-12-01,300,350096,STOCK EXCHANGE\n" +
		"2026-12-01,600,350096,STOCK EXCHANGE\n2026-12-03,201,350097,DESIGN CO\n" +
		"2026-12-06,300,350099,OFFICE SUPPLY\n2026-12-07,300,350100,OFFICE SUPPLY\n"

	for _, tc := range []struct {
		backend, passes string
		wantGrouped     int
	}{
		{"memory", "[{type: subset_sum, group_by: reference}, {type: amount_date_one_to_one}]", 1},
		{"disk", "[{type: subset_sum, group_by: reference}, {type: amount_date_one_to_one}]", 1},
		{"memory", "[{type: one_to_many}, {type: amount_date_one_to_one}]", 1},
	} {
		t.Run(tc.backend+tc.passes, func(t *testing.T) {
			dir := t.TempDir()
			writeMatchingFixture(t, dir, "bank.csv", bank)
			writeMatchingFixture(t, dir, "ledger.csv", ledger)
			yaml := strings.NewReplacer("BACKEND", tc.backend, "PASSES", tc.passes).Replace(configYAML)
			result, err := reconcileMatchingFixture(t, dir, yaml, "--fail-if-exceptions")
			var cliErr *Error
			if !errors.As(err, &cliErr) || cliErr.Code != ErrCodeExceptions {
				t.Fatalf("expected an exception exit for ambiguity, got %v", err)
			}
			if grouped := len(result.GroupedMatched) + len(result.SubsetSumMatched); grouped != tc.wantGrouped {
				t.Fatalf("grouped matches = %d, want %d", grouped, tc.wantGrouped)
			}
			if len(result.Matched) != 1 || result.Matched[0].Left.Reference != "" ||
				result.Matched[0].Match.Pass != "amount_date_one_to_one" || result.Matched[0].Match.PassIndex != 1 ||
				result.Matched[0].Match.DateDeltaDays != 1 || result.Matched[0].Match.AmountDeltaMinor != -1 {
				t.Fatalf("unexpected one-to-one matches: %+v", result.Matched)
			}
			if len(result.AmbiguousGroups) != 1 || result.AmbiguousGroups[0].Reason != "multiple_amount_date_candidates" ||
				len(result.AmbiguousGroups[0].LeftRows) != 1 || len(result.AmbiguousGroups[0].Rights) != 2 {
				t.Fatalf("unexpected ambiguity: %+v", result.AmbiguousGroups)
			}
			if s := result.Summary; s.UnmatchedLeft != 0 || s.UnmatchedRight != 0 || s.AmbiguousGroupCount != 1 ||
				s.AmbiguousAmountLeft != 300 || s.AmbiguousAmountRight != 600 || s.TotalDiscrepancy != 900 {
				t.Fatalf("unexpected summary: %+v", s)
			}
		})
	}

	t.Run("name matching without a reference mapping", func(t *testing.T) {
		dir := t.TempDir()
		writeMatchingFixture(t, dir, "bank.csv", "Date,Amount,Description\n2026-12-01,100,DESIGN CO\n")
		writeMatchingFixture(t, dir, "ledger.csv", "Date,Amount,Name\n2026-12-01,100,DESIGN CO\n")
		yaml := strings.NewReplacer("BACKEND", "memory", "PASSES", "[{type: name_tokens_one_to_one}]",
			"      ref_col: Description\n", "", "      ref_pattern: '(\\d{6})$'\n", "", "      ref_col: Voucher\n", "").Replace(configYAML)
		result, err := reconcileMatchingFixture(t, dir, yaml)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matched) != 1 || result.Matched[0].Match.Pass != "name_tokens_one_to_one" ||
			result.Matched[0].Match.PassIndex != 0 {
			t.Fatalf("unexpected name matches: %+v", result.Matched)
		}
	})
}

func writeMatchingFixture(t *testing.T, dir, name, contents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func reconcileMatchingFixture(t *testing.T, dir, yaml string, flags ...string) (engine.Result, error) {
	t.Helper()
	configPath := writeMatchingFixture(t, dir, "reconify.yaml", yaml)
	out := filepath.Join(dir, "result.json")
	cmd := newRootCmd("test", "")
	cmd.SetArgs(append([]string{"reconcile", "--config", configPath, "--format", "json", "--out", out}, flags...))
	err := cmd.Execute()
	raw, readErr := os.ReadFile(out) // #nosec G304 -- t.TempDir test file.
	if readErr != nil {
		t.Fatalf("read result after %v: %v", err, readErr)
	}
	var result engine.Result
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result, err
}
