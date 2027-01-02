// Package cli provides command-line interface commands for Reconify
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/engine/sample"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/spf13/cobra"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Configuration management commands",
		Long:  "Commands for validating and checking configuration files",
	}

	cmd.AddCommand(newConfigValidateCmd())
	cmd.AddCommand(newConfigCheckSourceCmd())
	cmd.AddCommand(newConfigInitCmd())
	cmd.AddCommand(newConfigSchemaCmd())
	cmd.AddCommand(newConfigInferCmd())

	return cmd
}

func newConfigValidateCmd() *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate configuration file structure",
		Long: `Validate the structure and syntax of a reconify configuration file.
This checks that all required fields are present and have valid values, and
warns about keys Reconify does not know, such as misspelled ones, which have no
effect. With --strict an unknown key makes the config invalid (exit 2), which
suits CI. Top-level keys starting with x- are yours to use, for example to hold
YAML anchors. Under --agent or --error-format json the outcome, with any
warnings, is written to stdout as JSON.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args // avoid unused variable warning
			cfgPath := getConfigPath()
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return configErrf("failed to load config: %v", err)
			}

			errs := cfg.Validate()
			if strict && len(cfg.UnknownKeys) > 0 {
				if errorFormat != "json" {
					cmd.PrintErrf("❌ %s is invalid:\n", cfgPath)
					for _, e := range errs {
						cmd.PrintErrf("  - %v\n", e)
					}
					for _, key := range cfg.UnknownKeys {
						cmd.PrintErrf("  - %s: %s\n", key.Path, key.Problem())
					}
				}
				return strictValidationErr("validation failed", errs, cfg.UnknownKeys)
			}
			if len(errs) > 0 {
				// Under --agent or --error-format json the diagnostic envelope
				// (details.errors) is the only stderr output.
				if errorFormat != "json" {
					cmd.PrintErrf("❌ %s is invalid:\n", cfgPath)
					for _, e := range errs {
						cmd.PrintErrf("  - %v\n", e)
					}
					writeUnknownKeys(cmd.ErrOrStderr(), cfg.UnknownKeys)
				}
				return validationErr("validation failed", errs, cfg.UnknownKeys)
			}

			if errorFormat == "json" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(configValidation{
					Valid: true, Config: cfgPath, Warnings: configWarnings(cfg.UnknownKeys),
				})
			}
			switch n := len(cfg.UnknownKeys); n {
			case 0:
				cmd.PrintErrf("✅ %s is valid\n", cfgPath)
			case 1:
				cmd.PrintErrf("⚠️  %s is valid, but 1 key has no effect:\n", cfgPath)
			default:
				cmd.PrintErrf("⚠️  %s is valid, but %d keys have no effect:\n", cfgPath, n)
			}
			writeUnknownKeys(cmd.ErrOrStderr(), cfg.UnknownKeys)
			return nil
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "Reject unknown keys instead of warning about them")
	return cmd
}

func newConfigCheckSourceCmd() *cobra.Command {
	var sourceName string
	var filePath string
	var rows int

	cmd := &cobra.Command{
		Use:   "check-source",
		Short: "Check if an input file matches a source configuration",
		Long: `Check if an input file's structure matches the expected configuration for a source.
This validates that required columns exist and that sample data can be parsed.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args // avoid unused variable warning
			if rows < 0 {
				return configErr("--rows must be non-negative")
			}
			if sourceName == "" {
				return configErr("--source is required")
			}
			if filePath == "" {
				return configErr("--file is required")
			}

			cfgPath := getConfigPath()
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return configErrf("failed to load config: %v", err)
			}
			writeUnknownKeys(cmd.ErrOrStderr(), cfg.UnknownKeys)

			cmd.PrintErrf("Checking source %q against file %q...\n", sourceName, filePath)

			// Verify that the source in the command exist in the config file
			source, ok := cfg.Sources[sourceName]
			if !ok {
				return configErrf("source %q not found in config", sourceName)
			}
			ctx, err := withInputLimits(cmd, cfg)
			if err != nil {
				return err
			}

			return runSourceCheck(ctx, sourceName, source, filePath, rows, cmd.PrintErrf)
		},
	}

	cmd.Flags().StringVar(&sourceName, "source", "", "Source name to check")
	cmd.Flags().StringVar(&filePath, "file", "", "Input file path to validate")
	cmd.Flags().IntVar(&rows, "rows", 10, "Number of data rows to parse after checking headers (0 checks headers only)")
	addInputLimitFlags(cmd)

	return cmd
}

