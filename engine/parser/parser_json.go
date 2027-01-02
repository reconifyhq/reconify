//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"unicode"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

func parseJSONEach(
	ctx context.Context,
	sourceName string,
	filePath string,
	cfg config.ParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	f, br, guard, err := openJSONInput(ctx, sourceName, filePath)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()
	limits := LimitsFromContext(ctx)

	first, err := peekFirstNonSpace(br)
	if err != nil {
		if err = guard.preferLimit(err); IsLimitError(err) {
			return err
		}
		return fmt.Errorf("%s: read JSON: %w", filePath, err)
	}

	dec := json.NewDecoder(br)
	dec.UseNumber()
	normalizer, err := newRowNormalizer(sourceName, filePath, cfg)
	if err != nil {
		return err
	}
	normalizer.locationFile = LocationFile(ctx, filePath)
	filter := NewRowFilter(cfg.Filter)
	skips := newRowSkips(cfg, normalizer.locationFile)
	balance := newBalanceTally(cfg)
	rowNum, kept := 0, 0
	// decodeRow decodes the next object and applies the exact limit checks.
	decodeRow := func() (map[string]string, error) {
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			if err == io.EOF {
				return nil, err
			}
			if err = guard.preferLimit(err); IsLimitError(err) {
				return nil, err
			}
			return nil, fmt.Errorf("%s: row %d: decode JSON object: %w", filePath, rowNum+1, err)
		}
		values := jsonObjectToStrings(obj)
		if err := checkJSONRow(limits, sourceName, filePath, int64(rowNum+1), values); err != nil {
			return nil, err
		}
		return values, nil
	}

	if first == '[' {
		token, err := dec.Token()
		if err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return err
			}
			return fmt.Errorf("%s: read JSON array: %w", filePath, err)
		}
		if delim, ok := token.(json.Delim); !ok || delim != '[' {
			return fmt.Errorf("%s: expected JSON array", filePath)
		}
		for dec.More() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			values, err := decodeRow()
			if err == io.EOF {
				return fmt.Errorf("%s: row %d: decode JSON object: %w", filePath, rowNum+1, err)
			}
			if err != nil {
				return err
			}
			rowNum++
			if !filter.KeepMap(values) {
				continue
			}
			kept++
			tx, err := normalizer.fromMap(values, rowNum, rowNum)
			if err != nil {
				if err := skips.handle(err, ""); err != nil {
					return err
				}
				continue
			}
			if err := balance.add(tx, normalizer); err != nil {
				return err
			}
			if err := fn(tx, rowNum); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return err
			}
			return fmt.Errorf("%s: close JSON array: %w", filePath, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return err
			}
			if err != nil {
				return fmt.Errorf("%s: trailing JSON after array: %w", filePath, err)
			}
			return fmt.Errorf("%s: trailing JSON after array", filePath)
		}
		recordRead(ctx, sourceName, filePath, rowNum, kept, skips, balance, normalizer)
		return nil
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		values, err := decodeRow()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rowNum++
		if !filter.KeepMap(values) {
			continue
		}
		kept++
		tx, err := normalizer.fromMap(values, rowNum, rowNum)
		if err != nil {
			if err := skips.handle(err, ""); err != nil {
				return err
			}
			continue
		}
		if err := balance.add(tx, normalizer); err != nil {
			return err
		}
		if err := fn(tx, rowNum); err != nil {
			return err
		}
	}
	recordRead(ctx, sourceName, filePath, rowNum, kept, skips, balance, normalizer)

	return nil
}
func readJSONHeaders(ctx context.Context, filePath string) ([]string, error) {
	f, br, guard, err := openJSONInput(ctx, "", filePath)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()

	first, err := peekFirstNonSpace(br)
	if err != nil {
		if err = guard.preferLimit(err); IsLimitError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%s: read JSON: %w", filePath, err)
	}

	dec := json.NewDecoder(br)
	dec.UseNumber()
	if first == '[' {
		if _, err := dec.Token(); err != nil {
			if err = guard.preferLimit(err); IsLimitError(err) {
				return nil, err
			}
			return nil, fmt.Errorf("%s: read JSON array: %w", filePath, err)
		}
		if !dec.More() {
			return nil, fmt.Errorf("%s: JSON array is empty", filePath)
		}
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		if err = guard.preferLimit(err); IsLimitError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%s: decode JSON object: %w", filePath, err)
	}
	if limits := LimitsFromContext(ctx); limits.MaxColumns > 0 && int64(len(obj)) > limits.MaxColumns {
		return nil, &LimitError{Limit: LimitMaxColumns, Value: int64(len(obj)), Max: limits.MaxColumns, File: filePath, Row: 1}
	}
	headers := make([]string, 0, len(obj))
	for k := range obj {
		headers = append(headers, k)
	}
	sort.Strings(headers)
	return headers, nil
}
func jsonObjectToStrings(obj map[string]any) map[string]string {
	values := make(map[string]string, len(obj))
	for k, v := range obj {
		values[k] = jsonValueToString(v)
	}
	return values
}

func jsonValueToString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case json.Number:
		return val.String()
	case bool:
		return strconv.FormatBool(val)
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(b)
	}
}

func peekFirstNonSpace(r *bufio.Reader) (byte, error) {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if !unicode.IsSpace(rune(b)) {
			if err := r.UnreadByte(); err != nil {
				return 0, err
			}
			return b, nil
		}
	}
}
