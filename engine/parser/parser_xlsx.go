//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

func parseXLSXEach(
	ctx context.Context,
	sourceName string,
	filePath string,
	cfg config.ParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	limits := LimitsFromContext(ctx)
	f, sheet, err := openWorkbook(limits, sourceName, filePath, cfg)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	rows, err := f.Rows(sheet)
	if err != nil {
		return fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	if !rows.Next() {
		if err := rows.Error(); err != nil {
			return fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
		}
		return fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, io.EOF)
	}
	headers, err := rows.Columns()
	if err != nil {
		return fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
	}
	if err := checkRecord(limits, sourceName, filePath, 0, headers); err != nil {
		return err
	}

	normalizer := newRowNormalizer(sourceName, filePath, cfg)
	normalizer.locationFile = LocationFile(ctx, filePath)
	filter, err := NewRowFilter(cfg.Filter).BindHeaders(headers)
	if err != nil {
		return fmt.Errorf("%s: sheet %q: source %q: %w", filePath, sheet, sourceName, err)
	}
	skips := newRowSkips(cfg, normalizer.locationFile)
	balance := newBalanceTally(cfg)
	rowNum, kept := 0, 0
	for rows.Next() {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		record, err := rows.Columns()
		if err != nil {
			return fmt.Errorf("%s: sheet %q: row %d: %w", filePath, sheet, rowNum+2, err)
		}
		rowNum++
		if err := checkXLSXRow(limits, sourceName, filePath, int64(rowNum), record); err != nil {
			return err
		}

		if !filter.Keep(record) {
			continue
		}
		kept++

		tx, err := normalizer.fromRecord(headers, record, rowNum, rowNum+1)
		if err != nil {
			if err := skips.handle(err, sheet); err != nil {
				return err
			}
			continue
		}
		tx.Location.Sheet = sheet
		if err := balance.add(tx, normalizer); err != nil {
			return err
		}
		if err := fn(tx, rowNum); err != nil {
			return err
		}
	}
	if err := rows.Error(); err != nil {
		return fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	recordRead(ctx, sourceName, filePath, rowNum, kept, skips, balance)

	return nil
}
func readXLSXHeaders(ctx context.Context, filePath string, cfg config.ParserCfg) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	limits := LimitsFromContext(ctx)
	f, sheet, err := openWorkbook(limits, "", filePath, cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	rows, err := f.Rows(sheet)
	if err != nil {
		return nil, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	if !rows.Next() {
		if err := rows.Error(); err != nil {
			return nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
		}
		return nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, io.EOF)
	}
	headers, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
	}
	if err := checkRecord(limits, "", filePath, 0, headers); err != nil {
		return nil, err
	}
	return headers, nil
}

// openXLSXRows opens filePath, resolves the target sheet, and returns its
// header row plus a live *excelize.Rows cursor positioned after the header.
// The caller must invoke the returned close function (which closes both the
// row cursor and the workbook) when done.
func openXLSXRows(limits InputLimits, filePath string, cfg config.ParserCfg) (headers []string, rows *excelize.Rows, closeFn func(), err error) {
	f, sheet, err := openWorkbook(limits, "", filePath, cfg)
	if err != nil {
		return nil, nil, nil, err
	}

	r, err := f.Rows(sheet)
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, fmt.Errorf("%s: sheet %q: %w", filePath, sheet, err)
	}

	if !r.Next() {
		if err := r.Error(); err != nil {
			_ = r.Close()
			_ = f.Close()
			return nil, nil, nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
		}
		_ = r.Close()
		_ = f.Close()
		return nil, nil, nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, io.EOF)
	}
	h, err := r.Columns()
	if err != nil {
		_ = r.Close()
		_ = f.Close()
		return nil, nil, nil, fmt.Errorf("%s: sheet %q: read header: %w", filePath, sheet, err)
	}

	if err := checkRecord(limits, "", filePath, 0, h); err != nil {
		_ = r.Close()
		_ = f.Close()
		return nil, nil, nil, err
	}

	return h, r, func() {
		_ = r.Close()
		_ = f.Close()
	}, nil
}

