package cli

import (
	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/profile"
	"github.com/reconifyhq/reconify/schemas"
)

func capabilityFormats() map[string]schemas.FormatCapability {
	return map[string]schemas.FormatCapability{
		"reconcile": {
			Formats:                 []string{"json", "json-stream", "ndjson", "csv", "table"},
			Default:                 "json",
			StreamingFormats:        []string{"ndjson", "csv", "json-stream"},
			AuditCompatible:         []string{"json", "json-stream", "ndjson"},
			DeterministicCompatible: []string{"json"},
		},
		"parse": {
			Formats:          []string{"ndjson", "csv", "table", "json"},
			Default:          "ndjson",
			StreamingFormats: []string{"ndjson", "csv"},
		},
		"inspect": {
			Formats: []string{"json"},
			Default: "json",
		},
		"cells": {
			Formats: []string{"json"},
			Default: "json",
		},
		"duplicates": {
			Formats: []string{"json", "csv", "table"},
			Default: "json",
		},
		"three-way": {
			Formats: []string{"json", "csv", "table"},
			Default: "json",
		},
		"config infer": {
			Formats: []string{"json"},
			Default: "json",
		},
		"explain": {
			Formats: []string{"json"},
			Default: "json",
		},
		"verify": {
			Formats: []string{"json", "text"},
			Default: "json",
		},
	}
}

func capabilityNDJSONEvents() map[string]string {
	return map[string]string{
		"run_info":                 "Run provenance: tool version, file hashes, timestamps; --auto also includes the exact inferred config and mapping confidence. Emitted by --audit or --auto. Always the first line. Payload: RunInfo.",
		"match":                    "Left+right pair that reconciled cleanly. Payload: {left: Transaction, right: Transaction}.",
		"amount_diff":              "Reference matched but amount differs beyond amount_tolerance_minor. Payload: {left, right, diff_minor}.",
		"timing_diff":              "Reference+amount matched but date is outside date_window. Payload: {left, right, days_diff}.",
		"unmatched_left":           "Left transaction with no match on the right side. Payload: Transaction.",
		"unmatched_right":          "Right transaction with no match on the left side. Payload: Transaction.",
		"grouped_match":            "One left matched to N rights (one_to_many pass). Payload: {left, rights: []Transaction}.",
		"grouped_amount_diff":      "Grouped match where sum of right amounts differs beyond tolerance. Payload: {left, rights, diff_minor}.",
		"grouped_timing_diff":      "Grouped match where at least one right date is outside date_window. Payload: {left, rights, days_diff}.",
		"many_to_many_match":       "M left rows matched to N right rows by shared group key. Payload: {lefts: []Transaction, rights: []Transaction}.",
		"many_to_many_amount_diff": "N:M grouped match where summed left and right amounts differ beyond tolerance. Payload: {lefts, rights, diff_minor}.",
		"many_to_many_timing_diff": "N:M grouped match where at least one cross-side date is outside date_window. Payload: {lefts, rights, days_diff}.",
		"subset_sum_match":         "One left row matched to a bounded subset of right rows summing within tolerance (subset_sum pass). Payload: {left, rights: []Transaction}.",
		"subset_sum_ambiguous":     "Multiple valid right-row subsets sum within tolerance of the left row; manual review required. Payload: {left, alternatives: [][]Transaction}.",
		"subset_sum_skipped":       "Left row skipped by the subset_sum pass because its candidate pool or search exceeded configured bounds. Payload: {left, reason}.",
		"financial_effect_match":   "Configured financial expectation matched. Payload: FinancialEffectFinding.",
		"financial_effect_diff":    "Configured financial expectation exceeded tolerance. Payload: FinancialEffectFinding.",
		"financial_unchecked":      "Mapped financial field had no expectation rule; informational only. Payload: FinancialEffectFinding.",
		"settlement_match":         "Gross-to-net settlement identity matched within tolerance. Payload: SettlementFinding.",
		"settlement_diff":          "Gross-to-net settlement identity differed beyond tolerance. Payload: SettlementFinding.",
		"ambiguous_group":          "Multiple rows share a reference or compete on amount and date. Manual review required. Payload: {reference, left_rows, rights, reason?}.",
		"duplicate":                "Transactions within the same source sharing the same reference. Payload: {source, reference, transactions}.",
		"source_summary":           "Per-counterpart summary for 1-N runs. One per counterpart, before final summary. Payload: {source: string, summary: Summary}.",
		"warning":                  "Something about the input data that the counts alone do not show. Emitted before the summary. Payload: {code: skipped_rows|rounded_rows|rounded_balance|empty_currency|balance_mismatch, message}.",
		"summary":                  "Aggregate counts and match rate. Always the last line. Payload: Summary.",
	}
}

