package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/profile"
	"github.com/spf13/cobra"
)

func newInspectCmd() *cobra.Command {
	var format string
	var full bool
	var sampleValues int
	var sheet string
	var delimiter string
	var headerRow int

	cmd := &cobra.Command{
		Use:   "inspect FILE",
		Short: "Profile an input file deterministically before writing a config",
		Long: `Print a deterministic, machine-readable profile of an input file: format,
scan bounds, and per-column type inference (date layouts, amount formats,
representative sample values). Does not require or propose a reconify.yaml
column mapping; see "config infer" for that.

For delimited files (.csv, .tsv, .txt) the field separator is detected from the
header and first lines among comma, semicolon, tab, and pipe, and reported as
"delimiter" when it is not a comma. Use --delimiter to override detection.

For csv and xlsx files the header row is detected past title lines (a company
name, an account number, a period, blank lines) and reported as "header_row"
when it is not row 1. Use --header-row to set it.

For an xlsx/xlsm workbook "sheets" lists every sheet with its size, header
row, and layout ("table" for transactions, "report" for a P&L or trial
balance; read those with "reconify cells"). When --sheet is not given and
the first sheet has no date and amount columns, a sheet_without_transactions
warning names the sheets that look like transaction tables.

Bank statements (OFX/QFX, camt.053 XML, MT940 .sta) are profiled as their fixed
statement fields (date, amount, currency, reference, counterparty, ...); they
need no column mapping.

Scans up to 1,000 rows by default. Use --full for an exact scan.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			filePath := args[0]
			if _, err := os.Stat(filePath); err != nil {
				return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("file %q not found", filePath), diagnosticCodeInputUnreadable)
			}

			ctx, err := withInputLimits(cmd, nil)
			if err != nil {
				return err
			}
			if delimiter != "" {
				if _, ok := config.ParseDelimiter(delimiter); !ok {
					return usageErr(cmd, fmt.Sprintf("--delimiter must be one of \",\", \";\", \"\\t\", \"|\" (got %q)", delimiter), "")
				}
			}
			if headerRow < 0 || headerRow > config.MaxHeaderRow {
				return usageErr(cmd, fmt.Sprintf("--header-row must be between 1 and %d (got %d)", config.MaxHeaderRow, headerRow), "")
			}
			result, err := profile.Inspect(ctx, filePath, config.ParserCfg{Sheet: sheet, Delimiter: delimiter, HeaderRow: headerRow}, profile.Options{
				Full:         full,
				SampleValues: sampleValues,
			})
			if err != nil {
				return inputErrFrom(err, fmt.Sprintf("inspect %q: %v", filePath, err), diagnosticCodeInputMismatch)
			}

			switch format {
			case "json":
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(result)
			default:
				return fmt.Errorf("unknown format %q (valid: json)", format)
			}
		},
	}

	cmd.Flags().StringVar(&format, "format", "json", "Output format: json (default)")
	cmd.Flags().BoolVar(&full, "full", false, "Perform an exact full-file scan instead of the default 1,000-row bounded scan")
	cmd.Flags().IntVar(&sampleValues, "sample-values", profile.DefaultSampleValues, "Representative raw sample values per column (0 disables)")
	cmd.Flags().StringVar(&sheet, "sheet", "", "XLSX/XLSM sheet name (defaults to the first sheet)")
	cmd.Flags().IntVar(&headerRow, "header-row", 0, "1-based row holding the column names of a csv or xlsx file (detected when 0)")
	cmd.Flags().StringVar(&delimiter, "delimiter", "", "Field separator of a delimited file: \",\", \";\", \"\\t\" (tab), or \"|\" (detected when empty)")
	addInputLimitFlags(cmd)

	return cmd
}
