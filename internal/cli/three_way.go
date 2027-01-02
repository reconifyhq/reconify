package cli

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/engine/threeway"
	"github.com/reconifyhq/reconify/schemas"
	"github.com/spf13/cobra"
)

// diagnosticCodeThreeWayExceptions marks a three-way match that completed
// with lines that block payment, under --fail-if-exceptions.
const diagnosticCodeThreeWayExceptions = "THREE_WAY_EXCEPTIONS_FOUND"

// threeWayFlags holds the flag values of `reconify three-way`.
type threeWayFlags struct {
	files            map[string]*string
	matchOn          string
	pricePercent     float64
	priceMinor       float64
	quantity         float64
	quantityPercent  float64
	amountMinor      int64
	format           string
	out              string
	failIfExceptions bool
}

// threeWayFileFlags maps each document role to its file flag.
var threeWayFileFlags = map[string]string{
	config.ThreeWayPurchaseOrders: "purchase-orders",
	config.ThreeWayGoodsReceipts:  "goods-receipts",
	config.ThreeWayInvoices:       "invoices",
}

func newThreeWayCmd() *cobra.Command {
	f := threeWayFlags{files: map[string]*string{}}
	cmd := &cobra.Command{
		Use:   "three-way",
		Short: "Match purchase orders, goods receipts, and supplier invoices line by line",
		Long: `Run the accounts payable three-way match: each invoice line is checked against
its purchase order line and the goods received for it.

Inputs are three csv, json, or xlsx files, from --purchase-orders,
--goods-receipts, and --invoices or from the file_pattern of each document under
three_way: in reconify.yaml. Columns are read from three_way.<document>.parser
(po_col, line_col, item_col, quantity_col, unit_price_col, amount_col,
currency_col, document_col); a column that is not configured is detected from
the headers by common names (PO Number, Line, Item Code, Qty Received, Unit
Price, Line Total, Invoice Number, ...). The report lists the column each field
came from in documents.<document>.columns, and which were detected.

Lines are joined by PO number and by line number (--match-on line) or item code
(--match-on item). By default line is used when all three files have a line
column, else item. PO numbers and keys ignore case, and integer line numbers
ignore leading zeros (00010 = 10). Several receipts or invoices for one PO line
are summed.

Each line gets one status, the most severe of its issues:
  not_ordered        a receipt or invoice line with no purchase order line
  not_received       invoiced, but nothing was received
  quantity_variance  invoiced more than received or ordered, beyond tolerance
  price_variance     an invoice unit price outside tolerance of the PO price,
                     another currency than the PO, or a line total that is not
                     quantity x unit price (beyond --amount-tolerance-minor)
  not_invoiced       a purchase order line with no invoice line (open)
  matched            none of the above

Tolerances (each pair allows the larger of its two limits):
  --price-tolerance-percent / --price-tolerance-minor   per unit
  --quantity-tolerance / --quantity-tolerance-percent   over received/ordered

Quantities and unit prices are exact decimal strings; unit prices are in minor
units per unit. Amounts are integers in minor units. The report also totals
each purchase order and each invoice, and every currency.

Formats:
  json   (default) reconify.engine.three-way.v1 document
  csv    One row per line
  table  Aligned ASCII table of lines

Exit codes: 0 when the match completes, even with exceptions. With
--fail-if-exceptions the exit code is 4 when any line is not_ordered,
not_received, quantity_variance, or price_variance (the report is still
written). not_invoiced lines are open, not exceptions.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return usageErr(cmd, fmt.Sprintf("three-way takes no arguments (got %d); pass files with --purchase-orders, --goods-receipts, and --invoices", len(args)), "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			defer func() {
				var cliErr *Error
				if err != nil && !errors.As(err, &cliErr) {
					err = executionErr(err)
				}
			}()
			return runThreeWay(cmd, f)
		},
	}
	for _, role := range config.ThreeWayRoles {
		f.files[role] = cmd.Flags().String(threeWayFileFlags[role], "", fmt.Sprintf("%s file (overrides three_way.%s.file_pattern)", strings.ReplaceAll(role, "_", " "), role))
	}
	cmd.Flags().StringVar(&f.matchOn, "match-on", "", "Line key: line or item (default: line when every file has a line column, else item)")
	cmd.Flags().Float64Var(&f.pricePercent, "price-tolerance-percent", 0, "Largest invoice unit price difference, as a percentage of the PO unit price")
	cmd.Flags().Float64Var(&f.priceMinor, "price-tolerance-minor", 0, "Largest invoice unit price difference, in minor units per unit")
	cmd.Flags().Float64Var(&f.quantity, "quantity-tolerance", 0, "Largest quantity invoiced beyond received or ordered, in units")
	cmd.Flags().Float64Var(&f.quantityPercent, "quantity-tolerance-percent", 0, "Largest quantity invoiced beyond received or ordered, as a percentage of it")
	cmd.Flags().Int64Var(&f.amountMinor, "amount-tolerance-minor", 0, "Largest difference between an invoice line total and quantity x unit price, in minor units")
	cmd.Flags().StringVar(&f.format, "format", "json", "Output format: json (default), csv, table")
	cmd.Flags().StringVarP(&f.out, "out", "o", "-", "Output file path (use '-' for stdout)")
	cmd.Flags().BoolVar(&f.failIfExceptions, "fail-if-exceptions", false, "Exit 4 when any line is an exception (the report is still written)")
	addInputLimitFlags(cmd)
	return cmd
}

// loadThreeWayConfig loads reconify.yaml when it was named or exists. A
// missing default config is not an error: columns are then detected.
func loadThreeWayConfig(cmd *cobra.Command) (*config.Config, string, error) {
	path := getConfigPath()
	explicit := cmd.Root().PersistentFlags().Changed("config") || os.Getenv("RECONIFY_CONFIG") != ""
	if _, err := os.Stat(path); err != nil {
		if explicit {
			return nil, "", configErrf("failed to load config: config file %q not found", path)
		}
		return nil, "", nil
	}
	cfg, err := loadConfig(cmd, path)
	if err != nil {
		return nil, "", err
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, "", fmt.Errorf("resolve config directory: %w", err)
	}
	return cfg, dir, nil
}

func runThreeWay(cmd *cobra.Command, f threeWayFlags) error {
	switch f.format {
	case "json", "csv", "table":
	default:
		return usageErr(cmd, fmt.Sprintf("unknown format %q (valid: json, csv, table)", f.format), "")
	}
	switch f.matchOn {
	case "", config.ThreeWayMatchOnLine, config.ThreeWayMatchOnItem:
	default:
		return usageErr(cmd, fmt.Sprintf("--match-on: unknown key %q (valid: line, item)", f.matchOn), "")
	}
	cfg, configDir, err := loadThreeWayConfig(cmd)
	if err != nil {
		return err
	}
	var tw config.ThreeWayCfg
	if cfg != nil && cfg.ThreeWay != nil {
		tw = *cfg.ThreeWay
	}
	ctx, err := withInputLimits(cmd, cfg)
	if err != nil {
		return err
	}

	opts := threeway.Options{MatchOn: tw.MatchOn, Tolerances: tw.Tolerances}
	if f.matchOn != "" {
		opts.MatchOn = f.matchOn
	}
	for _, o := range []struct {
		flag string
		dst  *float64
		v    float64
	}{
		{"price-tolerance-percent", &opts.Tolerances.PricePercent, f.pricePercent},
		{"price-tolerance-minor", &opts.Tolerances.PriceMinor, f.priceMinor},
		{"quantity-tolerance", &opts.Tolerances.Quantity, f.quantity},
		{"quantity-tolerance-percent", &opts.Tolerances.QuantityPercent, f.quantityPercent},
	} {
		if cmd.Flags().Changed(o.flag) {
			*o.dst = o.v
		}
	}
	if cmd.Flags().Changed("amount-tolerance-minor") {
		opts.Tolerances.AmountMinor = f.amountMinor
	}
	if errs := opts.Tolerances.Validate("tolerances"); len(errs) > 0 {
		return usageErr(cmd, errs[0].Error(), "")
	}

	var inputs threeway.Inputs
	for _, role := range config.ThreeWayRoles {
		doc := tw.Document(role)
		explicit := *f.files[role]
		if explicit == "" && doc.FilePattern == "" {
			return configErrDetails(fmt.Sprintf("no %s file: pass --%s or set three_way.%s.file_pattern in reconify.yaml",
				strings.ReplaceAll(role, "_", " "), threeWayFileFlags[role], role), map[string]any{"document": role})
		}
		dir := configDir
		if dir == "" {
			dir = "."
		}
		path, err := resolveFile(explicit, doc.FilePattern, dir)
		if err != nil {
			return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("%s: %v", role, err), diagnosticCodeInputUnreadable)
		}
		if info, statErr := os.Stat(path); statErr != nil || info.IsDir() {
			return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("%s: file %q not found", role, path), diagnosticCodeInputUnreadable)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve input: %w", err)
		}
		in := threeway.Input{Path: abs, File: configuredLocation(explicit, path, dir), Parser: doc.Parser}
		switch role {
		case config.ThreeWayPurchaseOrders:
			inputs.PurchaseOrders = in
		case config.ThreeWayGoodsReceipts:
			inputs.GoodsReceipts = in
		default:
			inputs.Invoices = in
		}
	}

	cmd.PrintErrf("Matching %q, %q, and %q...\n", inputs.PurchaseOrders.File, inputs.GoodsReceipts.File, inputs.Invoices.File)
	report, err := threeway.Match(ctx, inputs, opts)
	if err != nil {
		return threeWayErr(ctx.Err(), err)
	}
	if err := writeThreeWay(report, f.format, f.out); err != nil {
		return err
	}
	for _, warning := range report.Warnings {
		cmd.PrintErrf("warning: %s\n", warning)
	}
	s := report.Summary
	cmd.PrintErrf("Matched on %s: %d lines: %d matched, %d price variance, %d quantity variance, %d not received, %d not ordered, %d not invoiced\n",
		report.MatchOn, s.Lines, s.Matched, s.PriceVariance, s.QuantityVariance, s.NotReceived, s.NotOrdered, s.NotInvoiced)
	if f.failIfExceptions && s.Exceptions > 0 {
		return newCLIError(ErrCodeExceptions, "exceptions", "three-way match found exceptions", diagnosticCodeThreeWayExceptions, diagnosticCategoryExecution,
			"Review lines whose status is not matched or not_invoiced; each lists its issues, quantities, price checks, and row locations.",
			map[string]any{"exceptions": s.Exceptions, "price_variance": s.PriceVariance, "quantity_variance": s.QuantityVariance,
				"not_received": s.NotReceived, "not_ordered": s.NotOrdered})
	}
	return nil
}

// threeWayErr maps a match failure to a diagnostic.
func threeWayErr(ctxErr, err error) error {
	if limitErr := inputLimitErr(err); limitErr != nil {
		return limitErr
	}
	if ctxErr != nil {
		return ctxErr
	}
	var rowErr *parser.RowError
	if errors.As(err, &rowErr) {
		details := map[string]any{"document": rowErr.Source, "file": rowErr.File, "row": rowErr.Row, "column": rowErr.Column, "value": rowErr.Value, "reason": rowErr.Reason}
		if rowErr.Sheet != "" {
			details["sheet"] = rowErr.Sheet
		}
		hint := fmt.Sprintf("Fix row %d of %s, or map the right column under three_way.%s.parser if every row fails.", rowErr.Row, rowErr.File, rowErr.Source)
		if rowErr.ExtraPrecision {
			hint = fmt.Sprintf("Raise three_way.*.parser.multiplier in all three documents so it holds every decimal, fix row %d of %s, or set three_way.%s.parser.on_extra_precision: round to round such amounts and report them.", rowErr.Row, rowErr.File, rowErr.Source)
		}
		return newCLIError(ErrCodeConfig, "config_error", rowErr.Error(), diagnosticCodeRowParseError, diagnosticCategoryInput, hint, details)
	}
	var colErr *threeway.ColumnError
	if errors.As(err, &colErr) {
		details := map[string]any{"document": colErr.Role, "file": colErr.File, "field": colErr.Field, "headers": colErr.Headers}
		if colErr.Column != "" {
			details["column"] = colErr.Column
		}
		return newCLIError(ErrCodeConfig, "config_error", err.Error(), diagnosticCodeInputMismatch, diagnosticCategoryInput,
			fmt.Sprintf("Set three_way.%s.parser to one of the listed columns in reconify.yaml.", colErr.Role), details)
	}
	var inErr *threeway.InputError
	if errors.As(err, &inErr) {
		return newCLIError(ErrCodeConfig, "config_error", err.Error(), diagnosticCodeInputMismatch, diagnosticCategoryInput,
			"Fix the listed rows of the input.", map[string]any{"document": inErr.Role, "file": inErr.File, "rows": inErr.Rows})
	}
	return inputErrFrom(err, fmt.Sprintf("three-way match failed: %v", err), diagnosticCodeInputMismatch)
}

func writeThreeWay(report schemas.ThreeWay, format, outPath string) error {
	out, err := openReconcileOutput(outPath, false)
	if err != nil {
		return fmt.Errorf("open output: %w", err)
	}
	defer out.Cleanup()
	switch format {
	case "csv":
		err = writeThreeWayCSV(out.File, report)
	case "table":
		err = writeThreeWayTable(out.File, report)
	default:
		enc := json.NewEncoder(out.File)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	}
	if err != nil {
		return fmt.Errorf("write three-way report: %w", err)
	}
	return out.Commit()
}

var threeWayCSVHeader = []string{
	"po_number", "line", "item", "currency", "status", "issues",
	"quantity_ordered", "quantity_received", "quantity_invoiced", "invoiced_over_received",
	"unit_price_minor", "invoice_unit_prices_minor", "price_status",
	"ordered_minor", "received_minor", "invoiced_minor", "expected_minor", "variance_minor",
	"receipts", "invoices",
}

var priceSeverity = map[string]int{
	schemas.ThreeWayPriceVariance: 0, schemas.ThreeWayPriceUnchecked: 1,
	schemas.ThreeWayPriceWithinTolerance: 2, schemas.ThreeWayPriceMatch: 3,
}

func threeWayRecords(report schemas.ThreeWay) [][]string {
	records := make([][]string, 0, len(report.Lines))
	for _, l := range report.Lines {
		var prices, receipts, invoices []string
		priceStatus := ""
		for _, inv := range l.Invoices {
			prices = append(prices, inv.UnitPriceMinor)
			invoices = append(invoices, rowLabel(inv))
			if inv.Price != nil && (priceStatus == "" || priceSeverity[inv.Price.Status] < priceSeverity[priceStatus]) {
				priceStatus = inv.Price.Status
			}
		}
		for _, r := range l.Receipts {
			receipts = append(receipts, rowLabel(r))
		}
		a := l.Amounts
		records = append(records, []string{
			engine.SanitizeCSVField(l.PONumber), engine.SanitizeCSVField(l.Line), engine.SanitizeCSVField(l.Item), engine.SanitizeCSVField(l.Currency),
			l.Status, strings.Join(l.Issues, ";"),
			l.Quantity.Ordered, l.Quantity.Received, l.Quantity.Invoiced, l.Quantity.InvoicedOverReceived,
			l.UnitPriceMinor, strings.Join(prices, ";"), priceStatus,
			strconv.FormatInt(a.OrderedMinor, 10), strconv.FormatInt(a.ReceivedMinor, 10), strconv.FormatInt(a.InvoicedMinor, 10),
			strconv.FormatInt(a.ExpectedMinor, 10), strconv.FormatInt(a.VarianceMinor, 10),
			engine.SanitizeCSVField(strings.Join(receipts, ";")), engine.SanitizeCSVField(strings.Join(invoices, ";")),
		})
	}
	return records
}

// rowLabel names a receipt or invoice row by its document number, else by
// its file row.
func rowLabel(r schemas.ThreeWayRow) string {
	if r.Document != "" {
		return r.Document
	}
	return fmt.Sprintf("%s:%d", r.Location.File, r.Location.Row)
}

func writeThreeWayCSV(w io.Writer, report schemas.ThreeWay) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(threeWayCSVHeader); err != nil {
		return err
	}
	if err := cw.WriteAll(threeWayRecords(report)); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func writeThreeWayTable(w io.Writer, report schemas.ThreeWay) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.ToUpper(strings.Join(threeWayCSVHeader, "\t"))); err != nil {
		return err
	}
	for _, record := range threeWayRecords(report) {
		for i, v := range record {
			if v == "" {
				record[i] = "-"
			}
		}
		if _, err := fmt.Fprintln(tw, strings.Join(record, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// configSchemaThreeWay describes the reconify.yaml three_way block for
// `reconify config schema`.
func configSchemaThreeWay() map[string]interface{} {
	str := func(desc string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "required": false, "description": desc}
	}
	parser := map[string]interface{}{
		"type":               map[string]interface{}{"type": "string", "enum": []string{"csv", "json", "xlsx", "auto"}, "default": "auto", "description": "Input format; auto detects from the file extension."},
		"delimiter":          map[string]interface{}{"type": "string", "enum": config.Delimiters, "required": false, "description": "Field separator of a csv file; detected like sources.*.parser.delimiter when unset."},
		"sheet":              str("Sheet name for xlsx files. Uses the first sheet when empty."),
		"decimal":            map[string]interface{}{"type": "string", "default": ".", "description": "Decimal separator of quantities, unit prices, and amounts."},
		"thousands":          map[string]interface{}{"type": "string", "default": "", "description": "Thousands separator to strip before parsing."},
		"multiplier":         map[string]interface{}{"type": "integer", "default": 100, "description": "Converts unit prices and amounts from major to minor units (100 for cents, 1 for JPY)."},
		"strict_amounts":     map[string]interface{}{"type": "boolean", "default": false, "description": "Reject currency symbols and codes in unit prices and amounts."},
		"po_col":             str("Purchase order number. Required in every document; detected from headers such as PO Number or Purchase Order."),
		"line_col":           str("Purchase order line number; integer values ignore leading zeros. Detected from headers such as Line or PO Line."),
		"item_col":           str("Item code (SKU, material, part number). Detected from headers such as Item Code or SKU."),
		"quantity_col":       str("Quantity ordered, received, or invoiced. Required; detected from headers such as Qty Ordered, Qty Received, Qty Invoiced, or Quantity."),
		"unit_price_col":     str("Unit price in major units. Purchase orders and invoices need it or amount_col; without it the unit price is amount / quantity. Not used for goods receipts."),
		"amount_col":         str("Line total in major units. Without it the amount is quantity x unit price. Not used for goods receipts."),
		"currency_col":       str("Currency code. Without it the currency is taken from a symbol or code in the unit price or amount, if any. A symbol several currencies share, such as $, is kept as written unless currency settles it."),
		"currency":           str("Upper-case ISO 4217 code of a document that does not name its currency. A value in currency_col or a code in the unit price or amount wins; a shared symbol such as $ is read as this currency when it uses it, and is a ROW_PARSE_ERROR otherwise."),
		"on_extra_precision": map[string]interface{}{"type": "string", "enum": []string{"round", "fail"}, "default": "round", "description": "What a line total (amount_col) with more decimals than multiplier can hold does. round rounds half away from zero, lists the cell in documents.<document>.rounded_rows, and adds a warning. fail makes it a ROW_PARSE_ERROR. Unit prices and quantities are exact and never rounded. Not used for goods receipts."},
		"document_col":       str("Receipt or invoice number; invoices are totalled per document when it is read. Not used for purchase orders."),
	}
	document := map[string]interface{}{
		"type": "object", "required": false,
		"fields": map[string]interface{}{
			"file_pattern": map[string]interface{}{"type": "string", "required": false, "description": "Glob relative to the config file directory. The command's file flag takes precedence."},
			"parser":       map[string]interface{}{"type": "object", "required": false, "description": "Column mapping. Unset columns are detected from the headers; the report lists the column of each field and which were detected.", "fields": parser},
		},
	}
	tol := func(desc string) map[string]interface{} {
		return map[string]interface{}{"type": "number", "default": 0, "description": desc}
	}
	return map[string]interface{}{
		"type": "object", "required": false,
		"description": "Configures `reconify three-way`, the accounts payable three-way match of purchase order, goods receipt, and invoice lines. A config holding only three_way needs no sources or pairs.",
		"fields": map[string]interface{}{
			config.ThreeWayPurchaseOrders: document,
			config.ThreeWayGoodsReceipts:  document,
			config.ThreeWayInvoices:       document,
			"match_on": map[string]interface{}{"type": "string", "enum": []string{config.ThreeWayMatchOnLine, config.ThreeWayMatchOnItem}, "required": false,
				"description": "Line key joined with the PO number. Default: line when all three documents have a line column, else item."},
			"tolerances": map[string]interface{}{"type": "object", "required": false, "description": "Each pair of limits allows the larger of the two.", "fields": map[string]interface{}{
				"price_percent":    tol("Largest invoice unit price difference, as a percentage of the PO unit price."),
				"price_minor":      tol("Largest invoice unit price difference, in minor units per unit."),
				"quantity":         tol("Largest quantity invoiced beyond received or ordered, in units."),
				"quantity_percent": tol("Largest quantity invoiced beyond received or ordered, as a percentage of it."),
				"amount_minor":     map[string]interface{}{"type": "integer", "default": 0, "description": "Largest difference between an invoice line total and quantity x unit price, in minor units."},
			}},
		},
	}
}