func capabilityExitCodes() map[string]string {
	return map[string]string{
		"0": "Success.",
		"1": "Unexpected or internal error.",
		"2": "Config, validation, usage, or verification error (bad YAML, missing pair/source, column not found, unknown command or flag, wrong argument count, failing verify check). The diagnostic code distinguishes them.",
		"3": "Reconcile completed with unmatched rows. Only returned when --fail-if-unmatched is set.",
		"4": "Reconcile completed with exception events (amount_diff, timing_diff, financial, settlement, ambiguous_group, or unmatched), only when --fail-if-exceptions is set; takes precedence over exit code 3 when both flags are set. Also returned by duplicates when --fail-if-duplicates is set and duplicate groups were found, and by three-way when --fail-if-exceptions is set and any line is an exception.",
	}
}

func capabilityCommands() map[string]schemas.CommandCapability {
	return map[string]schemas.CommandCapability{
		"capabilities":           {Description: "Describe the installed Reconify Engine interface and its versioned schemas.", Interactive: false},
		"config check-source":    {Description: "Check whether an input file matches a configured source mapping.", Interactive: false},
		"config infer":           {Description: "Infer a confidence-gated reconify.yaml proposal from two input files.", Interactive: false},
		"three-way":              {Description: "Match purchase order, goods receipt, and invoice lines by PO number and line or item, checking quantities and unit prices against tolerances; emits reconify.engine.three-way.v1.", Interactive: false},
		"duplicates":             {Description: "Find duplicate payments within one file by exact key or fuzzy amount, date, and counterparty name; emits reconify.engine.duplicates.v1.", Interactive: false},
		"explain":                {Description: "Summarize a completed reconciliation result deterministically.", Interactive: false},
		"config schema":          {Description: "Print the machine-readable configuration and output metadata schema.", Interactive: false},
		"config validate":        {Description: "Validate a reconify.yaml configuration and name unknown keys, which have no effect.", Interactive: false},
		"config init":            {Description: "Interactively create a reconify.yaml configuration from sample files.", Interactive: true},
		"inspect":                {Description: "Deterministically profile an input file's format and column types before writing a config.", Interactive: false},
		"cells":                  {Description: "Read one worksheet of an xlsx workbook as cells (value, formula, number format, type, merged ranges, hidden rows and columns), for reports such as a P&L that are not transaction lists; emits reconify.engine.cells.v1.", Interactive: false},
		"mcp":                    {Description: "Serve the Reconify Engine MCP server over stdio for MCP clients.", Interactive: false},
		"parse":                  {Description: "Parse an input file according to a configured source parser.", Interactive: false},
		"reconcile":              {Description: "Run a configured or confidence-gated auto-inferred reconciliation and emit result events.", Interactive: false},
		"schema capabilities":    {Description: "Print the published capabilities schema.", Interactive: false},
		"schema config-proposal": {Description: "Print the published config proposal schema.", Interactive: false},
		"schema diagnostic":      {Description: "Print the published structured diagnostic schema.", Interactive: false},
		"schema duplicates":      {Description: "Print the published duplicates report schema.", Interactive: false},
		"schema three-way":       {Description: "Print the published three-way match report schema.", Interactive: false},
		"schema cells":           {Description: "Print the published worksheet cells schema.", Interactive: false},
		"schema explanation":     {Description: "Print the published explanation schema.", Interactive: false},
		"schema profile":         {Description: "Print the published file profile schema.", Interactive: false},
		"schema result":          {Description: "Print the published reconciliation result schema.", Interactive: false},
		"schema verification":    {Description: "Print the published verification schema.", Interactive: false},
		"verify":                 {Description: "Verify reconify.yaml, result.json, and explanation.json: valid config, matching source files, reproducible result, consistent explanation.", Interactive: false},
	}
}

