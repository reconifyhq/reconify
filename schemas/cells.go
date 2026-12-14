package schemas

import _ "embed"

// CellsSchemaV1 is the stable identifier for the document emitted by
// `reconify cells`.
const CellsSchemaV1 = "reconify.engine.cells.v1"

// Cell types.
const (
	CellTypeNumber = "number"
	CellTypeDate   = "date"
	CellTypeText   = "text"
	CellTypeBool   = "bool"
	CellTypeError  = "error"
	// CellTypeEmpty is a formula cell saved without a cached value: the
	// workbook was written by a tool that does not calculate, and formulas
	// are never evaluated here.
	CellTypeEmpty = "empty"
)

// CellTypes lists every cell type, for the published schema.
var CellTypes = []string{CellTypeNumber, CellTypeDate, CellTypeText, CellTypeBool, CellTypeError, CellTypeEmpty}

// Cells is a bounded, uninterpreted read of one worksheet: every non-empty
// cell of a range with its cached value, formula, number format, and type,
// plus the merged ranges and hidden rows and columns. It suits reports that
// are not one transaction per row (a P&L, a balance sheet, a trial balance,
// a budget). Formulas are not evaluated.
type Cells struct {
	Schema string `json:"schema"`
	File   string `json:"file"`
	// Sheet is the worksheet read; Sheets lists every sheet in tab order.
	Sheet  string   `json:"sheet"`
	Sheets []string `json:"sheets" jsonschema:"Every worksheet of the workbook, in tab order."`
	// UsedRange is the extent of the sheet's cells, from A1; "" when the
	// sheet is empty.
	UsedRange string `json:"used_range" jsonschema:"Extent of the sheet's cells from A1 (A1:H80); empty for an empty sheet."`
	// Range is the part of the used range that was read: the requested
	// range clipped to the used range, or the whole used range.
	Range string `json:"range" jsonschema:"Range read: the requested range clipped to the used range, or the used range. Empty when nothing is left to read."`
	// MaxCells bounds the cells returned; CellCount is how many were.
	MaxCells  int `json:"max_cells"`
	CellCount int `json:"cell_count"`
	// Truncated is true when the range holds more than MaxCells cells.
	// TruncatedAt is then the first cell not returned: read on with a range
	// that starts at its row.
	Truncated   bool   `json:"truncated"`
	TruncatedAt string `json:"truncated_at,omitempty" jsonschema:"First cell not returned when truncated; read on with --range starting at its row."`
	// Rows lists the rows of Range that hold at least one cell, top to
	// bottom.
	Rows []CellRow `json:"rows"`
	// Merged lists the merged ranges that overlap Range, each once, with
	// the value of its top-left cell. Only that cell appears in Rows.
	Merged []MergedRange `json:"merged"`
	// HiddenRows and HiddenColumns list the hidden rows and columns of
	// Range.
	HiddenRows    []int    `json:"hidden_rows"`
	HiddenColumns []string `json:"hidden_columns"`
	// FormulasWithoutValues counts formula cells saved without a cached
	// value (type "empty"). Values are never computed: open and save the
	// workbook in a spreadsheet application to store them.
	FormulasWithoutValues int `json:"formulas_without_values" jsonschema:"Formula cells saved without a cached value (type empty). Formulas are not evaluated; save the workbook from a spreadsheet application to store values."`
	// Notes explain anything a reader should know about the values.
	Notes []string `json:"notes,omitempty"`
}

// CellRow is one physical row and its non-empty cells, left to right.
type CellRow struct {
	Row   int    `json:"row" jsonschema:"1-based physical row."`
	Cells []Cell `json:"cells"`
}

// Cell is one cell's stored content.
type Cell struct {
	// Ref is the A1 reference.
	Ref string `json:"ref"`
	// Type is number, date, text, bool, error, or empty (a formula saved
	// without a cached value).
	Type string `json:"type"`
	// Value is the cached value as stored: numbers in full precision with a
	// "." decimal point, dates as ISO 8601 (2026-01-31, or 2026-01-31T14:30:00
	// with a time), booleans as true or false, errors as written (#DIV/0!).
	Value string `json:"value" jsonschema:"Cached value: numbers in full precision with a . decimal point, dates as ISO 8601, booleans as true or false, errors as written (#DIV/0!). Empty for type empty."`
	// Display is the value as the number format shows it, when it differs.
	Display string `json:"display,omitempty" jsonschema:"The value formatted by its number format (12,000.50), when it differs from value."`
	// Formula is the formula without its leading "=", when there is one.
	Formula string `json:"formula,omitempty"`
	// NumberFormat is the number format code, omitted for General.
	NumberFormat string `json:"number_format,omitempty"`
}

// MergedRange is one merged range and the value of its top-left cell.
type MergedRange struct {
	Range string `json:"range"`
	Value string `json:"value"`
}

//go:generate go run ../cmd/generate-cells-schema -output reconify.engine.cells.v1.json

// cellsSchemaV1 is the checked-in schema served by the CLI.
//
//go:embed reconify.engine.cells.v1.json
var cellsSchemaV1 []byte

// CellsV1 returns a copy of the published cells schema document.
func CellsV1() []byte {
	return append([]byte(nil), cellsSchemaV1...)
}
