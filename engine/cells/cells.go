// Package cells reads one worksheet of an XLSX/XLSM workbook as a grid of
// cells, without interpreting it as transactions. It backs `reconify cells`
// and the read_cells MCP tool, for reports whose layout parse cannot read:
// a P&L, a balance sheet, a trial balance, a budget.
//
// The read is deterministic and bounded. The workbook is opened with the
// input limits on the context, every row of the sheet is checked against the
// row, column, and cell limits, and at most Options.MaxCells cells are
// returned. Formulas are never evaluated: a cell reports the value cached in
// the file, if any.
package cells

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/xuri/excelize/v2"
)

// DefaultMaxCells bounds the cells returned when Options.MaxCells is 0.
const DefaultMaxCells = 10000

// MaxMaxCells is the largest accepted Options.MaxCells.
const MaxMaxCells = 1_000_000

// Options selects what Read returns.
type Options struct {
	// Sheet is the worksheet to read; empty for the first sheet.
	Sheet string
	// Range limits the read to an A1 range ("A1:H80", or one cell); empty
	// for the whole used range.
	Range string
	// MaxCells bounds the non-empty cells returned; 0 means
	// DefaultMaxCells. A range holding more is truncated, not rejected.
	MaxCells int
}

// area is an inclusive rectangle of 1-based columns and rows.
type area struct{ c1, r1, c2, r2 int }

func (a area) empty() bool { return a.c1 > a.c2 || a.r1 > a.r2 }

func (a area) ref() string {
	if a.empty() {
		return ""
	}
	start, _ := excelize.CoordinatesToCellName(a.c1, a.r1)
	end, _ := excelize.CoordinatesToCellName(a.c2, a.r2)
	return start + ":" + end
}

func (a area) intersect(b area) area {
	return area{max(a.c1, b.c1), max(a.r1, b.r1), min(a.c2, b.c2), min(a.r2, b.r2)}
}

func (a area) contains(c, r int) bool {
	return c >= a.c1 && c <= a.c2 && r >= a.r1 && r <= a.r2
}

// ParseRange reads an A1 range ("B2:H80", "$B$2:$H$80", or a single cell).
// The corners may be given in any order.
func ParseRange(ref string) (c1, r1, c2, r2 int, err error) {
	a, err := parseArea(ref)
	return a.c1, a.r1, a.c2, a.r2, err
}

func parseArea(ref string) (area, error) {
	ref = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(ref), "$", ""))
	start, end, ok := strings.Cut(ref, ":")
	if !ok {
		end = start
	}
	c1, r1, err := excelize.CellNameToCoordinates(start)
	if err != nil {
		return area{}, fmt.Errorf("invalid range %q: want A1 notation such as A1:H80", ref)
	}
	c2, r2, err := excelize.CellNameToCoordinates(end)
	if err != nil {
		return area{}, fmt.Errorf("invalid range %q: want A1 notation such as A1:H80", ref)
	}
	return area{min(c1, c2), min(r1, r2), max(c1, c2), max(r1, r2)}, nil
}

// Read returns the cells of one worksheet of the workbook at filePath. The
// input limits on ctx apply; a breach is a *parser.LimitError.
func Read(ctx context.Context, filePath string, opts Options) (schemas.Cells, error) {
	format, err := parser.ResolveParserType(filePath, config.ParserCfg{})
	if err != nil {
		return schemas.Cells{}, err
	}
	if format != "xlsx" {
		return schemas.Cells{}, fmt.Errorf("cells reads .xlsx and .xlsm workbooks; %q is read as %s (use inspect or parse)", filePath, format)
	}
	maxCells := opts.MaxCells
	if maxCells == 0 {
		maxCells = DefaultMaxCells
	}
	if maxCells < 0 || maxCells > MaxMaxCells {
		return schemas.Cells{}, fmt.Errorf("max cells must be between 1 and %d (got %d)", MaxMaxCells, opts.MaxCells)
	}
	var want *area
	if strings.TrimSpace(opts.Range) != "" {
		a, err := parseArea(opts.Range)
		if err != nil {
			return schemas.Cells{}, err
		}
		want = &a
	}

	f, err := parser.OpenWorkbook(ctx, filePath)
	if err != nil {
		return schemas.Cells{}, err
	}
	defer func() {
		_ = f.Close()
	}()
	sheet, err := parser.ResolveSheet(f, config.ParserCfg{Sheet: opts.Sheet})
	if err != nil {
		return schemas.Cells{}, fmt.Errorf("%s: %w", filePath, err)
	}
	r := &reader{ctx: ctx, f: f, file: filePath, sheet: sheet, formats: map[int]numberFormat{}}
	if props, err := f.GetWorkbookProps(); err == nil && props.Date1904 != nil {
		r.date1904 = *props.Date1904
	}
	return r.read(want, maxCells)
}

