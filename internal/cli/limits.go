package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/spf13/cobra"
)

const diagnosticCodeInputLimitExceeded = "INPUT_LIMIT_EXCEEDED"

// inputLimitSpec describes one input limit: its config key, flag, and the
// default applied under --agent (0 = no default).
type inputLimitSpec struct {
	key          string
	flag         string
	usage        string
	agentDefault int64
	fromConfig   func(config.LimitsCfg) *int64
	set          func(*parser.InputLimits, int64)
	get          func(parser.InputLimits) int64
}

// Agent-mode defaults are generous enough for real financial exports (Excel
// itself caps a cell at 32,767 characters and a sheet at 16,384 columns) but
// stop decompression bombs and single-record memory blowups. File size and row
// count have no agent default: large streaming inputs are a supported use case.
var inputLimitSpecs = []inputLimitSpec{
	{
		key: parser.LimitMaxInputBytes, flag: "max-input-bytes",
		usage:      "Reject an input file larger than this many bytes (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.MaxInputBytes },
		set:        func(l *parser.InputLimits, v int64) { l.MaxInputBytes = v },
		get:        func(l parser.InputLimits) int64 { return l.MaxInputBytes },
	},
	{
		key: parser.LimitMaxRows, flag: "max-rows",
		usage:      "Reject an input file with more than this many data rows (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.MaxRows },
		set:        func(l *parser.InputLimits, v int64) { l.MaxRows = v },
		get:        func(l parser.InputLimits) int64 { return l.MaxRows },
	},
	{
		key: parser.LimitMaxColumns, flag: "max-columns", agentDefault: 16384,
		usage:      "Reject a header, record, JSON object, or XLSX row with more than this many columns (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.MaxColumns },
		set:        func(l *parser.InputLimits, v int64) { l.MaxColumns = v },
		get:        func(l parser.InputLimits) int64 { return l.MaxColumns },
	},
	{
		key: parser.LimitMaxCellBytes, flag: "max-cell-bytes", agentDefault: 1 << 20,
		usage:      "Reject a CSV field, JSON value, XLSX cell, or bank statement text or tag larger than this many bytes (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.MaxCellBytes },
		set:        func(l *parser.InputLimits, v int64) { l.MaxCellBytes = v },
		get:        func(l parser.InputLimits) int64 { return l.MaxCellBytes },
	},
	{
		key: parser.LimitMaxRowBytes, flag: "max-row-bytes", agentDefault: 16 << 20,
		usage:      "Reject a CSV record, JSON row object, XLSX row, or bank statement entry larger than this many bytes (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.MaxRowBytes },
		set:        func(l *parser.InputLimits, v int64) { l.MaxRowBytes = v },
		get:        func(l parser.InputLimits) int64 { return l.MaxRowBytes },
	},
	{
		key: parser.LimitXLSXMaxUnzipBytes, flag: "xlsx-max-unzip-bytes", agentDefault: 2 << 30,
		usage:      "Reject an XLSX/XLSM workbook whose uncompressed size exceeds this many bytes (0 = excelize default, about 16 GB)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.XLSX.MaxUnzipBytes },
		set:        func(l *parser.InputLimits, v int64) { l.XLSXMaxUnzipBytes = v },
		get:        func(l parser.InputLimits) int64 { return l.XLSXMaxUnzipBytes },
	},
	{
		key: parser.LimitXLSXMaxXMLBytes, flag: "xlsx-max-xml-bytes",
		usage:      "Hold at most this many bytes of one XLSX worksheet in memory; larger worksheets spill to a temp file (0 = excelize default, 16 MiB)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.XLSX.MaxXMLBytes },
		set:        func(l *parser.InputLimits, v int64) { l.XLSXMaxXMLBytes = v },
		get:        func(l parser.InputLimits) int64 { return l.XLSXMaxXMLBytes },
	},
	{
		key: parser.LimitXLSXMaxSheets, flag: "xlsx-max-sheets", agentDefault: 1024,
		usage:      "Reject an XLSX/XLSM workbook with more than this many worksheets (0 = no limit)",
		fromConfig: func(l config.LimitsCfg) *int64 { return l.XLSX.MaxSheets },
		set:        func(l *parser.InputLimits, v int64) { l.XLSXMaxSheets = v },
		get:        func(l parser.InputLimits) int64 { return l.XLSXMaxSheets },
	},
}

// addInputLimitFlags registers the input limit flags on a command that reads
// source files.
func addInputLimitFlags(cmd *cobra.Command) {
	for _, spec := range inputLimitSpecs {
		cmd.Flags().Int64(spec.flag, 0, spec.usage)
	}
}