// openWorkbook opens an XLSX/XLSM file with limits applied and resolves the
// sheet to read. Before excelize extracts anything it checks the archive's
// central directory: the declared uncompressed sizes are trustworthy upper
// bounds because archive/zip fails any entry that inflates past its declared
// size. The same limits are then passed to excelize as a second line of
// defence (excelize's own default unzip limit is about 16 GB).
func openWorkbook(limits InputLimits, sourceName, filePath string, cfg config.ParserCfg) (*excelize.File, string, error) {
	if strings.EqualFold(filepath.Ext(filePath), ".xls") {
		return nil, "", fmt.Errorf("unsupported Excel format %q: legacy .xls files are not supported; save as .xlsx or .csv", filePath)
	}
	if err := checkInputSize(limits, sourceName, filePath); err != nil {
		return nil, "", err
	}
	if limits.XLSXMaxUnzipBytes > 0 && limits.XLSXMaxXMLBytes > limits.XLSXMaxUnzipBytes {
		return nil, "", fmt.Errorf("invalid limits: %s (%d) must not exceed %s (%d)",
			LimitXLSXMaxXMLBytes, limits.XLSXMaxXMLBytes, LimitXLSXMaxUnzipBytes, limits.XLSXMaxUnzipBytes)
	}
	if limits.XLSXMaxUnzipBytes > 0 || limits.XLSXMaxSheets > 0 {
		if err := checkXLSXArchive(limits, sourceName, filePath); err != nil {
			return nil, "", err
		}
	}

	opts := excelize.Options{UnzipSizeLimit: limits.XLSXMaxUnzipBytes, UnzipXMLSizeLimit: limits.XLSXMaxXMLBytes}
	f, err := excelize.OpenFile(filePath, opts)
	if err != nil {
		return nil, "", fmt.Errorf("open %q: %w", filePath, err)
	}
	if limits.XLSXMaxSheets > 0 {
		if count := int64(f.SheetCount); count > limits.XLSXMaxSheets {
			_ = f.Close()
			return nil, "", &LimitError{Limit: LimitXLSXMaxSheets, Value: count, Max: limits.XLSXMaxSheets, Source: sourceName, File: filePath}
		}
	}
	sheet, err := resolveSheet(f, cfg)
	if err != nil {
		_ = f.Close()
		return nil, "", fmt.Errorf("%s: %w", filePath, err)
	}
	return f, sheet, nil
}

// checkXLSXArchive enforces the archive-level XLSX limits from the zip
// central directory alone. It counts worksheets with the same part-name rule
// excelize uses. A file that is not a readable zip is left for excelize to
// reject with its usual error.
func checkXLSXArchive(limits InputLimits, sourceName, filePath string) error {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil //nolint:nilerr // excelize reports unreadable workbooks.
	}
	defer func() {
		_ = zr.Close()
	}()
	var total, sheets int64
	for _, entry := range zr.File {
		size := entry.FileInfo().Size()
		total += size
		if limits.XLSXMaxUnzipBytes > 0 && (total > limits.XLSXMaxUnzipBytes || total < 0) {
			return &LimitError{Limit: LimitXLSXMaxUnzipBytes, Value: archiveSize(zr), Max: limits.XLSXMaxUnzipBytes, Source: sourceName, File: filePath}
		}
		if strings.HasPrefix(strings.ToLower(strings.ReplaceAll(entry.Name, "\\", "/")), "xl/worksheets/sheet") {
			sheets++
		}
	}
	if limits.XLSXMaxSheets > 0 && sheets > limits.XLSXMaxSheets {
		return &LimitError{Limit: LimitXLSXMaxSheets, Value: sheets, Max: limits.XLSXMaxSheets, Source: sourceName, File: filePath}
	}
	return nil
}

// archiveSize sums the declared uncompressed sizes, saturating on overflow.
func archiveSize(zr *zip.ReadCloser) int64 {
	var total uint64
	for _, entry := range zr.File {
		total += entry.UncompressedSize64
		if total > math.MaxInt64 {
			return math.MaxInt64
		}
	}
	return int64(total)
}

// checkXLSXRow applies row-count, column, and cell limits to one data row.
func checkXLSXRow(limits InputLimits, sourceName, filePath string, row int64, record []string) error {
	if err := checkRowCount(limits, sourceName, filePath, row); err != nil {
		return err
	}
	return checkRecord(limits, sourceName, filePath, row, record)
}

func resolveSheet(f *excelize.File, cfg config.ParserCfg) (string, error) {
	if cfg.Sheet != "" {
		return cfg.Sheet, nil
	}
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return "", fmt.Errorf("workbook has no sheets")
	}
	return sheets[0], nil
}
