package profile

import (
	"strconv"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

const (
	// headerSearchRows is how many leading rows may hold the header. Title
	// blocks above a table are a handful of lines.
	headerSearchRows = 30
	// headerProbeRows is how many non-blank rows under a candidate header
	// are typed to decide whether it is one.
	headerProbeRows = 10
	// sheetPreviewRows is how many leading rows of each worksheet are read
	// to find its header and layout.
	sheetPreviewRows = 100
	// previewRecords bounds the records of a delimited sample split per
	// candidate delimiter while looking for the header.
	previewRecords = headerSearchRows + headerProbeRows
)

// Layout hints reported per sheet and file.
const (
	// LayoutTable is a header row with a date and an amount column under it:
	// one transaction per row, which parse reads.
	LayoutTable = "table"
	// LayoutReport has amounts but no date column: line items down the
	// side, periods or totals across (a P&L, balance sheet, trial balance,
	// budget). Read it as cells.
	LayoutReport = "report"
)

// previewRow is one physical row of a file preview.
type previewRow struct {
	num   int
	cells []string
}

func gridRows(grid [][]string) []previewRow {
	rows := make([]previewRow, len(grid))
	for i, cells := range grid {
		rows[i] = previewRow{num: i + 1, cells: cells}
	}
	return rows
}

func recordRows(records []parser.SampleRecord) []previewRow {
	rows := make([]previewRow, len(records))
	for i, record := range records {
		rows[i] = previewRow{num: record.Line, cells: record.Fields}
	}
	return rows
}

func width(cells []string) int {
	n := 0
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			n++
		}
	}
	return n
}

// below returns up to headerProbeRows non-blank rows after rows[i].
func below(rows []previewRow, i int) []previewRow {
	var out []previewRow
	for _, row := range rows[i+1:] {
		if len(out) == headerProbeRows {
			break
		}
		if width(row.cells) > 0 {
			out = append(out, row)
		}
	}
	return out
}

// detectHeaderRow returns the physical row of the header among the leading
// rows of a file, or 1 when nothing above row 1 can be ruled out.
//
// The header is the first row with at least two non-empty cells, wider than
// every row above it, where some column of the rows under it reads
// consistently as dates or amounts while its header cell does not read as the
// same type. Rows above it (titles, an account number, a period, blank lines)
// are narrower by construction. When no row qualifies that way and row 1
// holds at most one cell (a title), the first row of two or more cells that
// the rows under it do not outgrow is taken: a report's header of years
// ("Poste", "2025", "2026") types like its amounts.
func detectHeaderRow(rows []previewRow) int {
	limit := min(len(rows), headerSearchRows)
	for i := 0; i < limit; i++ {
		if typedHeader(rows, i) {
			return rows[i].num
		}
	}
	if len(rows) == 0 || (rows[0].num == 1 && width(rows[0].cells) >= 2) {
		return 1
	}
	for i := 0; i < limit; i++ {
		w := width(rows[i].cells)
		if w < 2 {
			continue
		}
		under := below(rows, i)
		if len(under) > 0 && !outgrown(under, w) {
			return rows[i].num
		}
	}
	return 1
}

// outgrown reports whether more than a fifth of rows are wider than w.
func outgrown(rows []previewRow, w int) bool {
	wider := 0
	for _, row := range rows {
		if width(row.cells) > w {
			wider++
		}
	}
	return wider*5 > len(rows)
}

func typedHeader(rows []previewRow, i int) bool {
	candidate := rows[i].cells
	w := width(candidate)
	if w < 2 {
		return false
	}
	for _, above := range rows[:i] {
		if width(above.cells) >= w {
			return false
		}
	}
	under := below(rows, i)
	if len(under) == 0 || outgrown(under, w) {
		return false
	}
	for col, name := range candidate {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		headerKind := cellKind(name)
		filled := 0
		kinds := map[string]int{}
		for _, row := range under {
			if col >= len(row.cells) {
				continue
			}
			v := strings.TrimSpace(row.cells[col])
			if v == "" {
				continue
			}
			filled++
			kinds[cellKind(v)]++
		}
		if filled == 0 || filled*2 < len(under) {
			continue
		}
		for _, kind := range []string{typeDate, typeAmount} {
			if kind != headerKind && kinds[kind]*5 >= filled*4 {
				return true
			}
		}
	}
	return false
}

