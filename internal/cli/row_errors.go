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
	return newCLIError(ErrCodeConfig, "config_error", rowErr.Error(),
		diagnosticCodeRowParseError, diagnosticCategoryInput,
		fmt.Sprintf("Fix row %d of the input, correct the column mapping or date_layout if every row fails, or set `parser.on_row_error: skip` on source %q to leave rows that fail to parse out of matching and list them in the summary.",
			rowErr.Row, rowErr.Source),
		details)
}

// writeSkippedRows tells a human on stderr which rows a source skipped, in
// the words of the skipped_rows warning reconcile emits.
func writeSkippedRows(w io.Writer, source string, count parser.InputCount) {
	if count.RowsSkipped == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "warning:", domain.SkippedRowsMessage(source, count.RowsSkipped, count.Skipped))
}
