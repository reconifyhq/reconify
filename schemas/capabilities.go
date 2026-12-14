// Package schemas exposes the published Reconify Engine schemas to the CLI
// and other local integrations.
package schemas

import _ "embed"

// CapabilitiesSchemaV1 is the stable identifier for the published Engine
// capabilities document.
const CapabilitiesSchemaV1 = "reconify.engine.capabilities.v1"

// Capabilities describes the implemented, agent-facing Engine surface.
type Capabilities struct {
	Schema           string                         `json:"schema"`
	ProtocolVersion  string                         `json:"protocol_version"`
	ProtocolVersions []string                       `json:"protocol_versions"`
	Engine           EngineCapabilities             `json:"engine"`
	Commands         map[string]CommandCapability   `json:"commands"`
	Formats          map[string]FormatCapability    `json:"formats"`
	Matching         MatchingCapabilities           `json:"matching"`
	ResultModes      []string                       `json:"result_modes"`
	Schemas          map[string]string              `json:"schemas"`
	ErrorCodes       map[string]ErrorCodeCapability `json:"error_codes"`
	ExitCodes        map[string]string              `json:"exit_codes"`
	// Limits lists the input safety limits, keyed by limit name (the key under
	// the reconify.yaml `limits` block, e.g. "max_rows" or "xlsx.max_sheets").
	Limits map[string]LimitCapability `json:"limits,omitempty"`
	// Parser describes source parser options beyond the column mapping keys
	// listed by `reconify config schema`.
	Parser *ParserCapabilities `json:"parser,omitempty"`
	// Inspect describes the optional parts of the file profile emitted by
	// `reconify inspect`.
	Inspect *InspectCapabilities `json:"inspect,omitempty"`
}

// InspectCapabilities describes what a file profile may report beyond its
// schema, file, format, scan, and columns.
type InspectCapabilities struct {
	// ProfileFields lists the optional top-level profile fields.
	ProfileFields []string `json:"profile_fields"`
	// SheetFields lists the fields of each sheets[] entry of a workbook.
	SheetFields []string `json:"sheet_fields"`
	// Layouts lists the layout hints a sheet or file may carry.
	Layouts []string `json:"layouts"`
	// WarningCodes lists the profile warning codes.
	WarningCodes []string `json:"warning_codes"`
}

// ParserCapabilities describes source parser behaviors an agent can select.
type ParserCapabilities struct {
	// AmountModes lists the supported ways to map a transaction amount.
	AmountModes []AmountModeCapability `json:"amount_modes"`
	// RowFilterOperators lists the operators accepted by parser.filter
	// conditions.
	RowFilterOperators []string `json:"row_filter_operators,omitempty"`
	// Delimiters lists the values accepted by parser.delimiter for csv
	// sources, comma (the default) first.
	Delimiters []string `json:"delimiters,omitempty"`
	// HeaderRow describes parser.header_row.
	HeaderRow *HeaderRowCapability `json:"header_row,omitempty"`
	// RefPattern describes optional extraction from parser.ref_col.
	RefPattern string `json:"ref_pattern,omitempty"`
	// InputTypes lists the parser.type values, the file extensions auto
	// detects as each, and whether the type needs a column mapping.
	InputTypes []InputTypeCapability `json:"input_types,omitempty"`
	// StatementFields lists the fields every bank statement type (ofx,
	// camt053, mt940) reads each entry into; their column mapping keys
	// default to these and may name any of them.
	StatementFields []string `json:"statement_fields,omitempty"`
}

// HeaderRowCapability describes parser.header_row: the 1-based physical row
// holding the column names.
type HeaderRowCapability struct {
	// Types lists the parser types that accept it.
	Types []string `json:"types"`
	// Default is the row used when it is unset.
	Default int `json:"default"`
	// Max is the largest accepted value.
	Max         int    `json:"max"`
	Description string `json:"description"`
}

// InputTypeCapability describes one parser.type value.
type InputTypeCapability struct {
	Type string `json:"type"`
	// Extensions are the file extensions parser.type auto reads as Type.
	Extensions []string `json:"extensions"`
	// ColumnMapping is "required" when the source must map date_col,
	// date_layout, and an amount, or "optional" when the format fixes them.
	ColumnMapping string `json:"column_mapping"`
	Description   string `json:"description"`
}

// AmountModeCapability describes one amount mapping mode and its config keys.
type AmountModeCapability struct {
	Mode        string   `json:"mode"`
	ConfigKeys  []string `json:"config_keys"`
	Signs       []string `json:"signs,omitempty"`
	Description string   `json:"description"`
}

// EngineCapabilities identifies the executable and the protocol it serves.
type EngineCapabilities struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// CommandCapability describes one command available to an agent or script.
type CommandCapability struct {
	Description string `json:"description"`
	Interactive bool   `json:"interactive"`
}

// FormatCapability describes the supported input/output properties for a
// command family. Optional fields are omitted for formats where they do not
// apply.
type FormatCapability struct {
	Formats                 []string `json:"formats"`
	Default                 string   `json:"default"`
	StreamingFormats        []string `json:"streaming_formats,omitempty"`
	AuditCompatible         []string `json:"audit_compatible,omitempty"`
	DeterministicCompatible []string `json:"deterministic_compatible,omitempty"`
}

// MatchingCapabilities describes the configured matching pipeline options.
type MatchingCapabilities struct {
	Passes        []MatchingPass `json:"passes"`
	DefaultPasses []string       `json:"default_passes"`
	GroupKeys     []string       `json:"group_keys"`
}

// MatchingPass describes one supported reconciliation strategy.
type MatchingPass struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Cardinality string   `json:"cardinality"`
	Requires    []string `json:"requires,omitempty"`
	GroupBy     []string `json:"group_by,omitempty"`
}

// ErrorCodeCapability maps a granular diagnostic code to its legacy CLI
// compatibility code and process exit code.
type ErrorCodeCapability struct {
	Category    string `json:"category"`
	LegacyCode  string `json:"legacy_code"`
	ExitCode    int    `json:"exit_code"`
	Description string `json:"description"`
}

// LimitCapability describes one input safety limit. A breach fails with the
// INPUT_LIMIT_EXCEEDED diagnostic. AgentDefault is applied only under --agent
// and only when neither the config nor the flag sets the limit; 0 means no
// default. An explicit 0 in the config or flag disables the limit.
type LimitCapability struct {
	ConfigKey    string `json:"config_key"`
	Flag         string `json:"flag"`
	Description  string `json:"description"`
	AgentDefault int64  `json:"agent_default"`
}

//go:generate go run ../cmd/generate-capabilities-schema -output reconify.engine.capabilities.v1.json

// capabilitiesSchemaV1 is the checked-in schema served by the CLI.
//
//go:embed reconify.engine.capabilities.v1.json
var capabilitiesSchemaV1 []byte

// CapabilitiesV1 returns a copy of the published capabilities schema document.
func CapabilitiesV1() []byte {
	return append([]byte(nil), capabilitiesSchemaV1...)
}
