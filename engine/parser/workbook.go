package parser

import (
	"context"
	"fmt"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/xuri/excelize/v2"
)

// SheetInfo describes one worksheet of an XLSX/XLSM workbook.
type SheetInfo struct {
	// Name is the sheet name as shown on its tab.
	Name string
	// Index is the 1-based position of the sheet in the workbook.
	Index int
	// Visible is false for hidden and very hidden sheets.
	Visible bool
	// UsedRange is the sheet's stored dimension ("A1:H80"), or "" when the
	// sheet has no cells.
	UsedRange string
	// Rows and Columns are the last row and column of UsedRange, counted from
	// A1, so they are physical row and column numbers.
	Rows, Columns int
	// Preview holds the first physical rows of the sheet, row 1 first, empty
	// rows included. It is nil unless previewRows > 0.
	Preview [][]string
}

// InspectWorkbook lists the sheets of the workbook at filePath, in tab
// order, with the input limits on ctx applied. The used size comes from each
// sheet's stored dimension, read without loading the sheet. When previewRows
// is positive, up to that many leading rows of every sheet are read as raw
// cell text; each previewed row is checked against the column and cell
// limits.
func InspectWorkbook(ctx context.Context, filePath string, previewRows int) ([]SheetInfo, error) {
	limits := LimitsFromContext(ctx)
	f, _, err := openWorkbook(limits, "", filePath, config.ParserCfg{})
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	names := f.GetSheetList()
	sheets := make([]SheetInfo, 0, len(names))
	for i, name := range names {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		visible, err := f.GetSheetVisible(name)
		if err != nil {
			return nil, fmt.Errorf("%s: sheet %q: %w", filePath, name, err)
		}
		info := SheetInfo{Name: name, Index: i + 1, Visible: visible}
		dimension, err := f.GetSheetDimension(name)
		if err != nil {
			return nil, fmt.Errorf("%s: sheet %q: %w", filePath, name, err)
		}
		if previewRows > 0 {
			info.Preview, err = previewSheet(limits, f, filePath, name, previewRows)
			if err != nil {
				return nil, err
			}
		}
		info.UsedRange, info.Rows, info.Columns = usedSize(dimension, info.Preview)
		if staleDimension(info, previewRows) {
			// Some writers store "A1" whatever the sheet holds; Excel and
			// LibreOffice do not. Count the rows rather than report a wrong size.
			if info.UsedRange, info.Rows, info.Columns, err = countUsedRange(ctx, f, filePath, name); err != nil {
				return nil, err
			}
		}
		sheets = append(sheets, info)
	}
	return sheets, nil
}

// usedSize reads a sheet dimension. Excel stores "A1" for an empty sheet, so
// a one-cell dimension over an empty preview counts as no cells.
func usedSize(dimension string, preview [][]string) (string, int, int) {
	dimension = strings.TrimSpace(dimension)
	if dimension == "" {
		return "", 0, 0
	}
	end := dimension
	if _, after, ok := strings.Cut(dimension, ":"); ok {
		end = after
	}
	col, row, err := excelize.CellNameToCoordinates(strings.ReplaceAll(end, "$", ""))
	if err != nil {
		return dimension, 0, 0
	}
	if !strings.Contains(dimension, ":") && rowsEmpty(preview) {
		return "", 0, 0
	}
	return dimension, row, col
}

func rowsEmpty(rows [][]string) bool {
	for _, row := range rows {
		for _, cell := range row {
			if strings.TrimSpace(cell) != "" {
				return false
			}
		}
	}
	return true
}

// staleDimension reports a stored dimension that the preview contradicts: a
// sheet whose previewed cells reach past its stored used range.
func staleDimension(info SheetInfo, previewRows int) bool {
	if previewRows <= 0 {
		return false
	}
	for r, row := range info.Preview {
		for c := len(row) - 1; c >= 0; c-- {
			if strings.TrimSpace(row[c]) == "" {
				continue
			}
			if r+1 > info.Rows || c+1 > info.Columns {
				return true
			}
			break
		}
	}
	return false
}

// countUsedRange measures a sheet by streaming its rows.
func countUsedRange(ctx context.Context, f *excelize.File, filePath, sheet string) (string, int, int, error) {
	rows, err := f.Rows(sheet)
	if err != nil {
		return "", 0, 0, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	lastRow, lastCol, row := 0, 0, 0
	for rows.Next() {
		if ctx.Err() != nil {
			return "", 0, 0, ctx.Err()
		}
		row++
		record, err := rows.Columns()
		if err != nil {
			return "", 0, 0, fmt.Errorf("%s: sheet %q: row %d: %w", filePath, sheet, row, err)
		}
		for c := len(record) - 1; c >= 0; c-- {
			if record[c] != "" {
				lastRow, lastCol = row, max(lastCol, c+1)
				break
			}
		}
	}
	if err := rows.Error(); err != nil {
		return "", 0, 0, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	if lastRow == 0 {
		return "", 0, 0, nil
	}
	end, err := excelize.CoordinatesToCellName(lastCol, lastRow)
	if err != nil {
		return "", 0, 0, err
	}
	return "A1:" + end, lastRow, lastCol, nil
}

// previewSheet reads up to n leading rows of sheet. Trailing empty rows are
// dropped.
func previewSheet(limits InputLimits, f *excelize.File, filePath, sheet string, n int) ([][]string, error) {
	rows, err := f.Rows(sheet)
	if err != nil {
		return nil, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	var preview [][]string
	for len(preview) < n && rows.Next() {
		record, err := rows.Columns()
		if err != nil {
			return nil, fmt.Errorf("%s: sheet %q: row %d: %w", filePath, sheet, len(preview)+1, err)
		}
		if err := checkRecord(limits, "", filePath, int64(len(preview)+1), record); err != nil {
			return nil, err
		}
		preview = append(preview, record)
	}
	if err := rows.Error(); err != nil {
		return nil, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	for len(preview) > 0 && rowsEmpty(preview[len(preview)-1:]) {
		preview = preview[:len(preview)-1]
	}
	return preview, nil
}

// OpenWorkbook opens an XLSX/XLSM file with the input limits on ctx applied,
// the same way the parser does. The caller closes the returned file.
func OpenWorkbook(ctx context.Context, filePath string) (*excelize.File, error) {
	f, _, err := openWorkbook(LimitsFromContext(ctx), "", filePath, config.ParserCfg{})
	return f, err
}

// ResolveSheet returns the sheet a parser config reads: parser.sheet, or the
// first sheet. It fails when the named sheet does not exist.
func ResolveSheet(f *excelize.File, cfg config.ParserCfg) (string, error) {
	sheet, err := resolveSheet(f, cfg)
	if err != nil {
		return "", err
	}
	if idx, err := f.GetSheetIndex(sheet); err != nil || idx < 0 {
		return "", fmt.Errorf("sheet %q does not exist (sheets: %s)", sheet, strings.Join(quoteAll(f.GetSheetList()), ", "))
	}
	return sheet, nil
}

func quoteAll(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = fmt.Sprintf("%q", v)
	}
	return out
}

// CheckSheetRow applies the row-count, column, and cell limits on ctx to the
// 1-based physical row of a worksheet read without a header (every row
// counts toward max_rows).
func CheckSheetRow(ctx context.Context, filePath string, row int, record []string) error {
	return checkXLSXRow(LimitsFromContext(ctx), "", filePath, int64(row), record)
}
