package schema

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	engineSchemas "github.com/reconifyhq/reconify/schemas"
)

const duplicatesSchemaID = "urn:reconify:engine:duplicates:v1"

// GenerateDuplicatesSchema constructs the published schema for the
// reconify duplicates report.
func GenerateDuplicatesSchema() (*jsonschema.Schema, error) {
	report, err := jsonschema.For[engineSchemas.Duplicates](nil)
	if err != nil {
		return nil, fmt.Errorf("reflect duplicates schema: %w", err)
	}
	report.ID, report.Schema = "", ""
	report.Defs = ensureDefs(report.Defs)
	definition := report
	if report.Ref != "" {
		definition = report.Defs["Duplicates"]
	}
	if definition == nil || definition.Properties["schema"] == nil {
		return nil, fmt.Errorf("reflected Duplicates schema has no schema property")
	}
	definition.Properties["schema"].Const = jsonschema.Ptr[any](engineSchemas.DuplicatesSchemaV1)
	// The report never emits null: absent rules and warnings are omitted.
	if rules := definition.Properties["rules"]; rules != nil {
		for _, name := range []string{"exact", "fuzzy"} {
			if rule := rules.Properties[name]; rule != nil {
				rule.Types, rule.Type = nil, "object"
			}
		}
	}
	if warnings := definition.Properties["warnings"]; warnings != nil {
		warnings.Types, warnings.Type = nil, "array"
	}
	groups := definition.Properties["groups"]
	if groups == nil || groups.Items == nil {
		return nil, fmt.Errorf("reflected Duplicates schema has no groups items")
	}
	groups.Types, groups.Type = nil, "array"
	group := groups.Items
	if group.Ref != "" {
		group = report.Defs[strings.TrimPrefix(group.Ref, "#/$defs/")]
	}
	if group == nil || group.Properties["rule"] == nil {
		return nil, fmt.Errorf("reflected Duplicates schema has no group rule property")
	}
	group.Properties["rule"].Enum = []any{engineSchemas.DuplicateRuleExactKey, engineSchemas.DuplicateRuleFuzzy}
	if transactions := group.Properties["transactions"]; transactions != nil {
		transactions.Types, transactions.Type = nil, "array"
	}
	return &jsonschema.Schema{
		ID:          duplicatesSchemaID,
		Schema:      draft202012,
		Title:       "Reconify Engine duplicates v1",
		Description: "Versioned report emitted by reconify duplicates: groups of rows in one source that look like the same payment.",
		OneOf:       []*jsonschema.Schema{report.CloneSchemas()},
		Defs:        report.Defs,
	}, nil
}

// GenerateDuplicatesSchemaJSON returns the deterministic schema artifact.
func GenerateDuplicatesSchemaJSON() ([]byte, error) {
	schema, err := GenerateDuplicatesSchema()
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal duplicates schema: %w", err)
	}
	return append(data, '\n'), nil
}
