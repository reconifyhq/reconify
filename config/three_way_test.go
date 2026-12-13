package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadYAML(t *testing.T, body string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reconify.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestThreeWayOnlyConfigNeedsNoSources(t *testing.T) {
	cfg := loadYAML(t, `version: 1
three_way:
  purchase_orders:
    file_pattern: po.csv
    parser:
      po_col: PO
      quantity_col: Ordered
      unit_price_col: Price
      multiplier: 1000
  goods_receipts:
    file_pattern: gr.csv
  invoices:
    file_pattern: inv.xlsx
    parser:
      sheet: Lines
  match_on: item
  tolerances:
    price_percent: 2.5
    quantity: 0.5
    amount_minor: 1
`)
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("Validate() = %v", errs)
	}
	tw := cfg.ThreeWay
	if tw.Document(ThreeWayPurchaseOrders).Parser.ResolvedMultiplier() != 1000 || tw.Invoices.Parser.ResolvedMultiplier() != 100 {
		t.Fatalf("multipliers = %+v", tw)
	}
	if tw.Tolerances.PricePercent != 2.5 || tw.Tolerances.Quantity != 0.5 || tw.MatchOn != ThreeWayMatchOnItem || tw.Invoices.Parser.Sheet != "Lines" {
		t.Fatalf("three_way = %+v", tw)
	}

	if errs := loadYAML(t, "version: 1\n").Validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "at least one source") {
		t.Fatalf("an empty config must still require a source: %v", errs)
	}
}

func TestThreeWayValidation(t *testing.T) {
	cfg := loadYAML(t, `version: 1
three_way:
  match_on: sku
  purchase_orders:
    parser:
      type: ofx
      multiplier: -1
  goods_receipts:
    parser:
      unit_price_col: Price
      delimiter: ":"
  tolerances:
    price_percent: -1
    amount_minor: -2
`)
	errs := ValidationErrors(cfg.Validate())
	want := []string{
		"three_way.match_on", "three_way.purchase_orders.parser.type", "three_way.purchase_orders.parser.multiplier",
		"three_way.goods_receipts.parser.delimiter", "three_way.goods_receipts.parser",
		"three_way.tolerances.price_percent", "three_way.tolerances.amount_minor",
	}
	if len(errs) != len(want) {
		t.Fatalf("got %d errors, want %d: %v", len(errs), len(want), errs)
	}
	for i, e := range errs {
		if e.Path != want[i] {
			t.Errorf("error %d path = %q, want %q (%s)", i, e.Path, want[i], e.Message)
		}
	}
}
