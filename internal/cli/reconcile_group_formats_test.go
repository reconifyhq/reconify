package cli

import (
	"encoding/csv"
	"path/filepath"
	"strings"
	"testing"
)

// writeGroupWorkspace writes an invoice ledger and a bank file whose rows only
// reconcile through a grouped pass. pass is the YAML for the pair's single pass.
func writeGroupWorkspace(t *testing.T, ledger, bank, pass string) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "ledger.csv"), ledger)
	writeTestFile(t, filepath.Join(dir, "bank.csv"), bank)
	configPath := filepath.Join(dir, "reconify.yaml")
	writeTestFile(t, configPath, `version: 1
sources:
  ledger:
    file_pattern: ledger.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100}
  bank:
    file_pattern: bank.csv
    parser: {type: csv, date_col: date, date_layout: "2006-01-02", amount_col: amount, ref_col: ref, multiplier: 100, group_col: id}
pairs:
  group:
    left: ledger
    right: bank
    date_window: 0d
    passes:
      - `+pass+`
`)
	return configPath
}

func csvEvents(t *testing.T, out string) []map[string]string {
	t.Helper()
	records, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var events []map[string]string
	for _, rec := range records[1:] {
		row := map[string]string{}
		for i, name := range records[0] {
			row[name] = rec[i]
		}
		events = append(events, row)
	}
	return events
}

func TestReconcileCSVEmitsOneToManyEventsWithoutWarning(t *testing.T) {
	configPath := writeGroupWorkspace(t,
		"date,ref,amount\n2026-11-01,INV-1,100.00\n2026-11-01,INV-2,50.00\n",
		"date,ref,amount,id\n2026-11-01,INV-1,60.00,p1\n2026-11-01,INV-1,40.00,p2\n2026-11-01,INV-2,45.00,p3\n2026-11-01,INV-2,0.50,p4\n",
		"{type: one_to_many}")
	dir := filepath.Dir(configPath)

	out, stderr := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "group", "--format", "csv")
	if strings.Contains(stderr, "does not support") || strings.Contains(stderr, "unsupported") {
		t.Fatalf("stderr = %q, want no unsupported-format warning", stderr)
	}
	events := csvEvents(t, out)
	byType := map[string]map[string]string{}
	for _, e := range events {
		byType[e["type"]] = e
	}
	match := byType["grouped_match"]
	if match == nil || match["group_key"] != "INV-1" || match["left_ids"] == "" || match["right_count"] != "2" ||
		match["right_total_minor"] != "10000" || match["left_total_minor"] != "10000" {
		t.Fatalf("grouped_match row = %v\n%s", match, out)
	}
	if ids := strings.Split(match["right_ids"], ";"); len(ids) != 2 {
		t.Errorf("right_ids = %q, want two ';'-joined IDs", match["right_ids"])
	}
	diff := byType["grouped_amount_diff"]
	if diff == nil || diff["diff_minor"] != "450" || diff["group_key"] != "INV-2" || diff["right_count"] != "2" {
		t.Fatalf("grouped_amount_diff row = %v\n%s", diff, out)
	}
	if byType["summary"] == nil {
		t.Fatalf("summary row missing\n%s", out)
	}

	// exceptions_only keeps the diff and drops the clean group, as ndjson does.
	out, _ = reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "group", "--format", "csv", "--result-mode", "exceptions_only")
	for _, e := range csvEvents(t, out) {
		if e["type"] == "grouped_match" {
			t.Errorf("exceptions_only still emitted grouped_match\n%s", out)
		}
	}
	if !strings.Contains(out, "grouped_amount_diff") {
		t.Errorf("exceptions_only dropped grouped_amount_diff\n%s", out)
	}
}

func TestReconcileTableEmitsSubsetSumEventsWithoutWarning(t *testing.T) {
	configPath := writeGroupWorkspace(t,
		"date,ref,amount\n2026-11-01,PAYOUT-1,100.00\n",
		"date,ref,amount,id\n2026-11-01,a,60.00,b1\n2026-11-01,b,40.00,b2\n2026-11-01,c,7.00,b3\n",
		"{type: reference_one_to_one}\n      - {type: subset_sum}")
	dir := filepath.Dir(configPath)

	out, stderr := reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "group", "--format", "table")
	if strings.Contains(stderr, "does not support") || strings.Contains(stderr, "unsupported") {
		t.Fatalf("stderr = %q, want no unsupported-format warning", stderr)
	}
	var row string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "subset_sum_match") {
			row = strings.Join(strings.Fields(line), " ")
		}
	}
	if !strings.Contains(row, "2 rights") || !strings.Contains(row, "100.00") && !strings.Contains(row, "10000") {
		t.Fatalf("subset_sum_match row = %q\n%s", row, out)
	}
	if !strings.Contains(row, "rights=") {
		t.Errorf("subset_sum_match row %q does not list right IDs", row)
	}

	// The same config in csv also emits the event and stays quiet.
	out, stderr = reconcileWithStderr(t, dir, "--config", configPath, "reconcile", "--pair", "group", "--format", "csv")
	if strings.Contains(stderr, "does not support") {
		t.Fatalf("csv stderr = %q", stderr)
	}
	if !strings.Contains(out, "subset_sum_match,") {
		t.Fatalf("csv output has no subset_sum_match row\n%s", out)
	}
}
