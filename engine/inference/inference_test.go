package inference

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func inferenceCSV(t *testing.T, headers string, refHeader string) string {
	t.Helper()
	return inferenceCSVWithRefs(t, headers, "REF-")
}

// inferenceCSVWithRefs prefixes reference values with refPrefix, so files with
// different prefixes share no reference values.
func inferenceCSVWithRefs(t *testing.T, headers, refPrefix string) string {
	t.Helper()
	var data strings.Builder
	data.WriteString(headers + "\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&data, "2024-01-%02d,%d.00,%s%03d\n", (i%28)+1, i+1, refPrefix, i)
	}
	path := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInferReadyProposal(t *testing.T) {
	left := inferenceCSV(t, "date,amount,reference", "reference")
	right := inferenceCSV(t, "date,amount,reference", "reference")
	got, err := Infer(context.Background(), left, right)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || len(got.Sources) != 2 {
		t.Fatalf("unexpected proposal: %+v", got)
	}
	if !strings.Contains(got.ProposedYAML, "date_window: 1d") || !strings.Contains(got.ProposedYAML, "left_to_right:") {
		t.Fatalf("missing defaults:\n%s", got.ProposedYAML)
	}
	for _, source := range got.Sources {
		for _, mapping := range source.Mappings {
			if !mapping.Ready {
				t.Fatalf("%s %s unexpectedly unready: %+v", source.Name, mapping.Role, mapping)
			}
		}
	}
}

func TestInferNeedsInputForUnknownReference(t *testing.T) {
	left := inferenceCSV(t, "date,amount,external_key", "external_key")
	// Disjoint values: neither the header nor the other file names a reference.
	right := inferenceCSVWithRefs(t, "date,amount,external_key", "OTHER-")
	got, err := Infer(context.Background(), left, right)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "needs_input" {
		t.Fatalf("status = %q, want needs_input", got.Status)
	}

	// The same unknown header is ready once its values recur in the other file.
	got, err = Infer(context.Background(), left, left)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" {
		t.Fatalf("status = %q with full value overlap, reasons %v", got.Status, got.Reasons)
	}
}

