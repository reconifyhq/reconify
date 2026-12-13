//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"context"
	"fmt"
	"io"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// ParseCSVEach streams a CSV file, calling fn for each parsed transaction.
//
// Ownership: each call receives a distinct Transaction by value. The callback
// owns the value and may retain it without copying. No struct is reused between calls.
//
// Error format: all errors include filePath, row number (1-based), the original
// field value, and the source name. Example:
//
//	bank.csv: row 452133: source "bank": invalid date "2023-99-01" with layout "2006-01-02"
//
// Context: checked between rows. Returns ctx.Err() on cancellation.
func ParseCSVEach(
	ctx context.Context,
	sourceName string,
	filePath string,
	cfg config.CSVParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	csvCfg := cfg
	csvCfg.Type = "csv"
	return parseDelimitedEach(ctx, sourceName, filePath, csvCfg, fn)
}

// ParseCSV reads a CSV file and returns normalized transactions according to the source config.
// It is a convenience wrapper around ParseCSVEach for callers that need a complete slice.
func ParseCSV(sourceName string, filePath string, cfg config.CSVParserCfg) ([]Transaction, error) {
	var txns []Transaction
	err := ParseCSVEach(context.Background(), sourceName, filePath, cfg, func(tx Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	})
	return txns, err
}
func parseDelimitedEach(
	ctx context.Context,
	sourceName string,
	filePath string,
	cfg config.ParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	delim, err := ResolveDelimiter(filePath, cfg)
	if err != nil {
		return fmt.Errorf("%s: source %q: %w", filePath, sourceName, err)
	}
	in, err := OpenDelimited(ctx, sourceName, filePath, delim)
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()

	headers, err := in.Read()
	if err != nil {
		if IsLimitError(err) {
			return err
		}
		return fmt.Errorf("%s: read header: %w", filePath, err)
	}
	// A header read as one column usually means the wrong separator; say so
	// in the row error that follows instead of leaving a bare field-count or
	// missing-column error.
	hint := singleColumnHint(headers, delim, cfg)
	withHint := func(err error) error {
		if hint == "" || err == nil || IsLimitError(err) {
			return err
		}
		return fmt.Errorf("%w (%s)", err, hint)
	}

	normalizer := newRowNormalizer(sourceName, filePath, cfg)
	normalizer.locationFile = LocationFile(ctx, filePath)
	filter, err := NewRowFilter(cfg.Filter).BindHeaders(headers)
	if err != nil {
		return fmt.Errorf("%s: source %q: %w", filePath, sourceName, err)
	}
	skips := newRowSkips(cfg, normalizer.locationFile)
	balance := newBalanceTally(cfg)
	rowNum, kept := 0, 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		record, err := in.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if IsLimitError(err) {
				return err
			}
			return withHint(fmt.Errorf("%s: row %d: %w", filePath, rowNum+2, err))
		}
		rowNum++
		if !filter.Keep(record) {
			continue
		}
		kept++

		tx, err := normalizer.fromRecord(headers, record, rowNum, rowNum+1)
		if err != nil {
			if err := skips.handle(err, ""); err != nil {
				return withHint(err)
			}
			continue
		}
		if line := in.Line(); line != tx.Location.Row {
			tx.Location.Line = line
		}
		if err := balance.add(tx, normalizer); err != nil {
			return err
		}
		if err := fn(tx, rowNum); err != nil {
			return err
		}
	}
	recordRead(ctx, sourceName, filePath, rowNum, kept, skips, balance)

	return nil
}
func readCSVHeaders(ctx context.Context, filePath string, cfg config.ParserCfg) ([]string, error) {
	delim, err := ResolveDelimiter(filePath, cfg)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filePath, err)
	}
	in, err := OpenDelimited(ctx, "", filePath, delim)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = in.Close()
	}()
	headers, err := in.Read()
	if err != nil {
		if IsLimitError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%s: read header: %w", filePath, err)
	}
	return headers, nil
}
