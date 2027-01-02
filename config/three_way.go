package config

import (
	"fmt"
	"math"
	"strings"
)

// Three-way match document roles, as they appear under three_way: and in the
// three-way report.
const (
	ThreeWayPurchaseOrders = "purchase_orders"
	ThreeWayGoodsReceipts  = "goods_receipts"
	ThreeWayInvoices       = "invoices"
)

// ThreeWayRoles lists the document roles in report order.
var ThreeWayRoles = []string{ThreeWayPurchaseOrders, ThreeWayGoodsReceipts, ThreeWayInvoices}

// Three-way line keys: the column that tells the lines of one purchase order
// apart.
const (
	ThreeWayMatchOnLine = "line"
	ThreeWayMatchOnItem = "item"
)

// ThreeWayCfg configures `reconify three-way`: purchase order lines, goods
// receipt lines, and supplier invoice lines, joined by purchase order number
// and line number or item code.
type ThreeWayCfg struct {
	PurchaseOrders ThreeWayDocumentCfg `yaml:"purchase_orders,omitempty"`
	GoodsReceipts  ThreeWayDocumentCfg `yaml:"goods_receipts,omitempty"`
	Invoices       ThreeWayDocumentCfg `yaml:"invoices,omitempty"`
	// MatchOn selects the line key: "line" (line_col) or "item" (item_col).
	// When empty, line is used when all three documents have a line column,
	// else item when all three have an item column.
	MatchOn    string             `yaml:"match_on,omitempty"`
	Tolerances ThreeWayTolerances `yaml:"tolerances,omitempty"`
}

// Document returns the document config of a role.
func (c ThreeWayCfg) Document(role string) ThreeWayDocumentCfg {
	switch role {
	case ThreeWayPurchaseOrders:
		return c.PurchaseOrders
	case ThreeWayGoodsReceipts:
		return c.GoodsReceipts
	default:
		return c.Invoices
	}
}

// ThreeWayDocumentCfg locates and reads one document file.
type ThreeWayDocumentCfg struct {
	// FilePattern is a glob relative to the config file directory. A file
	// passed on the command line takes precedence.
	FilePattern string            `yaml:"file_pattern,omitempty"`
	Parser      ThreeWayParserCfg `yaml:"parser,omitempty"`
}

// ThreeWayParserCfg maps the columns of a document file. A column left empty
// is detected from the file's headers by common names (po_number, line,
// item_code, quantity, unit_price, amount, ...); the report records which
// column each field came from.
type ThreeWayParserCfg struct {
	// Type is csv, json, xlsx, or auto (by extension).
	Type      string `yaml:"type,omitempty"`
	Delimiter string `yaml:"delimiter,omitempty"`
	Sheet     string `yaml:"sheet,omitempty"`
	Decimal   string `yaml:"decimal,omitempty"`
	Thousands string `yaml:"thousands,omitempty"`
	// Multiplier converts major units to minor units for unit prices and
	// amounts. Zero means 100.
	Multiplier int64 `yaml:"multiplier,omitempty"`
	// StrictAmounts rejects currency symbols and codes in prices and amounts.
	StrictAmounts bool `yaml:"strict_amounts,omitempty"`

	// DocumentCol holds the receipt or invoice number. For purchase orders
	// the PO number is the document.
	DocumentCol string `yaml:"document_col,omitempty"`
	// POCol holds the purchase order number. Required in every document.
	POCol string `yaml:"po_col,omitempty"`
	// LineCol holds the purchase order line number.
	LineCol string `yaml:"line_col,omitempty"`
	// ItemCol holds the item code (SKU, material, part number).
	ItemCol string `yaml:"item_col,omitempty"`
	// QuantityCol holds the quantity ordered, received, or invoiced.
	QuantityCol string `yaml:"quantity_col,omitempty"`
	// UnitPriceCol holds the unit price in major units. Purchase orders and
	// invoices need it or AmountCol; a missing unit price is amount/quantity.
	UnitPriceCol string `yaml:"unit_price_col,omitempty"`
	// AmountCol holds the line total in major units. A missing amount is
	// quantity × unit price.
	AmountCol   string `yaml:"amount_col,omitempty"`
	CurrencyCol string `yaml:"currency_col,omitempty"`
	// Currency states the currency of a document that does not name one, like
	// parser.currency of a source.
	Currency string `yaml:"currency,omitempty"`
	// OnExtraPrecision decides what a line total with more decimals than
	// Multiplier can hold does, like parser.on_extra_precision of a source.
	// Unit prices are exact and never rounded.
	OnExtraPrecision ExtraPrecisionPolicy `yaml:"on_extra_precision,omitempty"`
}