func capabilityMatching() schemas.MatchingCapabilities {
	return schemas.MatchingCapabilities{
		Passes: []schemas.MatchingPass{
			{
				Type:        config.PassTypeReferenceOneToOne,
				Description: "Match one left row to one right row by reference, amount, and date window.",
				Cardinality: "one_to_one",
				Requires:    []string{"reference"},
			},
			{
				Type:        config.PassTypeNameTokensOneToOne,
				Description: "Match remaining rows one-to-one by token similarity of counterpart names.",
				Cardinality: "one_to_one",
				Requires:    []string{"name"},
			},
			{
				Type:        config.PassTypeAmountDateOneToOne,
				Description: "Match pairs within amount and UTC calendar-day tolerances when at least one row has no reference. Competing candidates become ambiguous_group events.",
				Cardinality: "one_to_one",
				Requires:    []string{"amount", "date"},
			},
			{
				Type:        config.PassTypeOneToMany,
				Description: "Match one left row to multiple right rows by a shared group key.",
				Cardinality: "one_to_many",
				GroupBy:     append([]string(nil), config.GroupByKeys...),
			},
			{
				Type:        config.PassTypeManyToMany,
				Description: "Match multiple left rows to multiple right rows by a shared group key.",
				Cardinality: "many_to_many",
				GroupBy:     append([]string(nil), config.GroupByKeys...),
			},
			{
				Type:        config.PassTypeSubsetSum,
				Description: "Match one left row to a bounded subset of right rows whose amounts sum within tolerance; no shared key required. An optional group_by scopes candidates to one settlement unit.",
				Cardinality: "one_to_many",
				GroupBy:     append([]string(nil), config.GroupByKeys...),
			},
		},
		DefaultPasses: []string{config.PassTypeReferenceOneToOne},
		GroupKeys:     append([]string(nil), config.GroupByKeys...),
	}
}

