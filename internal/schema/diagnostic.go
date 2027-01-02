package schema

import (
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	engineSchemas "github.com/reconifyhq/reconify/schemas"
)

const diagnosticSchemaID = "urn:reconify:engine:diagnostic:v1"

// diagnosticCategories lists the published diagnostic.category values.
func diagnosticCategories() []any {
	return []any{"config", "input", "inference", "execution", "internal", "usage", "verification"}
}

// inputLimitDiagnosticRule pins the details contract of INPUT_LIMIT_EXCEEDED:
// which limit was breached, the observed value, the configured maximum, and
// the source (or file path) that breached it.
func inputLimitDiagnosticRule() *jsonschema.Schema {
	integer := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "integer", Description: description}
	}
	str := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "string", Description: description}
	}
	return &jsonschema.Schema{
		If: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{"code": {Const: jsonschema.Ptr[any]("INPUT_LIMIT_EXCEEDED")}},
			Required:   []string{"code"},
		},
		Then: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{
				"category": {Const: jsonschema.Ptr[any]("input")},
				"details": {
					Type: "object",
					Properties: map[string]*jsonschema.Schema{
						"limit": {
							Type:        "string",
							Description: "Breached limit, as its key under the reconify.yaml limits block.",
							Enum: []any{
								"max_input_bytes", "max_rows", "max_columns", "max_cell_bytes", "max_row_bytes",
								"xlsx.max_unzip_bytes", "xlsx.max_xml_bytes", "xlsx.max_sheets",
							},
						},
						"value":  integer("Observed value; reading stops at the first breach, so streaming limits report the first value over max."),
						"max":    integer("Configured maximum."),
						"source": str("Source name, or the file path when the file was read without a source mapping."),
						"file":   str("Input file path."),
						"row":    integer("1-based data row of the breach, when tied to a row."),
					},
					Required: []string{"limit", "value", "max", "source"},
				},
			},
		},
	}
}

// rowParseDiagnosticRule pins the details contract of ROW_PARSE_ERROR: the
// source, file, row, and column that failed to parse, its raw value, and why.
func rowParseDiagnosticRule() *jsonschema.Schema {
	str := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "string", Description: description}
	}
	return &jsonschema.Schema{
		If: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{"code": {Const: jsonschema.Ptr[any]("ROW_PARSE_ERROR")}},
			Required:   []string{"code"},
		},
		Then: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{
				"category": {Const: jsonschema.Ptr[any]("input")},
				"details": {
					Type: "object",
					Properties: map[string]*jsonschema.Schema{
						"source": str("Configured source name."),
						"file":   str("Input file path."),
						"row":    {Type: "integer", Description: "1-based physical row in the file (the header is row 1); for JSON inputs, the 1-based object number."},
						"sheet":  str("XLSX worksheet, when the input is a workbook."),
						"column": str("Configured column that failed to parse; a split amount names both columns as \"debit_col,credit_col\"."),
						"value":  str("Raw cell value; empty when the cell was blank."),
						"reason": str("Why the value did not parse."),
					},
					Required: []string{"source", "file", "row", "column", "value", "reason"},
				},
			},
		},
	}
}

// statementDiagnosticRule pins the details contract of
// INPUT_STATEMENT_INVALID: the statement format, source, file, the line when
// known, why the file was refused, and a detail message.
func statementDiagnosticRule() *jsonschema.Schema {
	str := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "string", Description: description}
	}
	return &jsonschema.Schema{
		If: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{"code": {Const: jsonschema.Ptr[any]("INPUT_STATEMENT_INVALID")}},
			Required:   []string{"code"},
		},
		Then: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{
				"category": {Const: jsonschema.Ptr[any]("input")},
				"details": {
					Type: "object",
					Properties: map[string]*jsonschema.Schema{
						"format": {Type: "string", Description: "Statement parser type.", Enum: []any{"ofx", "camt053", "mt940"}},
						"source": str("Source name, or the file path when the file was read without a source mapping."),
						"file":   str("Input file path."),
						"line":   {Type: "integer", Description: "1-based line where the problem was found, when known."},
						"reason": {
							Type:        "string",
							Description: "Why the file was refused.",
							Enum:        []any{"malformed", "doctype_forbidden", "depth_exceeded", "unsupported_document", "charset_unsupported", "extra_precision"},
						},
						"detail": str("Human-readable description of the problem."),
					},
					Required: []string{"format", "source", "file", "reason", "detail"},
				},
			},
		},
	}
}

// GenerateDiagnosticSchema constructs the published schema for structured
// Engine command failures.
func GenerateDiagnosticSchema() (*jsonschema.Schema, error) {
	diagnostic, err := jsonschema.For[engineSchemas.DiagnosticEnvelope](nil)
	if err != nil {
		return nil, fmt.Errorf("reflect diagnostic schema: %w", err)
	}

	diagnostic.ID = ""
	diagnostic.Schema = ""
	diagnostic.Defs = ensureDefs(diagnostic.Defs)
	diagnosticDef := diagnostic
	if diagnostic.Ref != "" {
		diagnosticDef = diagnostic.Defs["DiagnosticEnvelope"]
		if diagnosticDef == nil {
			return nil, fmt.Errorf("reflected diagnostic schema has no DiagnosticEnvelope definition")
		}
	}
	if property := diagnosticDef.Properties["schema"]; property != nil {
		property.Const = jsonschema.Ptr[any](engineSchemas.DiagnosticSchemaV1)
	} else {
		return nil, fmt.Errorf("reflected diagnostic schema has no schema property")
	}
	if property := diagnosticDef.Properties["ok"]; property != nil {
		property.Const = jsonschema.Ptr[any](false)
	} else {
		return nil, fmt.Errorf("reflected diagnostic schema has no ok property")
	}

	diagnosticProperty := diagnosticDef.Properties["diagnostic"]
	if diagnosticProperty == nil {
		return nil, fmt.Errorf("reflected diagnostic schema has no diagnostic property")
	}
	diagnosticPayload := diagnosticProperty
	if diagnosticProperty.Ref != "" {
		name := diagnosticProperty.Ref
		const prefix = "#/$defs/"
		if len(name) > len(prefix) && name[:len(prefix)] == prefix {
			name = name[len(prefix):]
		}
		diagnosticPayload = diagnostic.Defs[name]
		if diagnosticPayload == nil {
			return nil, fmt.Errorf("reflected diagnostic schema has no %q definition", name)
		}
	}
	if property := diagnosticPayload.Properties["category"]; property != nil {
		property.Enum = diagnosticCategories()
	}
	if property := diagnosticPayload.Properties["suggestions"]; property != nil {
		property.Types = nil
		property.Type = "array"
	}
	diagnosticPayload.AllOf = append(diagnosticPayload.AllOf, inputLimitDiagnosticRule(), rowParseDiagnosticRule(), statementDiagnosticRule())

	return &jsonschema.Schema{
		ID:          diagnosticSchemaID,
		Schema:      draft202012,
		Title:       "Reconify Engine diagnostic envelope v1",
		Description: "Versioned JSON diagnostics emitted by Reconify Engine commands.",
		OneOf: []*jsonschema.Schema{
			diagnostic.CloneSchemas(),
		},
		Defs: diagnostic.Defs,
	}, nil
}

// GenerateDiagnosticSchemaJSON returns the deterministic, pretty-printed
// schema document committed under schemas/.
func GenerateDiagnosticSchemaJSON() ([]byte, error) {
	s, err := GenerateDiagnosticSchema()
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal diagnostic schema: %w", err)
	}
	return append(b, '\n'), nil
}