// runSourceCheck verifies that filePath carries the columns and sample rows the
// source mapping expects. Findings are reported line by line through logf
// ("[ok]" / "[x]" prefixes); the returned error is a typed diagnostic.
func runSourceCheck(ctx context.Context, name string, source config.Source, filePath string, rows int, logf func(format string, args ...any)) error {
	headers, err := engine.ReadInputHeaders(ctx, filePath, source.Parser)
	if err != nil {
		return inputErrFrom(attributeLimitSource(err, name), fmt.Sprintf("failed to read file: %v", err), diagnosticCodeInputUnreadable)
	}

	headerSet := make(map[string]bool)
	for _, header := range headers {
		headerSet[strings.ToLower(strings.TrimSpace(header))] = true
	}

	valid := true

	if !hasHeader(headerSet, source.Parser.DateCol) {
		logf("[x] date_col %q not found in input fields\n", source.Parser.DateCol)
		valid = false
	} else {
		logf("[ok] date_col %q found\n", source.Parser.DateCol)
	}

	amountCols := [][2]string{{"amount_col", source.Parser.AmountCol}}
	if source.Parser.SplitAmount() {
		amountCols = [][2]string{{"debit_col", source.Parser.DebitCol}, {"credit_col", source.Parser.CreditCol}}
	}
	for _, col := range amountCols {
		if !hasHeader(headerSet, col[1]) {
			logf("[x] %s %q not found in input fields\n", col[0], col[1])
			valid = false
		} else {
			logf("[ok] %s %q found\n", col[0], col[1])
		}
	}

	if source.Parser.CurrencyCol != "" && !hasHeader(headerSet, source.Parser.CurrencyCol) {
		logf("[x] currency_col %q not found in input fields\n", source.Parser.CurrencyCol)
		valid = false
	} else {
		logf("[ok] currency_col %q found\n", source.Parser.CurrencyCol)
	}

	if source.Parser.NameCol != "" && !hasHeader(headerSet, source.Parser.NameCol) {
		logf("[x] name_col %q not found in input fields\n", source.Parser.NameCol)
		valid = false
	} else {
		logf("[ok] name_col %q found\n", source.Parser.NameCol)
	}

	if source.Parser.RefCol != "" && !hasHeader(headerSet, source.Parser.RefCol) {
		logf("[x] ref_col %q not found in input fields\n", source.Parser.RefCol)
		valid = false
	} else {
		logf("[ok] ref_col %q found\n", source.Parser.RefCol)
	}
	if source.Parser.SettlementCol != "" {
		if !hasHeader(headerSet, source.Parser.SettlementCol) {
			logf("[x] settlement_col %q not found in input fields\n", source.Parser.SettlementCol)
			valid = false
		} else {
			logf("[ok] settlement_col %q found\n", source.Parser.SettlementCol)
		}
	}
	for _, col := range parser.NewRowFilter(source.Parser.Filter).Columns() {
		if !hasHeader(headerSet, col) {
			logf("[x] filter column %q not found in input fields\n", col)
			valid = false
		} else {
			logf("[ok] filter column %q found\n", col)
		}
	}
	if source.Parser.Financials != nil {
		financialColumns := make(map[string]string, len(source.Parser.Financials.Fields)+2)
		for name, col := range source.Parser.Financials.Fields {
			financialColumns[name] = col
		}
		if source.Parser.Financials.GrossCol != "" {
			financialColumns["gross"] = source.Parser.Financials.GrossCol
		}
		if source.Parser.Financials.NetCol != "" {
			financialColumns["net"] = source.Parser.Financials.NetCol
		}
		for name, col := range financialColumns {
			if !hasHeader(headerSet, col) {
				logf("[x] financial field %q column %q not found in input fields\n", name, col)
				valid = false
			} else {
				logf("[ok] financial field %q column %q found\n", name, col)
			}
		}
	}

	if !valid {
		logf("Available columns: %s\n", strings.Join(headers, ", "))
		return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("source %q does not match file %q", name, filePath), diagnosticCodeInputMismatch)
	}

	if rows > 0 {
		result, err := sample.Validate(ctx, filePath, source.Parser, rows)
		if err != nil {
			return inputErrFrom(attributeLimitSource(err, name), fmt.Sprintf("failed to parse sample rows: %v", err), diagnosticCodeInputMismatch)
		}
		// Sampled rows the source would skip (on_row_error: skip, or a blank
		// amount under skip_blank_amount) are reported as warnings. If no
		// sampled row parses, the mapping or layout is wrong and skipping
		// would drop the whole file, so that still fails.
		canSkip := result.MixedCurrency == nil && result.SuccessfulRows > 0
		skipped, fatal := 0, 0
		for _, rowErr := range result.Errors {
			if canSkip && (source.Parser.SkipRowErrors() || (source.Parser.SkipBlankAmount && rowErr.BlankAmount)) {
				skipped++
				logf("[!] row %d: %s\n", rowErr.Row, rowErr.Message)
				continue
			}
			fatal++
			logf("[x] row %d: %s\n", rowErr.Row, rowErr.Message)
		}
		if skipped > 0 {
			logf("[!] %d of %d sampled rows failed to parse and would be skipped\n", skipped, result.RowsScanned)
		}
		if len(result.Errors) > 0 && result.MixedCurrency != nil {
			result.MixedCurrency.Source = name
			logf("[x] headers valid; %d of %d sampled rows failed to parse\n", len(result.Errors), result.RowsScanned)
			return mixedCurrencyErr(result.MixedCurrency)
		}
		if result.RowsRounded > 0 {
			logf("[!] %d of %d sampled rows have an amount with more decimals than multiplier %d can hold and would be rounded\n",
				result.RowsRounded, result.RowsScanned, source.Parser.Multiplier)
		}
		if fatal > 0 {
			logf("[x] headers valid; %d of %d sampled rows failed to parse\n", fatal, result.RowsScanned)
			return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("source %q has invalid sample rows", name), diagnosticCodeInputMismatch)
		}
		if result.RowsFiltered > 0 {
			logf("[ok] %d sampled rows parsed, %d excluded by filter\n", result.SuccessfulRows, result.RowsFiltered)
		} else {
			logf("[ok] %d sampled rows parsed\n", result.SuccessfulRows)
		}
	}

	logf("[OK] source %q matches file %q\n", name, filePath)
	return nil
}

