package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/reconifyhq/reconify/engine/cells"
	"github.com/spf13/cobra"
)

func newCellsCmd() *cobra.Command {
	var format string
	var sheet string
	var cellRange string
	var maxCells int

	cmd := &cobra.Command{
		Use:   "cells FILE",
		Short: "Read a worksheet as a grid of cells, for reports that are not transaction lists",
		Long: `Print a deterministic, bounded read of one worksheet of an .xlsx/.xlsm
workbook as cells, without interpreting it: every non-empty cell of the used
range (or --range) with its A1 ref, cached value, formula, number format, and
type (number, date, text, bool, error, or empty for a formula saved without a
value). Merged ranges are listed once with the value of their top-left cell,
and hidden rows and columns are listed too. The document is
reconify.engine.cells.v1 (see "reconify schema cells").

Use it for a profit and loss statement, balance sheet, trial balance, or
budget: line items down the side, periods across, subtotals, and formulas.
"reconify inspect" reports such a sheet with layout "report"; transaction
tables (layout "table") are read with "parse" instead.

Formulas are not evaluated. A workbook saved by a tool that does not
calculate has no cached values: those cells have type "empty", their formula
set, and formulas_without_values counts them.

At most --max-cells cells are returned (default 10,000). A larger range is
truncated, not rejected: "truncated" is true and "truncated_at" names the
first cell left out, so read on with a --range starting at its row. The input
limits apply as for inspect: every row of the sheet counts toward max_rows,
and a breach fails with INPUT_LIMIT_EXCEEDED.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			filePath := args[0]
			if _, err := os.Stat(filePath); err != nil {
				return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("file %q not found", filePath), diagnosticCodeInputUnreadable)
			}
			if format != "json" {
				return usageErr(cmd, fmt.Sprintf("unknown format %q (valid: json)", format), "")
			}
			if maxCells < 1 || maxCells > cells.MaxMaxCells {
				return usageErr(cmd, fmt.Sprintf("--max-cells must be between 1 and %d (got %d)", cells.MaxMaxCells, maxCells), "")
			}
			if strings.TrimSpace(cellRange) != "" {
				if _, _, _, _, err := cells.ParseRange(cellRange); err != nil {
					return usageErr(cmd, fmt.Sprintf("--range: %v", err), "")
				}
			}
			ctx, err := withInputLimits(cmd, nil)
			if err != nil {
				return err
			}
			doc, err := cells.Read(ctx, filePath, cells.Options{Sheet: sheet, Range: cellRange, MaxCells: maxCells})
			if err != nil {
				return inputErrFrom(err, fmt.Sprintf("cells %q: %v", filePath, err), diagnosticCodeInputMismatch)
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(doc)
		},
	}

	cmd.Flags().StringVar(&format, "format", "json", "Output format: json (default)")
	cmd.Flags().StringVar(&sheet, "sheet", "", "Worksheet name (defaults to the first sheet)")
	cmd.Flags().StringVar(&cellRange, "range", "", "A1 range to read, such as A1:H80 (defaults to the used range)")
	cmd.Flags().IntVar(&maxCells, "max-cells", cells.DefaultMaxCells, "Return at most this many non-empty cells; a larger range is truncated")
	addInputLimitFlags(cmd)

	return cmd
}
