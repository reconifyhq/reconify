package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
)

// diagnosticCodeRowParseError marks a data row whose configured date,
// amount, or financial column did not parse. It is an input problem, so it
// shares exit code 2 with the other input diagnostics.
const diagnosticCodeRowParseError = "ROW_PARSE_ERROR"

// rowParseErr converts a *parser.RowError anywhere in err's chain into the
// ROW_PARSE_ERROR diagnostic. It returns nil when err carries none.
func rowParseErr(err error) *Error {
	var rowErr *parser.RowError
	if !errors.As(err, &rowErr) {
		return nil
	}
	details := map[string]any{
		"source": rowErr.Source,
		"file":   rowErr.File,
		"row":    rowErr.Row,
		"column": rowErr.Column,
		"value":  rowErr.Value,
		"reason": rowErr.Reason,
	}
	if rowErr.Sheet != "" {
		details["sheet"] = rowErr.Sheet
	}
	suggestion := fmt.Sprintf("Fix row %d of the input, correct the column mapping or date_layout if every row fails, or set `parser.on_row_error: skip` on source %q to leave rows that fail to parse out of matching and list them in the summary.",
		rowErr.Row, rowErr.Source)
	if rowErr.ExtraPrecision {
		suggestion = fmt.Sprintf("Raise `parser.multiplier` on every source of the pair until it holds all decimals, set `parser.on_extra_precision: round` on source %q to round and list such amounts, or set `parser.on_row_error: skip` to leave these rows out of matching.",
			rowErr.Source)
	}
	return newCLIError(ErrCodeConfig, "config_error", rowErr.Error(),
		diagnosticCodeRowParseError, diagnosticCategoryInput, suggestion, details)
}

// writeRowWarnings tells a human on stderr which rows a source skipped and
// which amounts it rounded, in the words of the skipped_rows and rounded_rows
// warnings reconcile emits.
func writeRowWarnings(w io.Writer, source string, count parser.InputCount) {
	if count.RowsSkipped > 0 {
		_, _ = fmt.Fprintln(w, "warning:", domain.SkippedRowsMessage(source, count.RowsSkipped, count.Skipped))
	}
	if count.RowsRounded > 0 {
		_, _ = fmt.Fprintln(w, "warning:", domain.RoundedRowsMessage(source, count.RowsRounded, count.Rounded))
	}
}
