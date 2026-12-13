package inference

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/schemas"
)

func counterpartyMapping(t *testing.T, source schemas.InferredSource) schemas.InferredRole {
	t.Helper()
	for _, mapping := range source.Mappings {
		if mapping.Role == RoleCounterparty {
			return mapping
		}
	}
	t.Fatalf("no counterparty mapping in %+v", source.Mappings)
	return schemas.InferredRole{}
}

// writeRows writes header and 120 generated rows; row builds one row.
func writeRows(t *testing.T, header string, row func(i int) string) string {
	t.Helper()
	var data strings.Builder
	data.WriteString(header + "\n")
	for i := 0; i < 120; i++ {
		data.WriteString(row(i) + "\n")
	}
	path := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var payees = []string{"Acme Supplies Ltd", "Blue Bottle Coffee", "Northwind Traders", "Globex Corporation", "Initech Software"}

func TestInferSourceCounterparty(t *testing.T) {
	prefix := func(i int) string { return fmt.Sprintf("2024-01-%02d,%d.00,INV-%03d", i%28+1, i+10, i) }
	tests := []struct {
		name      string
		header    string
		row       func(i int) string
		wantCol   string
		wantReady bool
	}{
		{
			name: "strong alias", header: "date,amount,reference,payee",
			row:     func(i int) string { return prefix(i) + "," + payees[i%5] },
			wantCol: "payee", wantReady: true,
		},
		{
			name: "weak alias beside a state column", header: "date,amount,reference,description,type",
			row:     func(i int) string { return prefix(i) + "," + payees[i%5] + ",DEBIT" },
			wantCol: "description", wantReady: true,
		},
		{
			name: "strong alias beats weak alias", header: "date,amount,reference,description,vendor name",
			row:     func(i int) string { return prefix(i) + ",Payment " + payees[i%5] + "," + payees[i%5] },
			wantCol: "vendor name", wantReady: true,
		},
		{
			name: "no header evidence", header: "date,amount,reference,col_x",
			row:     func(i int) string { return prefix(i) + "," + payees[i%5] },
			wantCol: "col_x", wantReady: false,
		},
		{
			name: "two strong aliases are ambiguous", header: "date,amount,reference,vendor,customer",
			row:       func(i int) string { return prefix(i) + "," + payees[i%5] + "," + payees[(i+1)%5] },
			wantReady: false,
		},
		{
			name: "constant column", header: "date,amount,reference,name",
			row:       func(i int) string { return prefix(i) + ",Settled" },
			wantReady: false,
		},
		{
			name: "numeric values under a name header", header: "date,amount,reference,name",
			row:       func(i int) string { return fmt.Sprintf("%s,%d", prefix(i), 5000+i) },
			wantReady: false,
		},
		{
			name: "identifier header", header: "date,amount,reference,vendor id",
			row:       func(i int) string { return prefix(i) + "," + payees[i%5] },
			wantReady: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeRows(t, tt.header, tt.row)
			source, cfg, err := InferSource(context.Background(), path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			got := counterpartyMapping(t, source)
			if got.Ready != tt.wantReady {
				t.Fatalf("ready = %v, want %v: %+v", got.Ready, tt.wantReady, got)
			}
			if tt.wantCol != "" && got.Column != tt.wantCol {
				t.Fatalf("column = %q, want %q: %+v", got.Column, tt.wantCol, got)
			}
			if tt.wantReady && cfg.NameCol != tt.wantCol {
				t.Fatalf("name_col = %q, want %q", cfg.NameCol, tt.wantCol)
			}
			if !tt.wantReady && cfg.NameCol != "" {
				t.Fatalf("name_col = %q for an unready mapping", cfg.NameCol)
			}
		})
	}
}

// TestInferSourceCounterpartyOnFixtures runs the detector on the bank and
// ledger exports the other inference tests use.
func TestInferSourceCounterpartyOnFixtures(t *testing.T) {
	tests := []struct {
		file      string
		wantCol   string
		wantReady bool
	}{
		{"chase_checking_nov.csv", "Description", true},
		{"quickbooks_gl_nov.csv", "Name", true},
		{"fr_bank_nov.csv", "Libellé", true},
		{"bank_signed_nov.csv", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			source, cfg, err := InferSource(context.Background(), filepath.Join("testdata", "small", tt.file), Options{})
			if err != nil {
				t.Fatal(err)
			}
			got := counterpartyMapping(t, source)
			if got.Ready != tt.wantReady || (tt.wantCol != "" && got.Column != tt.wantCol) {
				t.Fatalf("counterparty = %+v, want ready=%v column=%q", got, tt.wantReady, tt.wantCol)
			}
			if tt.wantReady && cfg.NameCol != tt.wantCol {
				t.Fatalf("name_col = %q, want %q", cfg.NameCol, tt.wantCol)
			}
		})
	}
}

func TestInferSourceClearsUnreadyReference(t *testing.T) {
	path := writeRows(t, "date,amount,external_key,payee", func(i int) string {
		return fmt.Sprintf("2024-01-%02d,%d.00,K%03d,%s", i%28+1, i+10, i, payees[i%5])
	})
	_, cfg, err := InferSource(context.Background(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RefCol != "" || cfg.NameCol != "payee" || cfg.DateCol != "date" || cfg.AmountCol != "amount" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLetterShape(t *testing.T) {
	for value, want := range map[string]bool{
		"Acme Supplies": true, "VIR SEPA LOYER": true, "ACME PPD ID: 91000": true,
		"2024-01-02": false, "1,234.50": false, "INV-001": false, "EUR": true, "7": false, "é": false,
	} {
		if _, got := letterShape(value); got != want {
			t.Errorf("letterShape(%q) = %v, want %v", value, got, want)
		}
	}
}
