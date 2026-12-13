package schema

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/threeway"
	"github.com/reconifyhq/reconify/schemas"
)

func TestPublishedThreeWaySchemaHasNoDrift(t *testing.T) {
	generated, err := GenerateThreeWaySchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	if got := schemas.ThreeWayV1(); !reflect.DeepEqual(generated, got) {
		t.Fatal("published three-way schema drifted; run go generate ./schemas")
	}
}

func TestPublishedThreeWaySchemaValidatesReports(t *testing.T) {
	resolved := resolvePublished(t, schemas.ThreeWayV1())
	dir := filepath.Join("..", "..", "engine", "threeway", "testdata")
	in := func(name string) threeway.Input { return threeway.Input{Path: filepath.Join(dir, name), File: name} }
	report, err := threeway.Match(context.Background(), threeway.Inputs{
		PurchaseOrders: in("purchase_orders.csv"), GoodsReceipts: in("goods_receipts.csv"), Invoices: in("invoices.csv"),
	}, threeway.Options{Tolerances: config.ThreeWayTolerances{PricePercent: 2}})
	if err != nil {
		t.Fatal(err)
	}
	validateJSON(t, resolved, report)

	var doc map[string]any
	data, _ := json.Marshal(report)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	line := doc["lines"].([]any)[0].(map[string]any)
	line["status"] = "approved"
	if err := resolved.Validate(doc); err == nil {
		t.Fatal("schema accepted an unknown line status")
	}
	line["status"] = schemas.ThreeWayStatusMatched
	line["quantity"].(map[string]any)["ordered"] = "ten"
	if err := resolved.Validate(doc); err == nil {
		t.Fatal("schema accepted a quantity that is not a decimal string")
	}
}