// cellKind classifies one trimmed value as a date, an amount, or neither
// (""), with the same layouts and number formats the column profile uses.
func cellKind(v string) string {
	for _, layout := range dateLayouts {
		if _, err := time.Parse(layout, v); err == nil {
			return typeDate
		}
	}
	stripped, _, _ := parser.SplitCurrency(v)
	for _, combo := range amountCombos {
		if !plausibleGrouping(stripped, combo) {
			continue
		}
		if _, err := parser.ParseAmount(stripped, combo.decimal, combo.thousands, 1); err == nil {
			return typeAmount
		}
	}
	return ""
}

// csvLayout returns the delimiter and header row a delimited file is
// profiled with. Explicit values in cfg win. Otherwise the delimiter is
// detected from the first lines as before; when that finds no consistent
// split (title lines above the header are one field wide whatever the
// separator), each candidate separator is tried on the lines from the header
// it implies, and the best split wins.
func csvLayout(filePath string, cfg config.ParserCfg) (rune, int, error) {
	sample, err := parser.ReadDelimitedSample(filePath)
	if err != nil {
		return 0, 0, err
	}
	var delim rune
	if cfg.Delimiter != "" {
		if delim, err = parser.ResolveDelimiter(filePath, cfg); err != nil {
			return 0, 0, err
		}
	}
	if cfg.HeaderRow > 0 {
		if delim == 0 {
			delim = parser.DetectDelimiterSample(parser.SampleFromLine(sample, cfg.HeaderRow))
		}
		return delim, cfg.HeaderRow, nil
	}
	headerOf := func(d rune) int {
		return detectHeaderRow(recordRows(parser.SampleRecords(sample, d, previewRecords)))
	}
	if delim != 0 {
		return delim, headerOf(delim), nil
	}
	detected := parser.DetectDelimiterSample(sample)
	if fields, consistent := parser.DelimiterShape(sample, detected); fields >= 2 && consistent {
		return detected, headerOf(detected), nil
	}
	best, bestRow, bestFields, bestConsistent := rune(0), 0, 0, false
	for _, candidate := range []rune{',', ';', '\t', '|'} {
		row := headerOf(candidate)
		if row <= 1 {
			continue
		}
		fields, consistent := parser.DelimiterShape(parser.SampleFromLine(sample, row), candidate)
		if fields < 2 {
			continue
		}
		if best == 0 || (consistent && !bestConsistent) || (consistent == bestConsistent && fields > bestFields) {
			best, bestRow, bestFields, bestConsistent = candidate, row, fields, consistent
		}
	}
	if best != 0 {
		return best, bestRow, nil
	}
	return detected, headerOf(detected), nil
}

// layoutOf returns the layout hint for profiled columns, or "" when they hold
// neither a date nor an amount column (notes, an empty sheet).
func layoutOf(columns []schemas.ColumnProfile) string {
	hasDate, hasAmount := false, false
	for _, col := range columns {
		switch col.InferredType {
		case typeDate:
			hasDate = true
		case typeAmount, typeInteger:
			hasAmount = true
		}
	}
	switch {
	case hasDate && hasAmount:
		return LayoutTable
	case hasAmount:
		return LayoutReport
	default:
		return ""
	}
}

// previewColumns profiles the rows of a preview under its header row.
func previewColumns(rows []previewRow, headerRow int) []schemas.ColumnProfile {
	var header []string
	collector := newColumnCollector(0)
	for _, row := range rows {
		switch {
		case row.num < headerRow:
			continue
		case row.num == headerRow:
			header = headerNames(row.cells)
			continue
		case header == nil || width(row.cells) == 0:
			continue
		}
		values := make(map[string]string, len(header))
		for i, name := range header {
			if i < len(row.cells) {
				values[name] = row.cells[i]
			} else {
				values[name] = ""
			}
		}
		collector.observeRow(values)
	}
	columns := make([]schemas.ColumnProfile, 0, len(header))
	for _, name := range header {
		columns = append(columns, collector.buildColumnProfile(name))
	}
	return columns
}

// headerNames names blank header cells by position, so a report's unlabeled
// first column still profiles.
func headerNames(cells []string) []string {
	names := make([]string, len(cells))
	for i, cell := range cells {
		if strings.TrimSpace(cell) == "" {
			names[i] = "#" + strconv.Itoa(i+1)
			continue
		}
		names[i] = cell
	}
	return names
}

// hasTransactionColumns reports whether columns hold a date and an amount column, the
// minimum for a transaction source.
func hasTransactionColumns(columns []schemas.ColumnProfile) bool {
	return layoutOf(columns) == LayoutTable
}