// ResolvedMultiplier returns the multiplier, defaulting to 100.
func (p ThreeWayParserCfg) ResolvedMultiplier() int64 {
	if p.Multiplier == 0 {
		return 100
	}
	return p.Multiplier
}

// ParserCfg returns the generic parser settings used to open the file.
func (p ThreeWayParserCfg) ParserCfg() ParserCfg {
	return ParserCfg{Type: p.Type, Delimiter: p.Delimiter, Sheet: p.Sheet}
}

// ThreeWayTolerances bounds the variances a line may carry and still match.
// Each pair of limits allows the larger of the two.
type ThreeWayTolerances struct {
	// PricePercent and PriceMinor bound how far an invoice unit price may be
	// from the purchase order unit price: a percentage of the PO price, or
	// minor units per unit.
	PricePercent float64 `yaml:"price_percent,omitempty"`
	PriceMinor   float64 `yaml:"price_minor,omitempty"`
	// Quantity and QuantityPercent bound how far the quantity invoiced may
	// exceed the quantity received (and the quantity ordered): in units, or
	// a percentage of the received (or ordered) quantity.
	Quantity        float64 `yaml:"quantity,omitempty"`
	QuantityPercent float64 `yaml:"quantity_percent,omitempty"`
	// AmountMinor bounds the difference between an invoice line's amount and
	// its quantity × unit price, when both columns are present.
	AmountMinor int64 `yaml:"amount_minor,omitempty"`
}

// Validate reports tolerance values that cannot be honoured. prefix is the
// path reported in each error.
func (t ThreeWayTolerances) Validate(prefix string) []error {
	var errs []error
	for _, f := range []struct {
		name  string
		value float64
	}{
		{"price_percent", t.PricePercent}, {"price_minor", t.PriceMinor},
		{"quantity", t.Quantity}, {"quantity_percent", t.QuantityPercent},
	} {
		if f.value < 0 || math.IsNaN(f.value) || math.IsInf(f.value, 0) {
			errs = append(errs, fmt.Errorf("%s.%s: must be a finite number of at least 0 (got %v)", prefix, f.name, f.value))
		}
	}
	if t.AmountMinor < 0 {
		errs = append(errs, fmt.Errorf("%s.amount_minor: must not be negative (got %d)", prefix, t.AmountMinor))
	}
	return errs
}

func validateThreeWay(c *ThreeWayCfg) []error {
	var errs []error
	switch c.MatchOn {
	case "", ThreeWayMatchOnLine, ThreeWayMatchOnItem:
	default:
		errs = append(errs, fmt.Errorf("three_way.match_on: must be one of [line, item] (got %q)", c.MatchOn))
	}
	for _, role := range ThreeWayRoles {
		p := c.Document(role).Parser
		path := "three_way." + role + ".parser"
		switch strings.ToLower(strings.TrimSpace(p.Type)) {
		case "", "auto", "csv", "json", "xlsx":
		default:
			errs = append(errs, fmt.Errorf("%s.type: must be one of [csv, json, xlsx, auto] (got %q)", path, p.Type))
		}
		if p.Delimiter != "" {
			if _, ok := ParseDelimiter(p.Delimiter); !ok {
				errs = append(errs, fmt.Errorf("%s.delimiter: must be one of %v (got %q)", path, Delimiters, p.Delimiter))
			}
		}
		if p.Multiplier < 0 {
			errs = append(errs, fmt.Errorf("%s.multiplier: must be positive (got %d)", path, p.Multiplier))
		}
		if p.Currency != "" && !IsCurrencyCode(p.Currency) {
			errs = append(errs, fmt.Errorf("%s.currency: must be an upper-case ISO 4217 code such as USD (got %q)", path, p.Currency))
		}
		switch p.OnExtraPrecision {
		case "", ExtraPrecisionRound, ExtraPrecisionFail:
		default:
			errs = append(errs, fmt.Errorf("%s.on_extra_precision: must be one of [round, fail] (got %q)", path, p.OnExtraPrecision))
		}
		if role == ThreeWayGoodsReceipts && (p.UnitPriceCol != "" || p.AmountCol != "") {
			errs = append(errs, fmt.Errorf("%s: unit_price_col and amount_col do not apply to goods receipts, which are priced at the purchase order price", path))
		}
	}
	errs = append(errs, c.Tolerances.Validate("three_way.tolerances")...)
	return errs
}