// resolveInputLimits merges, lowest precedence first: agent defaults (only
// under --agent), the config's limits block, and explicitly set flags. An
// explicit 0 in the config or on the command line disables a limit,
// including an agent default.
func resolveInputLimits(cmd *cobra.Command, cfg *config.Config) (parser.InputLimits, error) {
	var limits parser.InputLimits
	for _, spec := range inputLimitSpecs {
		value := int64(0)
		if agentMode {
			value = spec.agentDefault
		}
		if cfg != nil {
			if configured := spec.fromConfig(cfg.Limits); configured != nil {
				value = *configured
			}
		}
		if flag := cmd.Flags().Lookup(spec.flag); flag != nil && flag.Changed {
			flagValue, err := cmd.Flags().GetInt64(spec.flag)
			if err != nil {
				return limits, usageErr(cmd, fmt.Sprintf("--%s: %v", spec.flag, err), "")
			}
			if flagValue < 0 {
				return limits, usageErr(cmd, fmt.Sprintf("--%s must be 0 (no limit) or positive (got %d)", spec.flag, flagValue), "")
			}
			value = flagValue
		}
		spec.set(&limits, value)
	}
	if limits.XLSXMaxUnzipBytes > 0 && limits.XLSXMaxXMLBytes > limits.XLSXMaxUnzipBytes {
		return limits, configErrf("%s (%d) must not exceed %s (%d)",
			parser.LimitXLSXMaxXMLBytes, limits.XLSXMaxXMLBytes, parser.LimitXLSXMaxUnzipBytes, limits.XLSXMaxUnzipBytes)
	}
	return limits, nil
}

// inputLimitArgs renders limits as explicit flags, including zeros, so a
// nested command run enforces exactly these limits.
func inputLimitArgs(limits parser.InputLimits) []string {
	args := make([]string, 0, len(inputLimitSpecs))
	for _, spec := range inputLimitSpecs {
		args = append(args, fmt.Sprintf("--%s=%d", spec.flag, spec.get(limits)))
	}
	return args
}

// withInputLimits resolves the limits and returns a context carrying them. It
// also stores the context on cmd so helpers that call cmd.Context() see it.
func withInputLimits(cmd *cobra.Command, cfg *config.Config) (context.Context, error) {
	limits, err := resolveInputLimits(cmd, cfg)
	if err != nil {
		return cmd.Context(), err
	}
	ctx := parser.WithLimits(cmd.Context(), limits)
	cmd.SetContext(ctx)
	return ctx, nil
}

// inputLimitErr converts a *parser.LimitError anywhere in err's chain into the
// INPUT_LIMIT_EXCEEDED diagnostic. It returns nil when err carries no limit
// breach.
func inputLimitErr(err error) *Error {
	var limitErr *parser.LimitError
	if !errors.As(err, &limitErr) {
		return nil
	}
	source := limitErr.Source
	if source == "" {
		source = limitErr.File
	}
	details := map[string]any{
		"limit":  limitErr.Limit,
		"value":  limitErr.Value,
		"max":    limitErr.Max,
		"source": source,
		"file":   limitErr.File,
	}
	if limitErr.Row > 0 {
		details["row"] = limitErr.Row
	}
	flag := limitErr.Limit
	for _, spec := range inputLimitSpecs {
		if spec.key == limitErr.Limit {
			flag = spec.flag
		}
	}
	return newCLIError(ErrCodeConfig, "config_error", limitErr.Error(),
		diagnosticCodeInputLimitExceeded, diagnosticCategoryInput,
		fmt.Sprintf("The input exceeds a safety limit. Use a smaller file, or if the file is trusted raise `limits.%s` in reconify.yaml or pass --%s.", limitErr.Limit, flag),
		details)
}

// attributeLimitSource names the configured source on a limit breach raised
// by a reader that only knew the file path.
func attributeLimitSource(err error, sourceName string) error {
	var limitErr *parser.LimitError
	if errors.As(err, &limitErr) && limitErr.Source == "" {
		limitErr.Source = sourceName
	}
	return err
}

// inputErrFrom builds an input diagnostic for err, preferring
// INPUT_LIMIT_EXCEEDED when err is a limit breach.
func inputErrFrom(err error, msg, code string) *Error {
	if limitErr := inputDataErr(err); limitErr != nil {
		return limitErr
	}
	return inputErr(ErrCodeConfig, "config_error", msg, code)
}

// capabilityLimits describes the input limits for `reconify capabilities`.
func capabilityLimits() map[string]schemas.LimitCapability {
	out := make(map[string]schemas.LimitCapability, len(inputLimitSpecs))
	for _, spec := range inputLimitSpecs {
		out[spec.key] = schemas.LimitCapability{
			ConfigKey:    "limits." + spec.key,
			Flag:         "--" + spec.flag,
			Description:  spec.usage,
			AgentDefault: spec.agentDefault,
		}
	}
	return out
}

// configSchemaLimits describes the reconify.yaml limits block for
// `reconify config schema`.
func configSchemaLimits() map[string]interface{} {
	top := map[string]interface{}{}
	xlsx := map[string]interface{}{}
	for _, spec := range inputLimitSpecs {
		field := map[string]interface{}{
			"type": "integer", "required": false, "minimum": 0,
			"description":   spec.usage + ". Overridden by --" + spec.flag + ".",
			"agent_default": spec.agentDefault,
		}
		if name, ok := strings.CutPrefix(spec.key, "xlsx."); ok {
			xlsx[name] = field
			continue
		}
		top[spec.key] = field
	}
	top["xlsx"] = map[string]interface{}{
		"type": "object", "required": false,
		"description": "Limits that apply only to XLSX/XLSM workbooks. max_xml_bytes must not exceed max_unzip_bytes.",
		"fields":      xlsx,
	}
	return map[string]interface{}{
		"type": "object", "required": false,
		"description": "Safety limits for untrusted input files, applied by inspect, parse, config infer, config check-source, reconcile, and verify. " +
			"Unset limits are unbounded, except under --agent where agent_default applies. An explicit 0 disables a limit. " +
			"A breach stops reading and fails with INPUT_LIMIT_EXCEEDED (exit 2).",
		"fields": top,
	}
}
