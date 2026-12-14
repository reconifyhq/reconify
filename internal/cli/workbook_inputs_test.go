package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

// ledgerSheetRows is a general ledger of n rows that matches the bank CSV
// written by writeBankCSV.
func ledgerSheetRows(n int) [][]string {
	rows := [][]string{{"Date", "Pièce", "Libellé", "Montant"}}
	for i := 1; i <= n; i++ {
		rows = append(rows, []string{fmt.Sprintf("2026-01-%02d", i%28+1), fmt.Sprintf("INV-%04d", i), fmt.Sprintf("Client %d", i), fmt.Sprintf("%d.%02d", 100+i, i%100)})
	}
	return rows
}

func writeBankCSV(t *testing.T, dir string, n int) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("Date,Reference,Description,Amount\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "2026-01-%02d,INV-%04d,Payment %d,%d.%02d\n", i%28+1, i, i, 100+i, i%100)
	}
	path := filepath.Join(dir, "bank.csv")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeBook writes sheets in order; each sheet's rows start at row 1.
func writeBook(t *testing.T, path string, names []string, sheets map[string][][]string) {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	for i, name := range names {
		if i == 0 {
			if err := f.SetSheetName("Sheet1", name); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
		for r, row := range sheets[name] {
			for c, v := range row {
				cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if err := f.SetCellValue(name, cell, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
}

func inferProposal(t *testing.T, args ...string) schemas.ConfigProposal {
	t.Helper()
	out, _, err := runCLI(t, append([]string{"config", "infer"}, args...)...)
	var proposal schemas.ConfigProposal
	if jsonErr := json.Unmarshal([]byte(out), &proposal); jsonErr != nil {
		t.Fatalf("config infer: %v, %v\n%s", err, jsonErr, out)
	}
	return proposal
}

// reconcileBothBackends runs configPath on the memory backend and, for CSV
// inputs, the partitioned one, and checks the match count and the physical
// row of the first matched left row.
func reconcileBothBackends(t *testing.T, dir, configPath string, matched, firstRow int) {
	t.Helper()
	data, err := os.ReadFile(configPath) // #nosec G304 -- test path under t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	backends := []string{"memory"}
	if !strings.Contains(string(data), ".xlsx") {
		backends = append(backends, "partitioned")
	}
	for _, backend := range backends {
		path := configPath
		if backend != "memory" {
			path = filepath.Join(dir, backend+".yaml")
			if err := os.WriteFile(path, []byte(string(data)+"index:\n  backend: "+backend+"\n"), 0o600); err != nil { // #nosec G703 -- path is under t.TempDir.
				t.Fatal(err)
			}
		}
		resultPath := filepath.Join(dir, backend+"-result.json")
		if _, _, err := runCLI(t, "reconcile", "--config", path, "--format", "json", "--out", resultPath); err != nil {
			t.Fatalf("reconcile (%s): %v", backend, err)
		}
		out, err := os.ReadFile(resultPath) // #nosec G304 -- test path under t.TempDir.
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Summary map[string]any `json:"summary"`
			Matched []struct {
				Left struct {
					Location struct {
						Row int `json:"row"`
					} `json:"location"`
				} `json:"left"`
			} `json:"matched"`
		}
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatal(err)
		}
		if result.Summary["matched"] != float64(matched) || result.Summary["unmatched_left"] != float64(0) {
			t.Fatalf("%s summary = %v, want %d matched", backend, result.Summary, matched)
		}
		// Partitioned output follows partition order, so take the lowest row.
		lowest := 0
		for _, m := range result.Matched {
			if row := m.Left.Location.Row; lowest == 0 || row < lowest {
				lowest = row
			}
		}
		if lowest != firstRow {
			t.Fatalf("%s: lowest matched left row = %d, want physical row %d", backend, lowest, firstRow)
		}
	}
}

// TestHeaderRowInspectInferReconcile is the issue #171 workflow: exports with
// title lines above the header are inspected, inferred, and reconciled as
// they are, and locations keep physical rows.
func TestHeaderRowInspectInferReconcile(t *testing.T) {
	for _, ext := range []string{".xlsx", ".csv"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			bank := writeBankCSV(t, dir, 120)
			ledger := filepath.Join(dir, "grand_livre"+ext)
			rows := append([][]string{{"ACME SARL - Grand livre"}, {"Exercice 2026"}, {}}, ledgerSheetRows(120)...)
			if ext == ".xlsx" {
				writeBook(t, ledger, []string{"Sheet1"}, map[string][][]string{"Sheet1": rows})
			} else {
				var b strings.Builder
				for _, row := range rows {
					b.WriteString(strings.Join(row, ";") + "\n")
				}
				if err := os.WriteFile(ledger, []byte(b.String()), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			out, _, err := runCLI(t, "inspect", ledger)
			if err != nil {
				t.Fatal(err)
			}
			var profile schemas.Profile
			if err := json.Unmarshal([]byte(out), &profile); err != nil {
				t.Fatal(err)
			}
			if profile.HeaderRow != 4 || len(profile.Columns) != 4 || profile.Columns[0].Name != "Date" {
				t.Fatalf("profile header_row %d columns %v, want 4 and the real header", profile.HeaderRow, profile.Columns)
			}

			configPath := filepath.Join(dir, "reconify.yaml")
			proposal := inferProposal(t, ledger, bank, "--out", configPath)
			if proposal.Status != "ready" || proposal.Sources[0].HeaderRow != 4 {
				t.Fatalf("proposal status %q, reasons %v, left header_row %d", proposal.Status, proposal.Reasons, proposal.Sources[0].HeaderRow)
			}
			if !strings.Contains(proposal.ProposedYAML, "header_row: 4") {
				t.Fatalf("proposal does not set header_row:\n%s", proposal.ProposedYAML)
			}
			// The first data row is physical row 5, under the header on row 4.
			reconcileBothBackends(t, dir, configPath, 120, 5)
		})
	}
}

// TestWorkbookSheetInspectInfer is the issue #170 workflow.
func TestWorkbookSheetInspectInfer(t *testing.T) {
	dir := t.TempDir()
	bank := writeBankCSV(t, dir, 120)
	notes := [][]string{{"Export du grand livre"}, {"Voir l'onglet Grand livre"}}

	book := filepath.Join(dir, "export.xlsx")
	writeBook(t, book, []string{"Notes", "Grand livre"}, map[string][][]string{"Notes": notes, "Grand livre": ledgerSheetRows(120)})
	out, _, err := runCLI(t, "inspect", book)
	if err != nil {
		t.Fatal(err)
	}
	var profile schemas.Profile
	if err := json.Unmarshal([]byte(out), &profile); err != nil {
		t.Fatal(err)
	}
	if profile.Sheet != "Notes" || len(profile.Sheets) != 2 || profile.Sheets[1].Name != "Grand livre" || profile.Sheets[1].Rows != 121 {
		t.Fatalf("profile sheet %q sheets %+v", profile.Sheet, profile.Sheets)
	}
	if len(profile.Warnings) != 1 || profile.Warnings[0].Code != schemas.ProfileWarningNoTransactionColumns || profile.Warnings[0].Sheets[0] != "Grand livre" {
		t.Fatalf("warnings = %+v", profile.Warnings)
	}
	out, _, err = runCLI(t, "inspect", book, "--sheet", "Grand livre")
	if err != nil || !strings.Contains(out, `"sheet": "Grand livre"`) || strings.Contains(out, "sheet_without_transactions") {
		t.Fatalf("inspect --sheet: %v\n%s", err, out)
	}

	configPath := filepath.Join(dir, "reconify.yaml")
	proposal := inferProposal(t, book, bank, "--out", configPath)
	if proposal.Status != "ready" || proposal.Sources[0].Sheet != "Grand livre" || !strings.Contains(proposal.ProposedYAML, "sheet: Grand livre") {
		t.Fatalf("proposal status %q reasons %v sheet %q:\n%s", proposal.Status, proposal.Reasons, proposal.Sources[0].Sheet, proposal.ProposedYAML)
	}
	reconcileBothBackends(t, dir, configPath, 120, 2)

	twoLedgers := filepath.Join(dir, "months.xlsx")
	writeBook(t, twoLedgers, []string{"Janvier", "Février"}, map[string][][]string{"Janvier": ledgerSheetRows(120), "Février": ledgerSheetRows(120)})
	proposal = inferProposal(t, twoLedgers, bank)
	if proposal.Status != "needs_input" || strings.Join(proposal.Sources[0].SheetCandidates, ",") != "Janvier,Février" {
		t.Fatalf("proposal status %q candidates %v reasons %v", proposal.Status, proposal.Sources[0].SheetCandidates, proposal.Reasons)
	}
	if !strings.Contains(strings.Join(proposal.Reasons, "\n"), `"Janvier", "Février"`) {
		t.Fatalf("reasons do not name both sheets: %v", proposal.Reasons)
	}

	// A single-sheet workbook proposes no sheet.
	single := filepath.Join(dir, "single.xlsx")
	writeBook(t, single, []string{"Sheet1"}, map[string][][]string{"Sheet1": ledgerSheetRows(120)})
	proposal = inferProposal(t, single, bank)
	if proposal.Status != "ready" || proposal.Sources[0].Sheet != "" || strings.Contains(proposal.ProposedYAML, "sheet:") {
		t.Fatalf("single-sheet proposal status %q sheet %q:\n%s", proposal.Status, proposal.Sources[0].Sheet, proposal.ProposedYAML)
	}
}

func TestInspectHeaderRowFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titled.csv")
	if err := os.WriteFile(path, []byte("Title\nDate,Amount\n2026-01-02,1.00\n2026-01-03,2.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for flag, want := range map[string]string{"": "Date", "2": "Date"} {
		args := []string{"inspect", path}
		if flag != "" {
			args = append(args, "--header-row", flag)
		}
		out, _, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("--header-row %q: %v", flag, err)
		}
		var profile schemas.Profile
		if err := json.Unmarshal([]byte(out), &profile); err != nil {
			t.Fatal(err)
		}
		if profile.Columns[0].Name != want {
			t.Fatalf("--header-row %q: first column %q, want %q", flag, profile.Columns[0].Name, want)
		}
	}
	// Read from row 1, the one-field title is the header and the next line
	// has too many fields: the flag overrides detection.
	if _, _, err := runCLI(t, "inspect", path, "--header-row", "1"); err == nil || !strings.Contains(err.Error(), "wrong number of fields") {
		t.Fatalf("--header-row 1: err = %v, want the title read as the header", err)
	}
	if _, _, err := runCLI(t, "inspect", path, "--header-row", "-1"); err == nil || ExitCode(err) != ErrCodeUsage {
		t.Fatalf("--header-row -1: err = %v, want a usage error", err)
	}
}