func hasHeader(headers map[string]bool, name string) bool {
	return headers[strings.ToLower(strings.TrimSpace(name))]
}

// schemaOutput is the machine-readable description emitted by `reconify config schema`.
// It is hand-authored to stay stable and readable — not generated via reflection.
type schemaOutput struct {
	Version            string                              `json:"version"`
	ConfigSchema       map[string]interface{}              `json:"config_schema"`
	OutputFormats      map[string]schemas.FormatCapability `json:"output_formats"`
	NDJSONEvents       map[string]string                   `json:"ndjson_event_types"`
	ExitCodes          map[string]string                   `json:"exit_codes"`
	ResultSchemaID     string                              `json:"result_schema_id"`
	ResultSchema       json.RawMessage                     `json:"result_schema"`
	DiagnosticSchemaID string                              `json:"diagnostic_schema_id"`
	DiagnosticSchema   json.RawMessage                     `json:"diagnostic_schema"`
}

func newConfigSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print machine-readable schema for reconify.yaml and output formats",
		Long: `Print a JSON document describing the valid fields for reconify.yaml,
supported output formats, NDJSON event types, and exit codes.
Agents can call this once to self-bootstrap context without reading the source code.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			out := schemaOutput{
				Version:            cliVersion,
				ResultSchemaID:     schemas.ResultSchemaV1,
				ResultSchema:       schemas.ResultV1(),
				DiagnosticSchemaID: schemas.DiagnosticSchemaV1,
				DiagnosticSchema:   schemas.DiagnosticV1(),
				ConfigSchema: map[string]interface{}{
					"version": map[string]interface{}{
						"type": "integer", "required": true, "value": 1,
						"description": "Schema version. Must be 1.",
					},
					"timezone": map[string]interface{}{
						"type": "string", "required": false,
						"description": "IANA timezone (e.g. UTC, America/New_York). Overrides parser.tz when set.",
					},
					"limits": configSchemaLimits(),
					"index": map[string]interface{}{
						"type": "object", "required": false,
						"fields": map[string]interface{}{
							"backend": map[string]interface{}{
								"type": "string", "enum": []string{"memory", "disk", "auto", "partitioned"}, "default": "memory",
								"description": "memory (fastest), disk (lower RAM via SQLite), auto (resource-aware selection), partitioned (bounded-memory CSV reconciliation for one-to-one and eligible multi-counterpart runs).",
							},
							"spill_dir": map[string]interface{}{
								"type": "string", "required": false,
								"description": "Directory for disk index temp files. Uses OS temp dir when empty.",
							},
							"auto_max_right_file_mb": map[string]interface{}{
								"type": "integer", "default": 2048,
								"description": "Right-file size threshold in MB at which the auto backend switches to disk.",
							},
							"max_memory_mb": map[string]interface{}{
								"type": "integer", "required": false,
								"description": "Maximum estimated memory budget for index selection; zero leaves it uncapped.",
							},
							"max_temp_disk_mb": map[string]interface{}{
								"type": "integer", "required": false,
								"description": "Maximum estimated temporary-disk budget for disk or partitioned indexing; zero leaves it uncapped.",
							},
						},
					},
					"sources": map[string]interface{}{
						"type": "map[name]source", "required": true,
						"description": "Map of source names to source configs.",
						"value_schema": map[string]interface{}{
							"file_pattern": map[string]interface{}{
								"type": "string", "required": true,
								"description": "Glob pattern for input files, relative to the config file directory.",
							},
							"parser": map[string]interface{}{
								"type": "object", "required": true,
								"fields": map[string]interface{}{
									"type":               map[string]interface{}{"type": "string", "enum": []string{"csv", "json", "xlsx", "ofx", "camt053", "mt940", "auto"}, "default": "auto", "description": "Input format. auto detects from file extension: .csv, .tsv, and .txt are csv; .json and .ndjson are json; .xlsx and .xlsm are xlsx; .ofx and .qfx are ofx; .sta, .mt940, and .940 are mt940; .xml is camt053 when its root is a camt.053 Document. The bank statement types ofx, camt053, and mt940 need no column mapping: each entry is read into fixed fields (see `reconify capabilities`, parser.statement_fields), date_col, amount_col, currency_col, ref_col, and name_col default to date, amount, currency, reference, and counterparty, multiplier defaults to 100, and their balances are reported in summary.balances[]. Write type: camt053 explicitly for .xml files."},
									"delimiter":          map[string]interface{}{"type": "string", "enum": config.Delimiters, "required": false, "description": "Field separator of a csv source: \",\", \";\", \"\\t\" (tab; write it double-quoted in YAML), or \"|\". Explicit values always win. When unset, .tsv is tab, .txt is detected from the header and first lines, and every other file (.csv included) is comma. Ignored for json and xlsx."},
									"header_row":         map[string]interface{}{"type": "integer", "minimum": 1, "maximum": config.MaxHeaderRow, "required": false, "description": "1-based physical row holding the column names of a csv or xlsx source (default 1). Rows above it (titles, an account number, a period, blank lines) are ignored; for csv it counts lines. Locations and skipped rows keep physical row numbers, so with header_row: 4 the first data row is row 5. inspect detects it. Leave rows after the table (totals, a closing balance) out with filter or on_row_error: skip."},
									"date_col":           map[string]interface{}{"type": "string", "required": true, "description": "Column name for transaction date. Optional for ofx, camt053, and mt940 (default date; value_date is the other date field)."},
									"date_layout":        map[string]interface{}{"type": "string", "required": true, "description": "Go time layout (e.g. 2006-01-02). NOT strftime format. Not used by ofx, camt053, and mt940, whose dates are fixed."},
									"amount_col":         map[string]interface{}{"type": "string", "required": false, "description": "Column name for the signed transaction amount. Required unless debit_col and credit_col are set; mutually exclusive with them."},
									"debit_col":          map[string]interface{}{"type": "string", "required": false, "description": "Debit column of a split-amount export (ledgers, FEC). Set together with credit_col instead of amount_col. Each row fills one side; the other is empty or zero."},
									"credit_col":         map[string]interface{}{"type": "string", "required": false, "description": "Credit column of a split-amount export. Set together with debit_col instead of amount_col."},
									"sign":               map[string]interface{}{"type": "string", "enum": []string{"debit_positive", "credit_positive"}, "default": "debit_positive", "description": "Split-amount sign. debit_positive: amount = debit - credit (ledger convention). credit_positive: amount = credit - debit (bank-statement convention, credits are money in). Only valid with debit_col and credit_col."},
									"multiplier":         map[string]interface{}{"type": "integer", "required": true, "description": "Multiply parsed amount to convert to minor units (e.g. 100 for dollar→cents). Optional for ofx, camt053, and mt940 (default 100; set 1 for JPY, 1000 for KWD)."},
									"decimal":            map[string]interface{}{"type": "string", "default": ".", "description": "Decimal separator character."},
									"thousands":          map[string]interface{}{"type": "string", "default": "", "description": "Thousands separator to strip before parsing."},
									"currency_col":       map[string]interface{}{"type": "string", "required": false, "description": "Column name for currency code."},
									"currency":           map[string]interface{}{"type": "string", "required": false, "description": "ISO 4217 code of a source whose file does not name its currency (e.g. USD). Applies to rows with no currency of their own: a code in currency_col or in the amount cell wins. Rows then take part in the single-currency check, so a source stated as EUR against a USD one fails like any mixed currency."},
									"name_col":           map[string]interface{}{"type": "string", "required": false, "description": "Column name for counterpart name. Required when pair name_mode is tokens."},
									"ref_col":            map[string]interface{}{"type": "string", "required": false, "description": "Column name for transaction reference/ID used in matching."},
									"ref_pattern":        map[string]interface{}{"type": "string", "required": false, "description": "Go regular expression applied to ref_col. The first capture group becomes the reference; rows without a capture have an empty reference."},
									"group_col":          map[string]interface{}{"type": "string", "required": false, "description": "Column for duplicate grouping key. Falls back to ref_col when absent."},
									"settlement_col":     map[string]interface{}{"type": "string", "required": false, "description": "Column identifying the settlement unit a row belongs to (batch ID, payout ID, remittance run). Selected by a pass with group_by: settlement_key. Unlike group_col it never affects duplicate detection."},
									"tz":                 map[string]interface{}{"type": "string", "required": false, "description": "IANA timezone for dates without timezone info. Overridden by top-level timezone."},
									"sheet":              map[string]interface{}{"type": "string", "required": false, "description": "Sheet name for xlsx files. Uses first sheet when empty."},
									"skip_raw":           map[string]interface{}{"type": "boolean", "default": false, "description": "Skip allocating the Raw field map. Reduces memory for large files."},
									"strict_amounts":     map[string]interface{}{"type": "boolean", "default": false, "description": "Reject currency symbols and codes in amounts. By default one leading or trailing symbol or ISO 4217 code ($1,234.56, 1 234,56 €, EUR 12,00) is ignored, a trailing minus (45.00-) is read as negative, and a column mixing currencies fails with INPUT_MIXED_CURRENCY."},
									"on_extra_precision": map[string]interface{}{"type": "string", "enum": []string{"round", "fail"}, "default": "round", "description": "What an amount with more decimals than multiplier can hold does (1.005 with multiplier 100; trailing zeros lose nothing). round rounds half away from zero, counts the row in summary.inputs[].rows_rounded, lists the cell in rounded_rows, and warns rounded_rows. fail makes the row a ROW_PARSE_ERROR, which on_row_error then decides. Covers the amount, debit and credit, financials, balance.running_col, and the opening and closing balances a bank statement states. Those balances are not rows: round warns rounded_balance and sets opening_rounded_from or closing_rounded_from in summary.balances[], and fail refuses the file with INPUT_STATEMENT_INVALID, reason extra_precision, whatever on_row_error says."},
									"on_row_error":       map[string]interface{}{"type": "string", "enum": []string{"fail", "skip"}, "default": "fail", "description": "What a row whose date, amount, or financial column is empty or unparseable does. fail stops with ROW_PARSE_ERROR (exit 2) naming the row and column. skip leaves the row out of matching, counts it in summary.inputs[].rows_skipped, and lists it (row, column, value, reason) in summary.inputs[].skipped_rows. Mixed currencies and malformed CSV still fail."},
									"skip_blank_amount":  map[string]interface{}{"type": "boolean", "default": false, "description": "Leave out rows whose amount (amount_col, or both debit_col and credit_col) is blank, such as draft invoices and memo lines, even when their date is blank too. Other row errors still follow on_row_error. Skipped rows are reported in summary.inputs[].skipped_rows."},
									"balance": map[string]interface{}{"type": "object", "required": false, "description": "Statement balances of this source's input. The summary then reports summary.balances[] with opening, movement (sum of the amounts of rows that entered matching), and closing balance, and cross-checks closing against opening + movement: a difference sets status diff and warns balance_mismatch (often missing rows or a truncated export). Set at least one field; explicit balances win over running_col. Movement excludes rows dropped by filter or on_row_error: skip. A diff does not change the exit code.", "fields": map[string]interface{}{
										"running_col":   map[string]interface{}{"type": "string", "required": false, "description": "Column holding the balance after each row, parsed like the amount. Rows may be oldest or newest first; blank cells are ignored. Opening is derived from the oldest row with a balance, closing is the newest. Alone it only checks rows between the first and last balance; set opening_minor and closing_minor too to catch an export truncated at either end."},
										"opening_minor": map[string]interface{}{"type": "integer", "required": false, "description": "Opening balance for the period, in minor units."},
										"closing_minor": map[string]interface{}{"type": "integer", "required": false, "description": "Closing balance stated for the period, in minor units."},
									}},
									"statement": map[string]interface{}{"type": "object", "required": false, "description": "Options for the bank statement types.", "fields": map[string]interface{}{
										"split_batches": map[string]interface{}{"type": "boolean", "default": false, "description": "camt053 only. Emit one row per transaction detail (TxDtls) of a batched entry instead of one row per entry (Ntry). The details' amounts must sum to the entry amount, otherwise the entry is a ROW_PARSE_ERROR (column TxDtls/Amt) that on_row_error decides. batch_entry holds the entry's position so split rows can be grouped back."},
									}},
									"filter": map[string]interface{}{"type": "array[condition]", "required": false, "description": "Keep only rows matching every condition, evaluated on trimmed raw cell values before normalization (case-sensitive). Excluded rows are counted in summary.inputs, not reported as errors. A missing filter column is an error.", "item_schema": map[string]interface{}{
										"column": map[string]interface{}{"type": "string", "required": true, "description": "Raw input column to test."},
										"equals": map[string]interface{}{"type": "string", "required": false, "description": "Keep rows whose value equals this string."},
										"in":     map[string]interface{}{"type": "array[string]", "required": false, "description": "Keep rows whose value is one of these strings."},
										"prefix": map[string]interface{}{"type": "string", "required": false, "description": "Keep rows whose value starts with this string."},
									}, "constraints": "Exactly one of equals, in, or prefix per condition."},
									"financials": map[string]interface{}{"type": "object", "required": false, "description": "Optional normalized monetary fields and source-local fee expectations.", "fields": map[string]interface{}{
										"gross_col": map[string]interface{}{"type": "string", "required": false}, "net_col": map[string]interface{}{"type": "string", "required": false},
										"fields":       map[string]interface{}{"type": "map[name]string", "required": false},
										"expectations": map[string]interface{}{"type": "map[name]expectation", "required": false, "description": "Exactly one of field, fixed, percentage, fixed_plus_percentage, or components per expectation."},
									}},
								},
							},
						},
					},
					"three_way": configSchemaThreeWay(),
					"pairs": map[string]interface{}{
						"type": "map[name]pair", "required": true,
						"description": "Map of pair names to reconciliation pair configs.",
						"value_schema": map[string]interface{}{
							"left":                   map[string]interface{}{"type": "string", "required": true, "description": "Name of the left source."},
							"right":                  map[string]interface{}{"type": "string", "required": false, "description": "Name of a single right source. Use rights for multiple counterparts."},
							"rights":                 map[string]interface{}{"type": "array[string]", "required": false, "description": "Names of multiple right sources for 1-N reconciliation. Mutually exclusive with right."},
							"date_window":            map[string]interface{}{"type": "string", "default": "0d", "description": "Allowed date difference between matched transactions (e.g. 1d, 2d). 0d requires exact date match."},
							"amount_tolerance_minor": map[string]interface{}{"type": "integer", "default": 0, "description": "Allowed amount difference in minor units before reporting amount_diff."},
							"name_mode":              map[string]interface{}{"type": "string", "enum": []string{"none", "tokens"}, "required": false, "description": "none = match by reference only; tokens = also match by tokenized counterpart name. Optional when passes is explicitly set (name_mode=tokens is rejected when passes is set)."},
							"name_match_threshold":   map[string]interface{}{"type": "float", "default": 0.5, "description": "Minimum token match ratio (0–1) when name_mode is tokens."},
							"passes": map[string]interface{}{
								"type": "array[pass]", "required": false,
								"description": "Explicit reconciliation pass pipeline. Inferred from name_mode when absent.",
								"item_schema": map[string]interface{}{
									"type":             map[string]interface{}{"type": "string", "enum": []string{"reference_one_to_one", "name_tokens_one_to_one", "amount_date_one_to_one", "one_to_many", "many_to_many", "subset_sum"}, "required": true},
									"group_by":         map[string]interface{}{"type": "string", "enum": config.GroupByKeys, "required": false, "description": "Settlement-unit key. one_to_many and many_to_many group rows by it (default reference). subset_sum, when set, only searches right rows sharing the left row's non-empty key; unset means no key scoping. settlement_key requires parser.settlement_col on every source of the pair; date groups by calendar day and is not supported by the partitioned backend."},
									"max_candidates":   map[string]interface{}{"type": "integer", "default": 24, "required": false, "description": "subset_sum only. Maximum eligible right rows per left row; more emits subset_sum_skipped with reason candidate_limit_exceeded."},
									"max_subset_size":  map[string]interface{}{"type": "integer", "default": 8, "required": false, "description": "subset_sum only. Largest subset searched."},
									"max_alternatives": map[string]interface{}{"type": "integer", "default": 3, "required": false, "description": "subset_sum only. Maximum alternatives reported in a subset_sum_ambiguous event; alternatives_truncated is true when more exist."},
									"timeout_ms":       map[string]interface{}{"type": "integer", "default": 50, "required": false, "description": "subset_sum only. Per-left-row search deadline; exceeding it emits subset_sum_skipped with reason timeout."},
									"candidate_filters": map[string]interface{}{"type": "object", "required": false, "description": "subset_sum only. Candidate constraints applied before search. All default to true when the field is omitted; an explicit value is used as written.", "fields": map[string]interface{}{
										"currency":    map[string]interface{}{"type": "boolean", "default": true, "description": "Require the left row's currency when both rows have one."},
										"date_window": map[string]interface{}{"type": "boolean", "default": true, "description": "Require the pair's date_window."},
										"same_sign":   map[string]interface{}{"type": "boolean", "default": true, "description": "Require the left row's amount sign."},
									}},
								},
							},
						},
					},
				},
				OutputFormats: formatMetadataForConfigSchema(),
				// Event names match engine/format.go ndjsonWriter exactly.
				// Each line is {"type":"<name>","data":{...}}.
				NDJSONEvents: capabilityNDJSONEvents(),
				ExitCodes:    capabilityExitCodes(),
			}

			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(out)
		},
	}
}

// resolvePairName returns the pair to run. An explicit name is returned as is
// (callers report unknown names themselves). When name is empty, a config with
// exactly one pair defaults to it; otherwise the CONFIG_INVALID diagnostic lists
// the available pair names in details.pairs.
func resolvePairName(cfg *config.Config, name string) (string, error) {
	if name != "" {
		return name, nil
	}
	pairs := make([]string, 0, len(cfg.Pairs))
	for pairName := range cfg.Pairs {
		pairs = append(pairs, pairName)
	}
	sort.Strings(pairs)
	if len(pairs) == 1 {
		return pairs[0], nil
	}
	msg := "--pair is required: config defines no pairs"
	if len(pairs) > 1 {
		msg = fmt.Sprintf("--pair is required: config defines %d pairs (%s)", len(pairs), strings.Join(pairs, ", "))
	}
	return "", configErrDetails(msg, map[string]any{"pairs": pairs})
}