func capabilityErrorCodes() map[string]schemas.ErrorCodeCapability {
	return map[string]schemas.ErrorCodeCapability{
		diagnosticCodeConfigInvalid: {
			Category: diagnosticCategoryConfig, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "Configuration or command validation failed.",
		},
		diagnosticCodeInputUnreadable: {
			Category: diagnosticCategoryInput, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "An input file could not be read.",
		},
		diagnosticCodeInputLimitExceeded: {
			Category: diagnosticCategoryInput, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "An input file exceeded a safety limit (see `limits`). Reading stops at the first breach. details.limit names the limit, details.value the observed value, details.max the configured maximum, details.source the source name (or the file path when no source mapping applies), details.file the path, and details.row the data row when the breach is tied to one.",
		},
		diagnosticCodeInputMismatch: {
			Category: diagnosticCategoryInput, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "An input file does not match its configured source mapping.",
		},
		diagnosticCodeInputStatementInvalid: {
			Category: diagnosticCategoryInput, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "A bank statement file (ofx, camt053, mt940) cannot be read as a whole. details.reason is malformed, doctype_forbidden (a DOCTYPE or entity declaration, refused to rule out entity expansion), depth_exceeded, unsupported_document (not a statement of the configured format), charset_unsupported, or extra_precision (a stated balance with more decimals than parser.multiplier can hold, under parser.on_extra_precision: fail); details name the format, source, file, line when known, and a detail message. A single entry that does not parse is ROW_PARSE_ERROR instead.",
		},
		diagnosticCodeRowParseError: {
			Category: diagnosticCategoryInput, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "A data row's configured date, amount, or financial column is empty or does not parse, or its amount has more decimals than the multiplier can hold under parser.on_extra_precision: fail. details name the source, file, physical row (1-based; the header is row 1, or parser.header_row), sheet for XLSX, column, raw value, and reason. Set parser.on_row_error: skip to leave such rows out of matching and list them in summary.inputs[].skipped_rows instead.",
		},
		diagnosticCodeInferenceAmbiguous: {
			Category: diagnosticCategoryInference, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "Inference could not select confident date, amount, or reference mappings.",
		},
		diagnosticCodeInteractiveUnsupported: {
			Category: diagnosticCategoryConfig, LegacyCode: "config_error", ExitCode: ErrCodeConfig,
			Description: "The requested command requires interactive input and cannot run in agent mode.",
		},
		diagnosticCodeExecutionFailed: {
			Category: diagnosticCategoryExecution, LegacyCode: "error", ExitCode: 1,
			Description: "Execution or output failed unexpectedly.",
		},
		diagnosticCodeUnmatchedRows: {
			Category: diagnosticCategoryExecution, LegacyCode: "unmatched", ExitCode: ErrCodeUnmatched,
			Description: "Reconciliation completed with unmatched rows under --fail-if-unmatched.",
		},
		diagnosticCodeExceptionsFound: {
			Category: diagnosticCategoryExecution, LegacyCode: "exceptions", ExitCode: ErrCodeExceptions,
			Description: "Reconciliation completed with exception events under --fail-if-exceptions.",
		},
		diagnosticCodeThreeWayExceptions: {
			Category: diagnosticCategoryExecution, LegacyCode: "exceptions", ExitCode: ErrCodeExceptions,
			Description: "The three-way match completed with not_ordered, not_received, quantity_variance, or price_variance lines under --fail-if-exceptions.",
		},
		diagnosticCodeDuplicatesFound: {
			Category: diagnosticCategoryExecution, LegacyCode: "duplicates", ExitCode: ErrCodeExceptions,
			Description: "The duplicate scan completed and found duplicate groups under --fail-if-duplicates.",
		},
		diagnosticCodeUsageError: {
			Category: diagnosticCategoryUsage, LegacyCode: "config_error", ExitCode: ErrCodeUsage,
			Description: "Unknown command or flag, wrong argument count, or an invalid flag value. details.usage holds the usage line; details.did_you_mean names the closest valid command or flag.",
		},
		diagnosticCodeVerificationFailed: {
			Category: diagnosticCategoryVerification, LegacyCode: "config_error", ExitCode: ErrCodeVerification,
			Description: "reconify verify found one or more failing checks.",
		},
		diagnosticCodeInternalError: {
			Category: diagnosticCategoryInternal, LegacyCode: "error", ExitCode: 1,
			Description: "An unexpected internal or command error occurred.",
		},
	}
}

func buildCapabilities() schemas.Capabilities {
	return schemas.Capabilities{
		Schema:           schemas.CapabilitiesSchemaV1,
		ProtocolVersion:  "v1",
		ProtocolVersions: []string{"v1"},
		Engine: schemas.EngineCapabilities{
			Name:    "Reconify Engine",
			Version: cliVersion,
		},
		Commands:    capabilityCommands(),
		Formats:     capabilityFormats(),
		Matching:    capabilityMatching(),
		ResultModes: []string{string(config.ResultModeAll), string(config.ResultModeExceptionsOnly), string(config.ResultModeSummaryOnly)},
		Schemas: map[string]string{
			"capabilities":    schemas.CapabilitiesSchemaV1,
			"config_proposal": schemas.ConfigProposalSchemaV1,
			"diagnostic":      schemas.DiagnosticSchemaV1,
			"duplicates":      schemas.DuplicatesSchemaV1,
			"three_way":       schemas.ThreeWaySchemaV1,
			"cells":           schemas.CellsSchemaV1,
			"explanation":     schemas.ExplanationSchemaV1,
			"profile":         schemas.ProfileSchemaV1,
			"result":          schemas.ResultSchemaV1,
			"verification":    schemas.VerificationSchemaV1,
		},
		ErrorCodes: capabilityErrorCodes(),
		ExitCodes:  capabilityExitCodes(),
		Limits:     capabilityLimits(),
		Parser:     capabilityParser(),
		Inspect:    capabilityInspect(),
	}
}