func TestInferNeedsInputWhenSampleContainsParseFailures(t *testing.T) {
	path := inferenceCSV(t, "date,amount,reference", "reference")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- test path is created above.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("invalid-date,101.00,REF-101\n"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := Infer(context.Background(), path, path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "needs_input" {
		t.Fatalf("status = %q, want needs_input", got.Status)
	}
	if got.Sources[0].Validation.ParseErrorCount != 1 {
		t.Fatalf("parse_error_count = %d, want 1", got.Sources[0].Validation.ParseErrorCount)
	}
}

func TestInferSupportsJSONAndXLSX(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "input.json")
	var jsonRows strings.Builder
	jsonRows.WriteByte('[')
	for i := 0; i < 100; i++ {
		if i > 0 {
			jsonRows.WriteByte(',')
		}
		fmt.Fprintf(&jsonRows, `{"date":"2024-01-%02d","amount":"%d.00","transaction_id":"REF-%03d"}`, i%28+1, i+1, i)
	}
	jsonRows.WriteByte(']')
	if err := os.WriteFile(jsonPath, []byte(jsonRows.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if proposal, err := Infer(context.Background(), jsonPath, jsonPath); err != nil || proposal.Status != "ready" {
		t.Fatalf("JSON inference = %+v, %v", proposal, err)
	}

	xlsxPath := filepath.Join(dir, "input.xlsx")
	book := excelize.NewFile()
	defer func() { _ = book.Close() }()
	for i, header := range []string{"date", "amount", "reference"} {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := book.SetCellValue("Sheet1", cell, header); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100; i++ {
		values := []string{fmt.Sprintf("2024-01-%02d", i%28+1), fmt.Sprintf("%d.00", i+1), fmt.Sprintf("REF-%03d", i)}
		for j, value := range values {
			cell, _ := excelize.CoordinatesToCellName(j+1, i+2)
			if err := book.SetCellValue("Sheet1", cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := book.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	if proposal, err := Infer(context.Background(), xlsxPath, xlsxPath); err != nil || proposal.Status != "ready" {
		t.Fatalf("XLSX inference = %+v, %v", proposal, err)
	}
}

// ledgerCSV writes a split debit/credit ledger. Even rows are debits (money
// into the bank account), odd rows credits. french selects French headers,
// dd/mm/yyyy dates, and decimal commas.
func ledgerCSV(t *testing.T, french bool) string {
	t.Helper()
	var data strings.Builder
	if french {
		data.WriteString("Date,Journal,Pièce,Compte,Libellé,Débit,Crédit\n")
	} else {
		data.WriteString("Date,Journal,Reference,Account,Description,Debit,Credit\n")
	}
	for i := 0; i < 120; i++ {
		major, minor := 1000+i*7, i%100
		amount := fmt.Sprintf("%d.%02d", major, minor)
		date := fmt.Sprintf("2024-01-%02d", (i%28)+1)
		if french {
			amount = fmt.Sprintf("\"%d,%02d\"", major, minor)
			date = fmt.Sprintf("%02d/01/2024", (i%28)+1)
		}
		debit, credit := amount, ""
		if i%2 == 1 {
			debit, credit = "", amount
		}
		fmt.Fprintf(&data, "%s,BQ,REF-%03d,512000,Line %d,%s,%s\n", date, i, i, debit, credit)
	}
	path := filepath.Join(t.TempDir(), "ledger.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// bankCSV writes the bank side of ledgerCSV. signed emits one signed amount
// column (money in positive); otherwise it emits bank-style Debit/Credit
// columns where Credit is money in.
func bankCSV(t *testing.T, signed bool) string {
	t.Helper()
	var data strings.Builder
	if signed {
		data.WriteString("date,amount,reference\n")
	} else {
		data.WriteString("date,debit,credit,reference\n")
	}
	for i := 0; i < 120; i++ {
		amount := fmt.Sprintf("%d.%02d", 1000+i*7, i%100)
		date := fmt.Sprintf("2024-01-%02d", (i%28)+1)
		moneyIn := i%2 == 0
		switch {
		case signed && moneyIn:
			fmt.Fprintf(&data, "%s,%s,REF-%03d\n", date, amount, i)
		case signed:
			fmt.Fprintf(&data, "%s,-%s,REF-%03d\n", date, amount, i)
		case moneyIn:
			fmt.Fprintf(&data, "%s,,%s,REF-%03d\n", date, amount, i)
		default:
			fmt.Fprintf(&data, "%s,%s,,REF-%03d\n", date, amount, i)
		}
	}
	path := filepath.Join(t.TempDir(), "bank.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInferSplitDebitCreditLedger(t *testing.T) {
	tests := []struct {
		name                       string
		french                     bool
		debit, credit, ref, layout string
		decimal                    string
	}{
		{"english", false, "Debit", "Credit", "Reference", "2006-01-02", "."},
		{"french", true, "Débit", "Crédit", "Pièce", "02/01/2006", ","},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cfg, err := InferWithConfig(context.Background(), ledgerCSV(t, tt.french), bankCSV(t, true))
			if err != nil {
				t.Fatal(err)
			}
			left := cfg.Sources["left"].Parser
			if left.DebitCol != tt.debit || left.CreditCol != tt.credit || left.AmountCol != "" {
				t.Fatalf("left amount mapping = amount %q debit %q credit %q, want split %q/%q", left.AmountCol, left.DebitCol, left.CreditCol, tt.debit, tt.credit)
			}
			if left.ResolvedSign() != "debit_positive" {
				t.Fatalf("ledger sign = %q, want debit_positive (ledger debits are bank money in)", left.Sign)
			}
			if left.DateLayout != tt.layout || left.Decimal != tt.decimal {
				t.Fatalf("layout/decimal = %q/%q, want %q/%q", left.DateLayout, left.Decimal, tt.layout, tt.decimal)
			}
			if tt.french && left.RefCol != tt.ref {
				t.Fatalf("ref_col = %q, want %q", left.RefCol, tt.ref)
			}
			if got.Status != "ready" {
				t.Fatalf("status = %q, reasons %v", got.Status, got.Reasons)
			}
			roles := []string{}
			for _, mapping := range got.Sources[0].Mappings {
				roles = append(roles, mapping.Role)
				if mapping.Column == "Compte" || mapping.Column == "Account" {
					t.Fatalf("account-number column mapped as %s", mapping.Role)
				}
			}
			if strings.Join(roles, ",") != "date,debit,credit,reference" {
				t.Fatalf("roles = %v", roles)
			}
			if !strings.Contains(got.ProposedYAML, "debit_col: "+tt.debit) || strings.Contains(got.ProposedYAML, "amount_col: \"\"") {
				t.Fatalf("proposal YAML missing split mapping:\n%s", got.ProposedYAML)
			}
		})
	}
}

func TestInferSplitBankStatementOrientsSign(t *testing.T) {
	_, cfg, err := InferWithConfig(context.Background(), ledgerCSV(t, false), bankCSV(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sources["left"].Parser.ResolvedSign(); got != "debit_positive" {
		t.Fatalf("left sign = %q, want debit_positive", got)
	}
	right := cfg.Sources["right"].Parser
	if !right.SplitAmount() || right.ResolvedSign() != "credit_positive" {
		t.Fatalf("right = %+v, want split with credit_positive (bank credits are money in)", right)
	}

	// The bank on the left and the ledger on the right orients the ledger.
	_, cfg, err = InferWithConfig(context.Background(), bankCSV(t, true), ledgerCSV(t, true))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sources["right"].Parser.ResolvedSign(); got != "debit_positive" {
		t.Fatalf("ledger sign = %q, want debit_positive", got)
	}
}

func TestInferNeverPicksAccountNumberAsAmount(t *testing.T) {
	var data strings.Builder
	data.WriteString("Date,Compte,Montant,Pièce\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&data, "2024-01-%02d,512000,%d.50,P-%03d\n", (i%28)+1, i+1, i)
	}
	path := filepath.Join(t.TempDir(), "ledger.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, cfg, err := InferWithConfig(context.Background(), path, path)
	if err != nil {
		t.Fatal(err)
	}
	if amount := cfg.Sources["left"].Parser.AmountCol; amount != "Montant" {
		t.Fatalf("amount_col = %q, want Montant", amount)
	}
	if got.Status != "ready" {
		t.Fatalf("status = %q, reasons %v", got.Status, got.Reasons)
	}
}

func TestNormalizeHeader(t *testing.T) {
	for in, want := range map[string]string{
		"N° Pièce":       "n piece",
		"Libellé":        "libelle",
		"transaction_id": "transaction id",
		"  Crédit  ":     "credit",
		"Date.Ecriture":  "date ecriture",
	} {
		if got := normalizeHeader(in); got != want {
			t.Errorf("normalizeHeader(%q) = %q, want %q", in, got, want)
		}
	}
}

// referencePairCSVs writes the #152 shape: a 144-row bank statement keyed by
// Reference and a 144-row ledger whose refHeader column holds the same values.
func referencePairCSVs(t *testing.T, refHeader string) (bank, ledger string) {
	t.Helper()
	dir := t.TempDir()
	var b, l strings.Builder
	b.WriteString("Date,Description,Amount,Reference\n")
	l.WriteString("Date," + refHeader + ",Libelle,Montant,Devise\n")
	for i := 0; i < 144; i++ {
		day := (i % 28) + 1
		fmt.Fprintf(&b, "2024-01-%02d,Card payment,%d.25,VIR%06d\n", day, i+10, 4000+i)
		// Ledger references differ in case and padding; they still count.
		fmt.Fprintf(&l, "2024-01-%02d, vir%06d ,Paiement fournisseur %d,%d.25,EUR\n", day, 4000+i, i%5, i+10)
	}
	bank, ledger = filepath.Join(dir, "bank.csv"), filepath.Join(dir, "ledger.csv")
	for path, data := range map[string]string{bank: b.String(), ledger: l.String()} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return bank, ledger
}

func TestInferReferenceFromCrossSourceOverlap(t *testing.T) {
	for _, header := range []string{"Piece", "Pièce", "N° pièce", "Référence", "Doc"} {
		t.Run(header, func(t *testing.T) {
			bank, ledger := referencePairCSVs(t, header)
			got, cfg, err := InferWithConfig(context.Background(), bank, ledger)
			if err != nil {
				t.Fatal(err)
			}
			if ref := cfg.Sources["right"].Parser.RefCol; ref != header {
				t.Fatalf("ledger ref_col = %q, want %q", ref, header)
			}
			if ref := cfg.Sources["left"].Parser.RefCol; ref != "Reference" {
				t.Fatalf("bank ref_col = %q, want Reference", ref)
			}
			if got.Status != "ready" {
				t.Fatalf("status = %q, reasons %v, mappings %+v", got.Status, got.Reasons, got.Sources[1].Mappings)
			}
		})
	}
}

func TestReferenceOverlapIgnoresSharedLowCardinalityAndMoney(t *testing.T) {
	bank, ledger := referencePairCSVs(t, "Doc")
	leftDraft, err := draftSource(context.Background(), "left", bank)
	if err != nil {
		t.Fatal(err)
	}
	rightDraft, err := draftSource(context.Background(), "right", ledger)
	if err != nil {
		t.Fatal(err)
	}
	_, right := referenceOverlap(leftDraft, rightDraft)
	if right["doc"] != 1 {
		t.Fatalf("doc overlap = %v, want 1", right["doc"])
	}
	if right["devise"] != 0 {
		t.Fatalf("devise overlap = %v, want 0 (no counterpart values)", right["devise"])
	}
	// Amounts and dates recur across files by design and must not compete.
	if _, ok := right["montant"]; ok {
		t.Fatalf("amount column scored as a reference: %v", right)
	}
	if _, ok := right["date"]; ok {
		t.Fatalf("date column scored as a reference: %v", right)
	}
}

func TestInferUnknownReferenceStaysUnreadyWithoutOverlap(t *testing.T) {
	bank, _ := referencePairCSVs(t, "Doc")
	var l strings.Builder
	l.WriteString("Date,Doc,Montant\n")
	for i := 0; i < 144; i++ {
		fmt.Fprintf(&l, "2024-01-%02d,X%05d,%d.25\n", (i%28)+1, i, i+10)
	}
	ledger := filepath.Join(t.TempDir(), "ledger.csv")
	if err := os.WriteFile(ledger, []byte(l.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Infer(context.Background(), bank, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "needs_input" {
		t.Fatalf("status = %q, want needs_input when no reference evidence exists", got.Status)
	}
}
