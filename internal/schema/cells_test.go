package schema

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/reconifyhq/reconify/engine/cells"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

func TestPublishedCellsSchemaHasNoDrift(t *testing.T) {
	generated, err := GenerateCellsSchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	if got := schemas.CellsV1(); !reflect.DeepEqual(generated, got) {
		t.Fatal("published cells schema drifted; run go generate ./schemas")
	}
}

func TestPublishedCellsSchemaValidatesDocuments(t *testing.T) {
	resolved := resolvePublished(t, schemas.CellsV1())

	f := excelize.NewFile()
	for ref, value := range map[string]any{"A1": "Report", "A2": "Sales", "B2": 1200.5, "C2": true} {
		if err := f.SetCellValue("Sheet1", ref, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SetCellFormula("Sheet1", "B3", "B2*2"); err != nil {
		t.Fatal(err)
	}
	if err := f.MergeCell("Sheet1", "A1", "C1"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRowVisible("Sheet1", 2, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "report.xlsx")
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	doc, err := cells.Read(context.Background(), path, cells.Options{MaxCells: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Truncated {
		t.Fatal("fixture should truncate at 3 cells")
	}
	validateJSON(t, resolved, doc)

	empty, err := cells.Read(context.Background(), path, cells.Options{Range: "Z9"})
	if err != nil {
		t.Fatal(err)
	}
	validateJSON(t, resolved, empty)

	var generic map[string]any
	data, _ := json.Marshal(doc)
	if err := json.Unmarshal(data, &generic); err != nil {
		t.Fatal(err)
	}
	cell := generic["rows"].([]any)[0].(map[string]any)["cells"].([]any)[0].(map[string]any)
	cell["type"] = "currency"
	if err := resolved.Validate(generic); err == nil {
		t.Fatal("schema accepted an unknown cell type")
	}
	cell["type"] = schemas.CellTypeText
	cell["ref"] = "1A"
	if err := resolved.Validate(generic); err == nil {
		t.Fatal("schema accepted a malformed cell ref")
	}
}
