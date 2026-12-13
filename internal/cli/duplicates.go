package cli

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/engine/duplicates"
	"github.com/reconifyhq/reconify/engine/inference"
	"github.com/reconifyhq/reconify/engine/matching"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/spf13/cobra"
)

const (
	ruleExact = "exact"
	ruleFuzzy = "fuzzy"

	defaultDuplicateDateWindow    = "3d"
	defaultDuplicateNameThreshold = 0.6
)

// duplicatesFlags holds the flag values of `reconify duplicates`.
type duplicatesFlags struct {
	auto            bool
	source          string
	rules           []string
	key             string
	nameCol         string
	toleranceMinor  int64
	dateWindow      string
	nameThreshold   float64
	maxCandidates   int
	format          string
	out             string
	failIfDuplicate bool
}

func newDuplicatesCmd() *cobra.Command {
	var f duplicatesFlags
	cmd := &cobra.Command{
		Use:   "duplicates FILE",
		Short: "Find duplicate payments within a single file",
		Long: `Scan one file for rows that look like the same payment paid twice.

The file is read with a source from reconify.yaml (--source, optional when the
config has exactly one source) or with a mapping inferred from the file (--auto).
The source's file_pattern is not used: FILE is always the file scanned.

Rules (--rule, repeatable; default: every rule the source can run):
  exact  rows sharing a non-empty key: group_col, else ref_col (--key overrides).
  fuzzy  rows of the same sign whose amounts differ by at most
         --amount-tolerance-minor, whose dates are at most --date-window apart,
         and whose counterparty names (name_col, --name-col overrides) share at
         least --name-threshold of their words (Jaccard over word tokens,
         ignoring case and punctuation). Rows in different currencies never
         group. Every row of a fuzzy group lies within the tolerance and the
         window of every other row, so a monthly payment does not chain into
         one group.

Each group reports the rule that formed it, a score (1 for exact; the weakest
name similarity for fuzzy), and the file, sheet, and row of every member.
Each row is compared with at most --max-candidates others; rows that hit the
limit are counted in summary.candidate_limit_hits and reported as a warning.

With --auto the date, amount, reference, and counterparty columns are inferred
from the file under the same confidence gates as config infer. A reference or
counterparty that is not confident only disables the rule that needs it; the
command fails when the date or amount is ambiguous or no rule can run.

Formats:
  json   (default) reconify.engine.duplicates.v1 document
  csv    One row per grouped transaction
  table  Aligned ASCII table of grouped transactions

Exit codes: 0 when the scan completes, even if duplicates are found. With
--fail-if-duplicates the exit code is 4 when any group is found (the report is
still written); status messages go to stderr.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErr(cmd, fmt.Sprintf("duplicates takes exactly one FILE (got %d)", len(args)), "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			defer func() {
				var cliErr *Error
				if err != nil && !errors.As(err, &cliErr) {
					err = executionErr(err)
				}
			}()
			return runDuplicates(cmd, args[0], f)
		},
	}
	cmd.Flags().BoolVar(&f.auto, "auto", false, "Infer the column mapping from the file instead of reading a source from the config")
	cmd.Flags().StringVar(&f.source, "source", "", "Source name in the config (optional when the config has exactly one source)")
	cmd.Flags().StringSliceVar(&f.rules, "rule", nil, "Rule to run: exact or fuzzy (repeatable; default every rule the source supports)")
	cmd.Flags().StringVar(&f.key, "key", "", "Column holding the exact key (overrides the source's group_col and ref_col)")
	cmd.Flags().StringVar(&f.nameCol, "name-col", "", "Column holding the counterparty name (overrides the source's name_col)")
	cmd.Flags().Int64Var(&f.toleranceMinor, "amount-tolerance-minor", 0, "Fuzzy rule: largest amount difference in minor units (0 = identical amounts)")
	cmd.Flags().StringVar(&f.dateWindow, "date-window", defaultDuplicateDateWindow, "Fuzzy rule: largest date difference, for example 3d")
	cmd.Flags().Float64Var(&f.nameThreshold, "name-threshold", defaultDuplicateNameThreshold, "Fuzzy rule: minimum name similarity in (0, 1]")
	cmd.Flags().IntVar(&f.maxCandidates, "max-candidates", duplicates.DefaultMaxCandidates, "Fuzzy rule: most rows each row is compared with")
	cmd.Flags().StringVar(&f.format, "format", "json", "Output format: json (default), csv, table")
	cmd.Flags().StringVarP(&f.out, "out", "o", "-", "Output file path (use '-' for stdout)")
	cmd.Flags().BoolVar(&f.failIfDuplicate, "fail-if-duplicates", false, "Exit 4 when any duplicate group is found (the report is still written)")
	addInputLimitFlags(cmd)
	return cmd
}

func runDuplicates(cmd *cobra.Command, filePath string, f duplicatesFlags) error {
	switch f.format {
	case "json", "csv", "table":
	default:
		return usageErr(cmd, fmt.Sprintf("unknown format %q (valid: json, csv, table)", f.format), "")
	}
	window, err := matching.ParseDateWindow(f.dateWindow)
	if err != nil {
		return usageErr(cmd, fmt.Sprintf("--date-window: %v", err), "")
	}
	selected, err := selectedRules(cmd, f.rules)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(filePath); statErr != nil || info.IsDir() {
		return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("file %q not found", filePath), diagnosticCodeInputUnreadable)
	}
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return fmt.Errorf("resolve input: %w", err)
	}

	var (
		ctx        = cmd.Context()
		sourceName = "input"
		parserCfg  config.ParserCfg
	)
	if f.auto {
		if cmd.Flags().Changed("source") || cmd.Root().PersistentFlags().Changed("config") {
			return configErr("--auto cannot be combined with --config or --source")
		}
		if ctx, err = withInputLimits(cmd, nil); err != nil {
			return err
		}
		source, inferred, inferErr := inference.InferSource(ctx, absPath, inference.Options{})
		if inferErr != nil {
			return inputErrFrom(inferErr, fmt.Sprintf("auto inference failed: %v", inferErr), diagnosticCodeInputUnreadable)
		}
		if reasons := unreadyRoles(source, "date", "amount", "debit", "credit"); len(reasons) > 0 {
			return inferenceAmbiguousErr(reasons)
		}
		parserCfg = inferred
		amount := parserCfg.AmountCol
		if parserCfg.SplitAmount() {
			amount = parserCfg.DebitCol + "/" + parserCfg.CreditCol
		}
		cmd.PrintErrf("Inferred columns: date=%q amount=%q reference=%q counterparty=%q\n", parserCfg.DateCol, amount, parserCfg.RefCol, parserCfg.NameCol)
	} else {
		cfg, loadErr := config.Load(getConfigPath())
		if loadErr != nil {
			return configErrf("failed to load config: %v", loadErr)
		}
		if errs := cfg.Validate(); len(errs) > 0 {
			return validationErr(fmt.Sprintf("config validation failed: %v", errs[0]), errs)
		}
		if sourceName, err = resolveSourceName(cfg, f.source); err != nil {
			return err
		}
		if ctx, err = withInputLimits(cmd, cfg); err != nil {
			return err
		}
		parserCfg = cfg.Sources[sourceName].Parser
	}
	if f.key != "" {
		parserCfg.GroupCol = f.key
	}
	if f.nameCol != "" {
		parserCfg.NameCol = f.nameCol
	}

	opts, err := duplicateOptions(cmd, parserCfg, selected, f, window)
	if err != nil {
		return err
	}
	cmd.PrintErrf("Scanning %q for duplicates...\n", filePath)
	var inputStats *parser.InputStats
	if parserCfg.MaySkipRows() {
		inputStats = parser.NewInputStats()
		ctx = parser.WithInputStats(ctx, inputStats)
	}
	report, err := duplicates.Find(ctx, sourceName, absPath, filePath, parserCfg, opts)
	if err != nil {
		if limitErr := inputLimitErr(err); limitErr != nil {
			return limitErr
		}
		if stmtErr := statementErr(err); stmtErr != nil {
			return stmtErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return inputErrFrom(err, fmt.Sprintf("duplicate scan failed: %v", err), diagnosticCodeInputMismatch)
	}
	if err := writeDuplicates(report, f.format, f.out); err != nil {
		return err
	}
	for _, warning := range report.Warnings {
		cmd.PrintErrf("warning: %s\n", warning)
	}
	if count, ok := inputStats.Lookup(sourceName, absPath); ok {
		writeSkippedRows(cmd.ErrOrStderr(), sourceName, count)
	}
	s := report.Summary
	cmd.PrintErrf("Scanned %d rows: %d duplicate groups (%d exact, %d fuzzy), %d duplicate rows\n",
		s.RowsScanned, s.Groups, s.ExactGroups, s.FuzzyGroups, s.DuplicateRows)
	if f.failIfDuplicate && s.Groups > 0 {
		return newCLIError(ErrCodeExceptions, "duplicates", "duplicate payments found", diagnosticCodeDuplicatesFound, diagnosticCategoryExecution,
			"Review the reported groups; each lists the rule, score, and row locations of its members.",
			map[string]any{"groups": s.Groups, "duplicate_rows": s.DuplicateRows, "duplicate_amount_minor": s.DuplicateAmountMinor})
	}
	return nil
}

// selectedRules validates --rule and returns the explicitly chosen rules, or
// nil when none were given.
func selectedRules(cmd *cobra.Command, rules []string) (map[string]bool, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	selected := map[string]bool{}
	for _, rule := range rules {
		switch strings.ToLower(strings.TrimSpace(rule)) {
		case ruleExact:
			selected[ruleExact] = true
		case ruleFuzzy:
			selected[ruleFuzzy] = true
		default:
			return nil, usageErr(cmd, fmt.Sprintf("--rule: unknown rule %q (valid: exact, fuzzy)", rule), "")
		}
	}
	return selected, nil
}

// duplicateOptions turns the flags into scan options. Without --rule each
// rule runs when the parser has the column it needs.
func duplicateOptions(cmd *cobra.Command, cfg config.ParserCfg, selected map[string]bool, f duplicatesFlags, windowDays int) (duplicates.Options, error) {
	exact := selected[ruleExact] || (selected == nil && (cfg.GroupCol != "" || cfg.RefCol != ""))
	fuzzy := selected[ruleFuzzy] || (selected == nil && cfg.NameCol != "")
	var opts duplicates.Options
	opts.Exact = exact
	if fuzzy {
		opts.Fuzzy = &duplicates.Fuzzy{
			AmountToleranceMinor: f.toleranceMinor, DateWindowDays: windowDays,
			NameThreshold: f.nameThreshold, MaxCandidates: f.maxCandidates,
		}
	} else {
		for _, name := range []string{"amount-tolerance-minor", "date-window", "name-threshold", "max-candidates"} {
			if cmd.Flags().Changed(name) {
				return opts, configErrf("--%s applies to the fuzzy rule, which is not running (the source has no name_col; pass --name-col or --rule fuzzy)", name)
			}
		}
	}
	if err := opts.Validate(cfg); err != nil {
		return opts, configErrf("duplicates: %v", err)
	}
	return opts, nil
}

// resolveSourceName picks the configured source: the named one, or the only
// one when the config has exactly one.
func resolveSourceName(cfg *config.Config, name string) (string, error) {
	if name != "" {
		if _, ok := cfg.Sources[name]; !ok {
			return "", configErrf("source %q not found in config (available: %v)", name, sortedSourceNames(cfg.Sources))
		}
		return name, nil
	}
	names := sortedSourceNames(cfg.Sources)
	if len(names) == 1 {
		return names[0], nil
	}
	msg := "--source is required: config defines no sources"
	if len(names) > 1 {
		msg = fmt.Sprintf("--source is required: config defines %d sources (%s)", len(names), strings.Join(names, ", "))
	}
	return "", configErrDetails(msg, map[string]any{"sources": names})
}

func sortedSourceNames(sources map[string]config.Source) []string {
	names := sourceNames(sources)
	sort.Strings(names)
	return names
}

// unreadyRoles lists why any of the given roles of an inferred source is not
// confident enough to run on.
func unreadyRoles(source schemas.InferredSource, roles ...string) []string {
	var reasons []string
	for _, mapping := range source.Mappings {
		for _, role := range roles {
			if mapping.Role == role && !mapping.Ready {
				reasons = append(reasons, fmt.Sprintf("%s mapping is not confident enough (%s)", mapping.Role, strings.Join(mapping.Reasons, "; ")))
			}
		}
	}
	if source.Validation.ParseErrorCount > 0 {
		reasons = append(reasons, fmt.Sprintf("%d sampled rows could not be parsed", source.Validation.ParseErrorCount))
	}
	return reasons
}

func writeDuplicates(report schemas.Duplicates, format, outPath string) error {
	out, err := openReconcileOutput(outPath, false)
	if err != nil {
		return fmt.Errorf("open output: %w", err)
	}
	defer out.Cleanup()
	switch format {
	case "csv":
		err = writeDuplicatesCSV(out.File, report)
	case "table":
		err = writeDuplicatesTable(out.File, report)
	default:
		enc := json.NewEncoder(out.File)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	}
	if err != nil {
		return fmt.Errorf("write duplicates report: %w", err)
	}
	return out.Commit()
}

var duplicatesCSVHeader = []string{
	"group", "rule", "score", "key", "amount_delta_minor", "date_delta_days",
	"id", "date", "amount_minor", "currency", "reference", "name", "file", "sheet", "row", "line",
}

func duplicateRecords(report schemas.Duplicates) [][]string {
	var records [][]string
	for n, group := range report.Groups {
		for _, tx := range group.Transactions {
			line := ""
			if tx.Location.Line != 0 {
				line = strconv.Itoa(tx.Location.Line)
			}
			records = append(records, []string{
				strconv.Itoa(n + 1), group.Rule, strconv.FormatFloat(group.Score, 'f', -1, 64), engine.SanitizeCSVField(group.Key),
				strconv.FormatInt(group.AmountDeltaMinor, 10), strconv.Itoa(group.DateDeltaDays),
				tx.ID, tx.Date.Format("2006-01-02"), strconv.FormatInt(tx.Amount, 10), engine.SanitizeCSVField(tx.Currency),
				engine.SanitizeCSVField(tx.Reference), engine.SanitizeCSVField(tx.Name),
				engine.SanitizeCSVField(tx.Location.File), engine.SanitizeCSVField(tx.Location.Sheet), strconv.Itoa(tx.Location.Row), line,
			})
		}
	}
	return records
}

func writeDuplicatesCSV(w io.Writer, report schemas.Duplicates) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(duplicatesCSVHeader); err != nil {
		return err
	}
	if err := cw.WriteAll(duplicateRecords(report)); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func writeDuplicatesTable(w io.Writer, report schemas.Duplicates) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.ToUpper(strings.Join(duplicatesCSVHeader, "\t"))); err != nil {
		return err
	}
	for _, record := range duplicateRecords(report) {
		if _, err := fmt.Fprintln(tw, strings.Join(record, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}
