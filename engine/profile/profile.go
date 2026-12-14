// Package profile deterministically profiles an input file's structure —
// format, scan bounds, and per-column type inference — without requiring a
// reconify.yaml column mapping. It backs `reconify inspect` (AP-5) and is the
// factual foundation `config infer` (AP-6) builds on; it does not propose a
// column mapping or config itself.
package profile

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

// DefaultScanLimit is the number of rows scanned by default when Options.Full
// is false, matching the AP-5 spec ("scans 1,000 rows by default").
const DefaultScanLimit = 1000

// DefaultSampleValues is the default number of representative raw sample
// values collected per column.
const DefaultSampleValues = 3

// Options configures a profiling scan.
type Options struct {
	// Full performs an exact scan of every row instead of the default
	// bounded 1,000-row scan.
	Full bool
	// SampleValues bounds how many distinct raw sample values are collected
	// per column. 0 disables sample collection entirely.
	SampleValues int
	// SheetGiven reports that the caller chose the sheet, so the profile does
	// not warn that another sheet holds the transactions. It is implied when
	// the parser config names one.
	SheetGiven bool
}

// Inspect profiles filePath and returns its reconify.engine.profile.v1
// document. cfg only needs format-resolution fields (Type, Delimiter, Sheet,
// HeaderRow, TZ); column mapping fields (DateCol, AmountCol, ...) are ignored
// because no mapping exists yet at inspection time.
//
// For a csv-format file an explicit cfg.Delimiter is used as given; otherwise
// the separator is detected from the header and first lines, whatever the
// file extension, and reported in the profile when it is not a comma.
//
// For csv and xlsx files an explicit cfg.HeaderRow is used as given;
// otherwise the header is detected past any title lines above the table and
// reported when it is not row 1.
//
// For an xlsx workbook the profile lists every sheet with its size, header
// row, and layout. When no sheet is named and the first sheet has no date or
// no amount column, it warns with the sheets that look like transactions.
func Inspect(ctx context.Context, filePath string, cfg config.ParserCfg, opts Options) (schemas.Profile, error) {
	format, err := parser.ResolveParserType(filePath, cfg)
	if err != nil {
		return schemas.Profile{}, err
	}
	result := schemas.Profile{Schema: schemas.ProfileSchemaV1, File: filePath, Format: format}
	sheetGiven := opts.SheetGiven || cfg.Sheet != ""
	var sheets []parser.SheetInfo
	switch format {
	case "csv":
		delim, headerRow, err := csvLayout(filePath, cfg)
		if err != nil {
			return schemas.Profile{}, err
		}
		cfg.Delimiter = string(delim)
		if delim != ',' {
			result.Delimiter = string(delim)
		}
		cfg.HeaderRow = headerRow
	case "xlsx":
		sheets, err = parser.InspectWorkbook(ctx, filePath, sheetPreviewRows)
		if err != nil {
			return schemas.Profile{}, err
		}
		if err := profileSheets(&result, &cfg, sheets); err != nil {
			return schemas.Profile{}, err
		}
	}
	if cfg.HeaderRow > 1 {
		result.HeaderRow = cfg.HeaderRow
	}

	limit := DefaultScanLimit
	if opts.Full {
		limit = 0
	}

	collector := newColumnCollector(opts.SampleValues)
	headers, truncated, err := parser.RawRowsEach(ctx, filePath, cfg, limit, func(row map[string]string, _ int) error {
		collector.observeRow(row)
		return nil
	})
	if err != nil {
		return schemas.Profile{}, err
	}

	columns := make([]schemas.ColumnProfile, 0, len(headers))
	for _, name := range headers {
		columns = append(columns, collector.buildColumnProfile(name))
	}

	result.Scan = schemas.ScanSummary{
		Full:        opts.Full,
		RowsScanned: collector.rowsScanned,
		Truncated:   truncated,
	}
	result.Columns = columns
	if format == "csv" || format == "xlsx" {
		result.Layout = layoutOf(columns)
	}
	if format == "xlsx" {
		for i := range result.Sheets {
			if result.Sheets[i].Name == result.Sheet {
				// The full scan is a better witness than the preview.
				result.Sheets[i].Layout = result.Layout
			}
		}
		if warning := sheetWarning(result, sheetGiven); warning != nil {
			result.Warnings = append(result.Warnings, *warning)
		}
	}
	return result, nil
}

// profileSheets fills the sheet list of a workbook profile and points cfg at
// the sheet to profile, with its header row.
func profileSheets(result *schemas.Profile, cfg *config.ParserCfg, sheets []parser.SheetInfo) error {
	if len(sheets) == 0 {
		return fmt.Errorf("%s: workbook has no sheets", result.File)
	}
	target := sheets[0].Name
	if cfg.Sheet != "" {
		target = ""
		for _, sheet := range sheets {
			if sheet.Name == cfg.Sheet {
				target = sheet.Name
			}
		}
		if target == "" {
			names := make([]string, len(sheets))
			for i, sheet := range sheets {
				names[i] = strconv.Quote(sheet.Name)
			}
			return fmt.Errorf("%s: sheet %q does not exist (sheets: %s)", result.File, cfg.Sheet, strings.Join(names, ", "))
		}
	}
	result.Sheet = target
	result.Sheets = make([]schemas.SheetProfile, len(sheets))
	for i, sheet := range sheets {
		rows := gridRows(sheet.Preview)
		headerRow := detectHeaderRow(rows)
		if sheet.Name == target && cfg.HeaderRow > 0 {
			headerRow = cfg.HeaderRow
		}
		entry := schemas.SheetProfile{
			Name: sheet.Name, Index: sheet.Index, Visible: sheet.Visible,
			UsedRange: sheet.UsedRange, Rows: sheet.Rows, Columns: sheet.Columns,
			Layout: layoutOf(previewColumns(rows, headerRow)),
		}
		if headerRow > 1 {
			entry.HeaderRow = headerRow
		}
		result.Sheets[i] = entry
		if sheet.Name == target {
			cfg.HeaderRow = headerRow
		}
	}
	cfg.Sheet = target
	return nil
}

// sheetWarning flags a profiled first sheet that cannot be a transaction
// source while other sheets look like one. It stays silent when the caller
// named the sheet.
func sheetWarning(result schemas.Profile, sheetGiven bool) *schemas.ProfileWarning {
	if sheetGiven || len(result.Sheets) < 2 || hasTransactionColumns(result.Columns) {
		return nil
	}
	var tables []string
	for _, sheet := range result.Sheets {
		if sheet.Name != result.Sheet && sheet.Layout == LayoutTable {
			tables = append(tables, sheet.Name)
		}
	}
	if len(tables) == 0 {
		return nil
	}
	quoted := make([]string, len(tables))
	for i, name := range tables {
		quoted[i] = strconv.Quote(name)
	}
	flag := "--sheet"
	if len(tables) == 1 {
		flag = "--sheet " + strconv.Quote(tables[0])
	}
	return &schemas.ProfileWarning{
		Code: schemas.ProfileWarningNoTransactionColumns,
		Message: fmt.Sprintf("sheet %q has no transaction columns (a date and an amount); %s %s: inspect with %s and set parser.sheet",
			result.Sheet, strings.Join(quoted, ", "), lookLike(len(tables)), flag),
		Sheets: tables,
	}
}

func lookLike(n int) string {
	if n == 1 {
		return "looks like a transaction table"
	}
	return "look like transaction tables"
}
