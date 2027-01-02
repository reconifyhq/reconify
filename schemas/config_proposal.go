package schemas

import _ "embed"

// ConfigProposalSchemaV1 is the stable identifier emitted by config infer.
const ConfigProposalSchemaV1 = "reconify.engine.config-proposal.v1"

// ConfigProposal is a deterministic, non-interactive reconify.yaml proposal.
type ConfigProposal struct {
	Schema       string           `json:"schema"`
	Status       string           `json:"status"`
	Sources      []InferredSource `json:"sources"`
	ProposedYAML string           `json:"proposed_yaml"`
	Reasons      []string         `json:"reasons,omitempty"`
	// Warnings never block a ready status; they flag facts a caller may want
	// to confirm with the user before relying on the proposal.
	Warnings []ProposalWarning `json:"warnings,omitempty"`
}

// ProposalWarningSmallSample is the warning code for a source that was read
// in full but has fewer rows than the inference sample target.
const ProposalWarningSmallSample = "small_sample"

// ProposalWarningDateLayoutTie is the warning code for a date column whose
// every sampled value reads equally under several layouts (all days 12 or
// less), when evidence from the other file or the row order chose one.
const ProposalWarningDateLayoutTie = "date_layout_tie"

// ProposalWarning is a non-blocking note about one source of a proposal.
type ProposalWarning struct {
	Code    string `json:"code"`
	Source  string `json:"source"`
	Message string `json:"message"`
	// SuccessfulRows and TargetRows carry the row counts of a small_sample
	// warning: the rows confidence was judged on, and the sample target.
	SuccessfulRows int `json:"successful_rows,omitempty"`
	TargetRows     int `json:"target_rows,omitempty"`
	// Column and DateLayouts carry a date_layout_tie warning: the date
	// column and the layouts that read it equally. The chosen one is the
	// source's parser.date_layout in proposed_yaml.
	Column      string   `json:"column,omitempty"`
	DateLayouts []string `json:"date_layouts,omitempty"`
}

// InferredSource describes one source file and its proposed mappings.
type InferredSource struct {
	Name string `json:"name"`
	// File is the path written to the source's file_pattern: as given, or
	// relative to the --out directory.
	File   string `json:"file"`
	Format string `json:"format"`
	// Sheet is the worksheet proposed as parser.sheet for a workbook with
	// several sheets: the one that holds the transactions.
	Sheet string `json:"sheet,omitempty" jsonschema:"Worksheet proposed as parser.sheet, for a workbook with several sheets."`
	// SheetCandidates lists the sheets that each hold transactions with
	// ready mappings, when there are several; the proposal then needs input.
	SheetCandidates []string `json:"sheet_candidates,omitempty" jsonschema:"Sheets that each hold transactions with ready mappings, when there are several. The proposal needs input: set parser.sheet to one of them."`
	// HeaderRow is the header row proposed as parser.header_row, when the
	// header is not row 1.
	HeaderRow  int                 `json:"header_row,omitempty" jsonschema:"Header row proposed as parser.header_row, when it is not row 1."`
	Validation InferenceValidation `json:"validation"`
	Mappings   []InferredRole      `json:"mappings"`
	// Currency is the ISO 4217 code of the source when its amount column
	// carries a currency symbol or code on every sampled row and they all
	// agree. A symbol several currencies share, such as "$", is reported as
	// written. Sources whose amounts carry no symbol omit it. It is
	// informational: set parser.currency to state the currency.
	Currency string `json:"currency,omitempty"`
}

// InferenceValidation summarizes the bounded parsing validation scan.
type InferenceValidation struct {
	RowsScanned     int  `json:"rows_scanned"`
	SuccessfulRows  int  `json:"successful_rows"`
	ParseErrorCount int  `json:"parse_error_count"`
	Truncated       bool `json:"truncated"`
}

// InferredRole describes a selected column and ranked alternatives for a role.
type InferredRole struct {
	Role         string             `json:"role"`
	Column       string             `json:"column"`
	Confidence   float64            `json:"confidence"`
	Lead         float64            `json:"lead"`
	Ready        bool               `json:"ready"`
	Alternatives []MappingCandidate `json:"alternatives"`
	Reasons      []string           `json:"reasons,omitempty"`
}

// MappingCandidate is one column candidate for an inferred role.
type MappingCandidate struct {
	Column     string  `json:"column"`
	Confidence float64 `json:"confidence"`
}

//go:generate go run ../cmd/generate-config-proposal-schema -output reconify.engine.config-proposal.v1.json

//go:embed reconify.engine.config-proposal.v1.json
var configProposalSchemaV1 []byte

// ConfigProposalV1 returns a copy of the published config proposal schema.
func ConfigProposalV1() []byte { return append([]byte(nil), configProposalSchemaV1...) }
