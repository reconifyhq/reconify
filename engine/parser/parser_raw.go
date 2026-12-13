//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/reconifyhq/reconify/config"
)

// RawRowsEach streams raw, unmapped rows from a supported input file: no
// column mapping, date parsing, or amount parsing is applied. It exists for
// callers (such as file profiling) that need to inspect a file before a
// column mapping config exists.
//
// limit bounds the number of rows passed to fn; limit <= 0 means unbounded.
// When limit > 0, RawRowsEach attempts to read exactly one row beyond the
// limit (without passing it to fn) to determine whether the file contains
// more rows than were scanned; truncated reports that.
func RawRowsEach(
	ctx context.Context,
	filePath string,
	cfg config.ParserCfg,
	limit int,
	fn func(row map[string]string, rowNum int) error,
) (headers []string, truncated bool, err error) {
	parserType, err := ResolveParserType(filePath, cfg)
	if err != nil {
		return nil, false, err
	}

	switch parserType {
	case "csv":
		return rawCSVRowsEach(ctx, filePath, cfg, limit, fn)
	case "json":
		return rawJSONRowsEach(ctx, filePath, limit, fn)
	case "xlsx":
		return rawXLSXRowsEach(ctx, filePath, cfg, limit, fn)
	case config.ParserTypeOFX, config.ParserTypeCAMT053, config.ParserTypeMT940:
		return rawStatementRowsEach(ctx, parserType, filePath, cfg, limit, fn)
	default:
		return nil, false, fmt.Errorf("unsupported parser type %q", parserType)
	}
}

func rawCSVRowsEach(ctx context.Context, filePath string, cfg config.ParserCfg, limit int, fn func(row map[string]string, rowNum int) error) ([]string, bool, error) {
	delim, err := ResolveDelimiter(filePath, cfg)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", filePath, err)
	}
	in, err := OpenDelimited(ctx, "", filePath, delim)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		_ = in.Close()
	}()

	headers, err := in.Read()
	if err != nil {
		if IsLimitError(err) {
			return nil, false, err
		}
		return nil, false, fmt.Errorf("%s: read header: %w", filePath, err)
	}

	rowNum := 0
	for {
		if ctx.Err() != nil {
			return headers, false, ctx.Err()
		}
		record, err := in.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if IsLimitError(err) {
				return headers, false, err
			}
			return headers, false, fmt.Errorf("%s: row %d: %w", filePath, rowNum+2, err)
		}
		rowNum++
		if limit > 0 && rowNum > limit {
			return headers, true, nil
		}
		if err := fn(recordToRawRow(headers, record), rowNum); err != nil {
			return headers, false, err
		}
	}

	return headers, false, nil
}

func recordToRawRow(headers, record []string) map[string]string {
	values := make(map[string]string, len(headers))
	for i, h := range headers {
		if i < len(record) {
			values[h] = record[i]
		} else {
			values[h] = ""
		}
	}
	return values
}

func rawJSONRowsEach(ctx context.Context, filePath string, limit int, fn func(row map[string]string, rowNum int) error) ([]string, bool, error) {
	f, br, guard, err := openJSONInput(ctx, "", filePath)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		_ = f.Close()
	}()
	limits := LimitsFromContext(ctx)

	first, err := peekFirstNonSpace(br)
	if err != nil {
		if err = guard.preferLimit(err); IsLimitError(err) {
			return nil, false, err
		}
		return nil, false, fmt.Errorf("%s: read JSON: %w", filePath, err)
	}

	dec := json.NewDecoder(br)
	dec.UseNumber()

	var headers []string
	rowNum := 0
	decodeOne := func() (map[string]string, bool, error) {
		var obj map[string]any
		err := dec.Decode(&obj)
		if err == io.EOF {
			return nil, false, nil
		}
		if err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return nil, false, err
			}
			return nil, false, fmt.Errorf("%s: row %d: decode JSON object: %w", filePath, rowNum+1, err)
		}
		values := jsonObjectToStrings(obj)
		if err := checkJSONRow(limits, "", filePath, int64(rowNum+1), values); err != nil {
			return nil, false, err
		}
		return values, true, nil
	}

	if first == '[' {
		token, err := dec.Token()
		if err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return nil, false, err
			}
			return nil, false, fmt.Errorf("%s: read JSON array: %w", filePath, err)
		}
		if delim, ok := token.(json.Delim); !ok || delim != '[' {
			return nil, false, fmt.Errorf("%s: expected JSON array", filePath)
		}
		for dec.More() {
			if ctx.Err() != nil {
				return headers, false, ctx.Err()
			}
			row, ok, err := decodeOne()
			if err != nil {
				return headers, false, err
			}
			if !ok {
				break
			}
			rowNum++
			if headers == nil {
				headers = rawRowKeys(row)
			}
			if limit > 0 && rowNum > limit {
				return headers, true, nil
			}
			if err := fn(row, rowNum); err != nil {
				return headers, false, err
			}
		}
		if _, err := dec.Token(); err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return headers, false, err
			}
			return headers, false, fmt.Errorf("%s: close JSON array: %w", filePath, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return headers, false, err
			}
			if err != nil {
				return headers, false, fmt.Errorf("%s: trailing JSON after array: %w", filePath, err)
			}
			return headers, false, fmt.Errorf("%s: trailing JSON after array", filePath)
		}
		return headers, false, nil
	}

	for {
		if ctx.Err() != nil {
			return headers, false, ctx.Err()
		}
		row, ok, err := decodeOne()
		if err != nil {
			return headers, false, err
		}
		if !ok {
			break
		}
		rowNum++
		if headers == nil {
			headers = rawRowKeys(row)
		}
		if limit > 0 && rowNum > limit {
			return headers, true, nil
		}
		if err := fn(row, rowNum); err != nil {
			return headers, false, err
		}
	}

	return headers, false, nil
}

func rawXLSXRowsEach(ctx context.Context, filePath string, cfg config.ParserCfg, limit int, fn func(row map[string]string, rowNum int) error) ([]string, bool, error) {
	limits := LimitsFromContext(ctx)
	headers, rows, closeFn, err := openXLSXRows(limits, filePath, cfg)
	if err != nil {
		return nil, false, err
	}
	defer closeFn()

	rowNum := 0
	for rows.Next() {
		if ctx.Err() != nil {
			return headers, false, ctx.Err()
		}
		record, err := rows.Columns()
		if err != nil {
			return headers, false, fmt.Errorf("%s: row %d: %w", filePath, rowNum+2, err)
		}
		rowNum++
		if err := checkXLSXRow(limits, "", filePath, int64(rowNum), record); err != nil {
			return headers, false, err
		}
		if limit > 0 && rowNum > limit {
			return headers, true, nil
		}
		if err := fn(recordToRawRow(headers, record), rowNum); err != nil {
			return headers, false, err
		}
	}
	if err := rows.Error(); err != nil {
		return headers, false, err
	}

	return headers, false, nil
}

func rawRowKeys(row map[string]string) []string {
	headers := make([]string, 0, len(row))
	for k := range row {
		headers = append(headers, k)
	}
	sort.Strings(headers)
	return headers
}