func capabilityInspect() *schemas.InspectCapabilities {
	return &schemas.InspectCapabilities{
		ProfileFields: []string{"delimiter", "header_row", "layout", "sheet", "sheets", "warnings"},
		SheetFields:   []string{"name", "index", "visible", "used_range", "rows", "columns", "header_row", "layout"},
		Layouts:       []string{profile.LayoutTable, profile.LayoutReport},
		WarningCodes:  []string{schemas.ProfileWarningNoTransactionColumns},
	}
}

func capabilityParser() *schemas.ParserCapabilities {
	return &schemas.ParserCapabilities{
		AmountModes: []schemas.AmountModeCapability{
			{
				Mode:        "single",
				ConfigKeys:  []string{"amount_col"},
				Description: "One signed amount column.",
			},
			{
				Mode:        "split",
				ConfigKeys:  []string{"debit_col", "credit_col", "sign"},
				Signs:       []string{config.AmountSignDebitPositive, config.AmountSignCreditPositive},
				Description: "Separate debit and credit columns, one filled per row (the other empty or zero). Amount is debit - credit (sign: debit_positive, default) or credit - debit (sign: credit_positive).",
			},
		},
		RowFilterOperators: []string{"equals", "in", "prefix"},
		Delimiters:         append([]string(nil), config.Delimiters...),
		RefPattern:         "Optional Go regular expression on ref_col. The first capture group is the reference, or empty if there is no capture.",
		HeaderRow: &schemas.HeaderRowCapability{
			Types: []string{"csv", "xlsx"}, Default: 1, Max: config.MaxHeaderRow,
			Description: "1-based physical row holding the column names; rows above it are ignored. For csv it counts lines, blank ones included. Locations and skipped rows keep physical row numbers. inspect detects it and reports header_row; config infer proposes it.",
		},
		InputTypes: []schemas.InputTypeCapability{
			{Type: "csv", Extensions: []string{".csv", ".tsv", ".txt"}, ColumnMapping: "required", Description: "Delimited text; see delimiters."},
			{Type: "json", Extensions: []string{".json", ".ndjson"}, ColumnMapping: "required", Description: "A JSON array of objects, or one object per line (NDJSON)."},
			{Type: "xlsx", Extensions: []string{".xlsx", ".xlsm"}, ColumnMapping: "required", Description: "An Excel workbook; parser.sheet picks the worksheet."},
			{Type: config.ParserTypeOFX, Extensions: []string{".ofx", ".qfx"}, ColumnMapping: "optional", Description: "OFX 1.x (SGML) or 2.x (XML) bank or credit card statement. One row per STMTTRN; LEDGERBAL is the closing balance."},
			{Type: config.ParserTypeCAMT053, Extensions: []string{".xml"}, ColumnMapping: "optional", Description: "ISO 20022 camt.053 statement, any version. One row per Ntry, or per TxDtls with parser.statement.split_batches; OPBD (else PRCD) and CLBD are the opening and closing balances. A .xml file is read as camt053 only when its root is a camt.053 Document."},
			{Type: config.ParserTypeMT940, Extensions: []string{".sta", ".mt940", ".940"}, ColumnMapping: "optional", Description: "SWIFT MT940 statement. One row per :61: line, with its :86: information; :60F:/:60M: and :62F:/:62M: are the opening and closing balances."},
		},
		StatementFields: append([]string(nil), config.StatementFields...),
	}
}

func formatMetadataForConfigSchema() map[string]schemas.FormatCapability {
	return capabilityFormats()
}