type reader struct {
	ctx      context.Context
	f        *excelize.File
	file     string
	sheet    string
	date1904 bool
	formats  map[int]numberFormat
}

// sheetShape is what one streaming pass over the sheet learns.
type sheetShape struct {
	// cells[r-1] is the number of cells stored on row r, counting formula
	// and styled cells that read as empty.
	cells  []int
	hidden []int
	used   area
}

// scan streams every row of the sheet, applying the input limits, and
// measures it. Merged ranges extend the used range.
func (r *reader) scan(merges []merge) (sheetShape, error) {
	rows, err := r.f.Rows(r.sheet)
	if err != nil {
		return sheetShape{}, fmt.Errorf("%s: sheet %q: %w", r.file, r.sheet, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	shape := sheetShape{used: area{1, 1, 0, 0}}
	row := 0
	for rows.Next() {
		if err := r.ctx.Err(); err != nil {
			return sheetShape{}, err
		}
		row++
		record, err := rows.Columns(excelize.Options{RawCellValue: true})
		if err != nil {
			return sheetShape{}, fmt.Errorf("%s: sheet %q: row %d: %w", r.file, r.sheet, row, err)
		}
		if err := parser.CheckSheetRow(r.ctx, r.file, row, record); err != nil {
			return sheetShape{}, err
		}
		shape.cells = append(shape.cells, len(record))
		if len(record) > 0 {
			shape.used.r2 = row
			shape.used.c2 = max(shape.used.c2, len(record))
		}
		if rows.GetRowOpts().Hidden {
			shape.hidden = append(shape.hidden, row)
		}
	}
	if err := rows.Error(); err != nil {
		return sheetShape{}, fmt.Errorf("%s: sheet %q: %w", r.file, r.sheet, err)
	}
	for _, m := range merges {
		shape.used.c2 = max(shape.used.c2, m.c2)
		shape.used.r2 = max(shape.used.r2, m.r2)
	}
	return shape, nil
}

type merge struct {
	area
	ref string
}

func (r *reader) merges() ([]merge, error) {
	cells, err := r.f.GetMergeCells(r.sheet, true)
	if err != nil {
		return nil, fmt.Errorf("%s: sheet %q: merged cells: %w", r.file, r.sheet, err)
	}
	merges := make([]merge, 0, len(cells))
	for _, mc := range cells {
		a, err := parseArea(mc.GetStartAxis() + ":" + mc.GetEndAxis())
		if err != nil {
			continue
		}
		merges = append(merges, merge{area: a, ref: a.ref()})
	}
	sort.Slice(merges, func(i, j int) bool {
		if merges[i].r1 != merges[j].r1 {
			return merges[i].r1 < merges[j].r1
		}
		return merges[i].c1 < merges[j].c1
	})
	return merges, nil
}

func (r *reader) read(want *area, maxCells int) (schemas.Cells, error) {
	doc := schemas.Cells{
		Schema: schemas.CellsSchemaV1, File: r.file, Sheet: r.sheet, Sheets: r.f.GetSheetList(),
		MaxCells: maxCells, Rows: []schemas.CellRow{}, Merged: []schemas.MergedRange{},
		HiddenRows: []int{}, HiddenColumns: []string{},
	}
	merges, err := r.merges()
	if err != nil {
		return schemas.Cells{}, err
	}
	shape, err := r.scan(merges)
	if err != nil {
		return schemas.Cells{}, err
	}
	if shape.used.empty() {
		return doc, nil
	}
	doc.UsedRange = shape.used.ref()
	read := shape.used
	if want != nil {
		read = read.intersect(*want)
	}
	if read.empty() {
		return doc, nil
	}
	doc.Range = read.ref()

	for _, row := range shape.hidden {
		if row >= read.r1 && row <= read.r2 {
			doc.HiddenRows = append(doc.HiddenRows, row)
		}
	}
	for c := read.c1; c <= read.c2; c++ {
		name, err := excelize.ColumnNumberToName(c)
		if err != nil {
			return schemas.Cells{}, err
		}
		visible, err := r.f.GetColVisible(r.sheet, name)
		if err != nil {
			return schemas.Cells{}, fmt.Errorf("%s: sheet %q: column %s: %w", r.file, r.sheet, name, err)
		}
		if !visible {
			doc.HiddenColumns = append(doc.HiddenColumns, name)
		}
	}

	var overlapping []merge
	for _, m := range merges {
		if !m.intersect(read).empty() {
			overlapping = append(overlapping, m)
		}
	}
	for _, m := range overlapping {
		anchor, _ := excelize.CoordinatesToCellName(m.c1, m.r1)
		cell, ok, err := r.cell(anchor)
		if err != nil {
			return schemas.Cells{}, err
		}
		value := ""
		if ok {
			value = cell.Value
		}
		doc.Merged = append(doc.Merged, schemas.MergedRange{Range: m.ref, Value: value})
	}

	for row := read.r1; row <= read.r2 && !doc.Truncated; row++ {
		if err := r.ctx.Err(); err != nil {
			return schemas.Cells{}, err
		}
		last := 0
		if row <= len(shape.cells) {
			last = shape.cells[row-1]
		}
		var cells []schemas.Cell
		for col := read.c1; col <= min(read.c2, last); col++ {
			if covered(overlapping, col, row) {
				continue
			}
			ref, _ := excelize.CoordinatesToCellName(col, row)
			cell, ok, err := r.cell(ref)
			if err != nil {
				return schemas.Cells{}, err
			}
			if !ok {
				continue
			}
			if doc.CellCount == maxCells {
				doc.Truncated, doc.TruncatedAt = true, ref
				break
			}
			if cell.Type == schemas.CellTypeEmpty {
				doc.FormulasWithoutValues++
			}
			cells = append(cells, cell)
			doc.CellCount++
		}
		if len(cells) > 0 {
			doc.Rows = append(doc.Rows, schemas.CellRow{Row: row, Cells: cells})
		}
	}
	if doc.FormulasWithoutValues > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d formula cells have no cached value: the workbook was saved by a tool that does not calculate, and formulas are not evaluated. Open and save it in a spreadsheet application to store the values.", doc.FormulasWithoutValues))
	}
	return doc, nil
}

// covered reports whether a cell lies inside a merged range other than at
// its top-left corner. excelize reports the corner's value for every cell
// of the range, so the others are skipped.
func covered(merges []merge, col, row int) bool {
	for _, m := range merges {
		if m.contains(col, row) && (col != m.c1 || row != m.r1) {
			return true
		}
	}
	return false
}

// cell reads one cell; ok is false when it holds neither a value nor a
// formula.
func (r *reader) cell(ref string) (schemas.Cell, bool, error) {
	wrap := func(err error) error { return fmt.Errorf("%s: sheet %q: cell %s: %w", r.file, r.sheet, ref, err) }
	formula, err := r.f.GetCellFormula(r.sheet, ref)
	if err != nil {
		return schemas.Cell{}, false, wrap(err)
	}
	raw, err := r.f.GetCellValue(r.sheet, ref, excelize.Options{RawCellValue: true})
	if err != nil {
		return schemas.Cell{}, false, wrap(err)
	}
	if raw == "" && formula == "" {
		return schemas.Cell{}, false, nil
	}
	kind, err := r.f.GetCellType(r.sheet, ref)
	if err != nil {
		return schemas.Cell{}, false, wrap(err)
	}
	styleID, err := r.f.GetCellStyle(r.sheet, ref)
	if err != nil {
		return schemas.Cell{}, false, wrap(err)
	}
	format := r.numberFormat(styleID)
	cell := schemas.Cell{Ref: ref, Formula: formula, NumberFormat: format.code, Value: raw}
	switch {
	case raw == "":
		cell.Type = schemas.CellTypeEmpty
	case kind == excelize.CellTypeBool:
		cell.Type = schemas.CellTypeBool
		cell.Value = strconv.FormatBool(raw == "1" || strings.EqualFold(raw, "true"))
	case kind == excelize.CellTypeError:
		cell.Type = schemas.CellTypeError
	case kind == excelize.CellTypeSharedString, kind == excelize.CellTypeInlineString, kind == excelize.CellTypeFormula:
		cell.Type = schemas.CellTypeText
	case kind == excelize.CellTypeDate:
		cell.Type = schemas.CellTypeDate
	default:
		serial, err := strconv.ParseFloat(raw, 64)
		switch {
		case err != nil:
			cell.Type = schemas.CellTypeText
		case format.date:
			cell.Type = schemas.CellTypeDate
			if t, err := excelize.ExcelDateToTime(serial, r.date1904); err == nil {
				cell.Value = isoDate(t)
			} else {
				cell.Type = schemas.CellTypeNumber
			}
		default:
			cell.Type = schemas.CellTypeNumber
		}
	}
	if cell.Type != schemas.CellTypeEmpty {
		display, err := r.f.GetCellValue(r.sheet, ref)
		if err != nil {
			return schemas.Cell{}, false, wrap(err)
		}
		if display != cell.Value && display != raw {
			cell.Display = display
		}
	}
	return cell, true, nil
}

// isoDate writes a date, with its time when it has one.
func isoDate(t time.Time) string {
	t = t.Round(time.Second)
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02T15:04:05")
}

type numberFormat struct {
	code string
	date bool
}

func (r *reader) numberFormat(styleID int) numberFormat {
	if format, ok := r.formats[styleID]; ok {
		return format
	}
	var format numberFormat
	if style, err := r.f.GetStyle(styleID); err == nil && style != nil {
		switch {
		case style.CustomNumFmt != nil:
			format.code = *style.CustomNumFmt
			format.date = isDateCode(format.code)
		default:
			format.code = builtInFormats[style.NumFmt]
			format.date = isBuiltInDate(style.NumFmt)
		}
	}
	if strings.EqualFold(format.code, "general") {
		format.code = ""
	}
	r.formats[styleID] = format
	return format
}

// builtInFormats are the number formats ECMA-376 fixes by ID (part 1,
// 18.8.30); IDs 27-36 and 50-81 depend on the locale and are not listed.
var builtInFormats = map[int]string{
	0: "General", 1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00",
	9: "0%", 10: "0.00%", 11: "0.00E+00", 12: "# ?/?", 13: "# ??/??",
	14: "mm-dd-yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy",
	18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm",
	37: "#,##0 ;(#,##0)", 38: "#,##0 ;[Red](#,##0)", 39: "#,##0.00;(#,##0.00)", 40: "#,##0.00;[Red](#,##0.00)",
	45: "mm:ss", 46: "[h]:mm:ss", 47: "mmss.0", 48: "##0.0E+0", 49: "@",
}

// isBuiltInDate reports the built-in IDs that format dates and times,
// locale-dependent ones included.
func isBuiltInDate(id int) bool {
	return (id >= 14 && id <= 22) || (id >= 27 && id <= 36) || (id >= 45 && id <= 47) || (id >= 50 && id <= 58)
}

// isDateCode reports whether a custom number format code formats a date or
// time: its first section, without quoted text, escapes, and bracketed
// colors or locales, holds a date or time token and no digit placeholder.
func isDateCode(code string) bool {
	section, _, _ := strings.Cut(code, ";")
	var b strings.Builder
	quoted, bracket := false, false
	for i := 0; i < len(section); i++ {
		ch := section[i]
		switch {
		case quoted:
			quoted = ch != '"'
		case bracket:
			bracket = ch != ']'
		case ch == '"':
			quoted = true
		case ch == '[':
			bracket = true
		case ch == '\\' || ch == '_' || ch == '*':
			i++
		default:
			b.WriteByte(ch)
		}
	}
	plain := strings.ToLower(b.String())
	if strings.ContainsAny(plain, "0#?") || plain == "general" {
		return false
	}
	return strings.ContainsAny(plain, "ydhs") || strings.Contains(plain, "m")
}
