package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	engineSchemas "github.com/reconifyhq/reconify/schemas"
)

const threeWaySchemaID = "urn:reconify:engine:three-way:v1"

// decimalPattern matches the exact decimal strings of the three-way report.
const decimalPattern = `^-?[0-9]+(\.[0-9]+)?$`

// threeWayDecimals lists the decimal-string properties by path; "[]" steps
// into array items.
var threeWayDecimals = [][]string{
	{"tolerances", "price_percent"}, {"tolerances", "price_minor"}, {"tolerances", "quantity"}, {"tolerances", "quantity_percent"},
	{"lines", "[]", "quantity", "ordered"}, {"lines", "[]", "quantity", "received"}, {"lines", "[]", "quantity", "invoiced"},
	{"lines", "[]", "quantity", "invoiced_over_received"}, {"lines", "[]", "quantity", "invoiced_over_ordered"},
	{"lines", "[]", "unit_price_minor"},
	{"lines", "[]", "purchase_order", "quantity"}, {"lines", "[]", "purchase_order", "unit_price_minor"},
	{"lines", "[]", "receipts", "[]", "quantity"}, {"lines", "[]", "receipts", "[]", "unit_price_minor"},
	{"lines", "[]", "invoices", "[]", "quantity"}, {"lines", "[]", "invoices", "[]", "unit_price_minor"},
	{"lines", "[]", "invoices", "[]", "price", "expected_minor"}, {"lines", "[]", "invoices", "[]", "price", "actual_minor"},
	{"lines", "[]", "invoices", "[]", "price", "delta_minor"}, {"lines", "[]", "invoices", "[]", "price", "delta_percent"},
	{"lines", "[]", "invoices", "[]", "price", "tolerance_minor"},
}

// GenerateThreeWaySchema constructs the published schema for the reconify
// three-way report.
func GenerateThreeWaySchema() (*jsonschema.Schema, error) {
	report, err := jsonschema.For[engineSchemas.ThreeWay](nil)
	if err != nil {
		return nil, fmt.Errorf("reflect three-way schema: %w", err)
	}
	report.ID, report.Schema = "", ""
	report.Defs = ensureDefs(report.Defs)
	definition := report
	if report.Ref != "" {
		definition = report.Defs["ThreeWay"]
	}
	if definition == nil || definition.Properties["schema"] == nil {
		return nil, fmt.Errorf("reflected ThreeWay schema has no schema property")
	}
	// The report never emits null: lists are always present and optional
	// values are omitted.
	stripNull(definition, report.Defs)

	statuses := make([]any, 0, len(engineSchemas.ThreeWayStatuses))
	for _, s := range engineSchemas.ThreeWayStatuses {
		statuses = append(statuses, s)
	}
	issues := make([]any, 0, len(engineSchemas.ThreeWayIssues))
	for _, s := range engineSchemas.ThreeWayIssues {
		issues = append(issues, s)
	}
	fields := []any{"document", "po_number", "line", "item", "quantity", "unit_price", "amount", "currency"}
	enum := func(values []any) func(*jsonschema.Schema) {
		return func(s *jsonschema.Schema) { s.Enum = values }
	}
	uniqueEnum := func(values []any) func(*jsonschema.Schema) {
		return func(s *jsonschema.Schema) { s.Items.Enum, s.UniqueItems = values, true }
	}
	steps := []struct {
		path  []string
		apply func(*jsonschema.Schema)
	}{
		{[]string{"schema"}, func(s *jsonschema.Schema) { s.Const = jsonschema.Ptr[any](engineSchemas.ThreeWaySchemaV1) }},
		{[]string{"match_on"}, enum([]any{"line", "item"})},
		{[]string{"lines", "[]", "status"}, enum(statuses)},
		{[]string{"lines", "[]", "issues"}, uniqueEnum(issues)},
		{[]string{"lines", "[]", "invoices", "[]", "price", "status"}, enum([]any{
			engineSchemas.ThreeWayPriceMatch, engineSchemas.ThreeWayPriceWithinTolerance,
			engineSchemas.ThreeWayPriceVariance, engineSchemas.ThreeWayPriceUnchecked,
		})},
		{[]string{"purchase_orders", "[]", "status"}, enum(statuses)},
		{[]string{"invoices", "[]", "status"}, enum(statuses)},
		{[]string{"documents", "purchase_orders", "detected"}, uniqueEnum(fields)},
		{[]string{"documents", "goods_receipts", "detected"}, uniqueEnum(fields)},
		{[]string{"documents", "invoices", "detected"}, uniqueEnum(fields)},
	}
	for _, path := range threeWayDecimals {
		steps = append(steps, struct {
			path  []string
			apply func(*jsonschema.Schema)
		}{path, func(s *jsonschema.Schema) { s.Pattern = decimalPattern }})
	}
	for _, step := range steps {
		node := schemaAt(definition, report.Defs, step.path)
		if node == nil {
			return nil, fmt.Errorf("reflected three-way schema has no %s", strings.Join(step.path, "."))
		}
		step.apply(node)
	}
	return &jsonschema.Schema{
		ID:          threeWaySchemaID,
		Schema:      draft202012,
		Title:       "Reconify Engine three-way v1",
		Description: "Versioned report emitted by reconify three-way: purchase order, goods receipt, and invoice lines matched by PO number and line, with quantity and price checks.",
		OneOf:       []*jsonschema.Schema{report.CloneSchemas()},
		Defs:        report.Defs,
	}, nil
}

// deref follows a local $defs reference.
func deref(s *jsonschema.Schema, defs map[string]*jsonschema.Schema) *jsonschema.Schema {
	if s != nil && s.Ref != "" {
		return defs[strings.TrimPrefix(s.Ref, "#/$defs/")]
	}
	return s
}

// schemaAt walks property names, with "[]" stepping into array items.
func schemaAt(s *jsonschema.Schema, defs map[string]*jsonschema.Schema, path []string) *jsonschema.Schema {
	for _, step := range path {
		s = deref(s, defs)
		if s == nil {
			return nil
		}
		if step == "[]" {
			s = s.Items
		} else {
			s = s.Properties[step]
		}
	}
	return s
}

// stripNull turns every nullable type ["null", T] under s into T.
func stripNull(s *jsonschema.Schema, defs map[string]*jsonschema.Schema) {
	seen := map[*jsonschema.Schema]bool{}
	var walk func(*jsonschema.Schema)
	walk = func(s *jsonschema.Schema) {
		s = deref(s, defs)
		if s == nil || seen[s] {
			return
		}
		seen[s] = true
		if len(s.Types) == 2 && s.Types[0] == "null" {
			s.Type, s.Types = s.Types[1], nil
		}
		names := make([]string, 0, len(s.Properties))
		for name := range s.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			walk(s.Properties[name])
		}
		walk(s.Items)
	}
	walk(s)
}

// GenerateThreeWaySchemaJSON returns the deterministic schema artifact.
func GenerateThreeWaySchemaJSON() ([]byte, error) {
	schema, err := GenerateThreeWaySchema()
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal three-way schema: %w", err)
	}
	return append(data, '\n'), nil
}
