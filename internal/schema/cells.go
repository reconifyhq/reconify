package schema

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	engineSchemas "github.com/reconifyhq/reconify/schemas"
)

const cellsSchemaID = "urn:reconify:engine:cells:v1"

// GenerateCellsSchema constructs the published schema for the document
// emitted by `reconify cells`.
func GenerateCellsSchema() (*jsonschema.Schema, error) {
	doc, err := jsonschema.For[engineSchemas.Cells](nil)
	if err != nil {
		return nil, fmt.Errorf("reflect cells schema: %w", err)
	}
	doc.ID, doc.Schema = "", ""
	doc.Defs = ensureDefs(doc.Defs)
	definition := doc
	if doc.Ref != "" {
		definition = doc.Defs["Cells"]
	}
	if definition == nil || definition.Properties["schema"] == nil {
		return nil, fmt.Errorf("reflected Cells schema has no schema property")
	}
	// The document never emits null: lists are always present.
	stripNull(definition, doc.Defs)

	types := make([]any, 0, len(engineSchemas.CellTypes))
	for _, t := range engineSchemas.CellTypes {
		types = append(types, t)
	}
	steps := []struct {
		path  []string
		apply func(*jsonschema.Schema)
	}{
		{[]string{"schema"}, func(s *jsonschema.Schema) { s.Const = jsonschema.Ptr[any](engineSchemas.CellsSchemaV1) }},
		{[]string{"rows", "[]", "cells", "[]", "type"}, func(s *jsonschema.Schema) { s.Enum = types }},
		{[]string{"rows", "[]", "cells", "[]", "ref"}, func(s *jsonschema.Schema) { s.Pattern = `^[A-Z]{1,3}[1-9][0-9]*$` }},
		{[]string{"merged", "[]", "range"}, func(s *jsonschema.Schema) { s.Pattern = `^[A-Z]{1,3}[1-9][0-9]*:[A-Z]{1,3}[1-9][0-9]*$` }},
		{[]string{"hidden_columns", "[]"}, func(s *jsonschema.Schema) { s.Pattern = `^[A-Z]{1,3}$` }},
	}
	for _, step := range steps {
		node := schemaAt(definition, doc.Defs, step.path)
		if node == nil {
			return nil, fmt.Errorf("reflected cells schema has no %s", strings.Join(step.path, "."))
		}
		step.apply(node)
	}
	return &jsonschema.Schema{
		ID:          cellsSchemaID,
		Schema:      draft202012,
		Title:       "Reconify Engine cells v1",
		Description: "Versioned, bounded read of one worksheet emitted by reconify cells: every non-empty cell with its cached value, formula, number format, and type, plus merged ranges and hidden rows and columns. Formulas are not evaluated.",
		OneOf:       []*jsonschema.Schema{doc.CloneSchemas()},
		Defs:        doc.Defs,
	}, nil
}

// GenerateCellsSchemaJSON returns the deterministic schema artifact.
func GenerateCellsSchemaJSON() ([]byte, error) {
	schema, err := GenerateCellsSchema()
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal cells schema: %w", err)
	}
	return append(data, '\n'), nil
}
