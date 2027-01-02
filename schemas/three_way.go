package schemas

import (
	_ "embed"

	"github.com/reconifyhq/reconify/engine/domain"
)

// ThreeWaySchemaV1 is the stable identifier emitted by reconify three-way.
const ThreeWaySchemaV1 = "reconify.engine.three-way.v1"

// Three-way line statuses, from the most to the least severe. A line takes
// the most severe status among its issues.
const (
	ThreeWayStatusNotOrdered       = "not_ordered"
	ThreeWayStatusNotReceived      = "not_received"
	ThreeWayStatusQuantityVariance = "quantity_variance"
	ThreeWayStatusPriceVariance    = "price_variance"
	ThreeWayStatusNotInvoiced      = "not_invoiced"
	ThreeWayStatusMatched          = "matched"
)

// ThreeWayStatuses lists the line statuses from the most to the least severe.
var ThreeWayStatuses = []string{
	ThreeWayStatusNotOrdered, ThreeWayStatusNotReceived, ThreeWayStatusQuantityVariance,
	ThreeWayStatusPriceVariance, ThreeWayStatusNotInvoiced, ThreeWayStatusMatched,
}

// Three-way issues. A line lists every issue it has, in this order.
const (
	// ThreeWayIssueNotOrdered: a receipt or invoice line has no purchase
	// order line (no PO number, an unknown PO, or a line not on the PO).
	ThreeWayIssueNotOrdered = "not_ordered"
	// ThreeWayIssueNotReceived: the line is invoiced but nothing was received.
	ThreeWayIssueNotReceived = "not_received"
	// ThreeWayIssueNotInvoiced: the purchase order line has no invoice line.
	ThreeWayIssueNotInvoiced = "not_invoiced"
	// ThreeWayIssueInvoicedOverReceived: more was invoiced than received,
	// beyond the quantity tolerance.
	ThreeWayIssueInvoicedOverReceived = "invoiced_over_received"
	// ThreeWayIssueInvoicedOverOrdered: more was invoiced than ordered,
	// beyond the quantity tolerance.
	ThreeWayIssueInvoicedOverOrdered = "invoiced_over_ordered"
	// ThreeWayIssuePriceVariance: an invoice unit price is outside the price
	// tolerance of the purchase order unit price.
	ThreeWayIssuePriceVariance = "price_variance"
	// ThreeWayIssueCurrencyMismatch: an invoice line is in another currency
	// than its purchase order line; its price is not compared.
	ThreeWayIssueCurrencyMismatch = "currency_mismatch"
	// ThreeWayIssueLineTotalMismatch: an invoice line's amount differs from
	// its quantity × unit price by more than the amount tolerance.
	ThreeWayIssueLineTotalMismatch = "line_total_mismatch"
)

// ThreeWayIssues lists the issues in report order.
var ThreeWayIssues = []string{
	ThreeWayIssueNotOrdered, ThreeWayIssueNotReceived, ThreeWayIssueNotInvoiced,
	ThreeWayIssueInvoicedOverReceived, ThreeWayIssueInvoicedOverOrdered,
	ThreeWayIssuePriceVariance, ThreeWayIssueCurrencyMismatch, ThreeWayIssueLineTotalMismatch,
}

// Invoice line price check statuses.
const (
	ThreeWayPriceMatch           = "match"
	ThreeWayPriceWithinTolerance = "within_tolerance"
	ThreeWayPriceVariance        = "variance"
	// ThreeWayPriceUnchecked: no purchase order line or unit price to
	// compare with, a zero quantity, or a currency mismatch.
	ThreeWayPriceUnchecked = "unchecked"
)

// ThreeWay is the report of a three-way match.
//
// Quantities, unit prices, and tolerances are exact decimal strings; unit
// prices are in minor units per unit and may carry decimals (up to 6 places,
// rounded half away from zero). Amounts are integers in minor units. One
// computed as quantity × unit price is rounded half away from zero; a line
// total read from a file that had to be rounded is listed in its document's
// rounded_rows.
type ThreeWay struct {
	Schema string `json:"schema"`
	// MatchOn is the line key: "line" (PO line number) or "item" (item code).
	MatchOn    string             `json:"match_on"`
	Documents  ThreeWayDocuments  `json:"documents"`
	Tolerances ThreeWayTolerances `json:"tolerances"`
	Summary    ThreeWaySummary    `json:"summary"`
	// Lines holds one entry per purchase order line, and one per receipt or
	// invoice line that matches no purchase order line, in order of first
	// appearance: purchase orders, then goods receipts, then invoices.
	Lines []ThreeWayLine `json:"lines"`
	// PurchaseOrders totals each purchase order, in order of first appearance.
	PurchaseOrders []ThreeWayPurchaseOrder `json:"purchase_orders"`
	// Invoices totals each invoice, in order of first appearance. It is
	// empty when the invoices have no invoice number column.
	Invoices []ThreeWayInvoice `json:"invoices"`
	// Warnings says what to know about the inputs before relying on the
	// report: line totals that were rounded, and currency symbols that several
	// currencies share.
	Warnings []string `json:"warnings,omitempty"`
}

// ThreeWayDocuments describes the three inputs.
type ThreeWayDocuments struct {
	PurchaseOrders ThreeWayDocument `json:"purchase_orders"`
	GoodsReceipts  ThreeWayDocument `json:"goods_receipts"`
	Invoices       ThreeWayDocument `json:"invoices"`
}

// ThreeWayDocument describes one input file and the columns read from it.
type ThreeWayDocument struct {
	// File is the input as configured or passed.
	File string `json:"file"`
	Rows int    `json:"rows"`
	// RowsRounded counts rows whose line total had more decimals than the
	// parser's multiplier can hold, so its amount_minor is a rounded value.
	// RoundedRows lists the first 100 of them.
	RowsRounded int                 `json:"rows_rounded,omitempty"`
	RoundedRows []domain.RoundedRow `json:"rounded_rows,omitempty"`
	// Columns maps each field to the column it was read from.
	Columns ThreeWayColumns `json:"columns"`
	// Detected lists the fields whose column was detected from the headers
	// rather than configured.
	Detected []string `json:"detected"`
}

// ThreeWayColumns names the input column of each field; an empty field was
// not read.
type ThreeWayColumns struct {
	Document  string `json:"document,omitempty"`
	PONumber  string `json:"po_number,omitempty"`
	Line      string `json:"line,omitempty"`
	Item      string `json:"item,omitempty"`
	Quantity  string `json:"quantity,omitempty"`
	UnitPrice string `json:"unit_price,omitempty"`
	Amount    string `json:"amount,omitempty"`
	Currency  string `json:"currency,omitempty"`
}

// ThreeWayTolerances records the tolerances applied. Each pair allows the
// larger of its two limits.
type ThreeWayTolerances struct {
	PricePercent    string `json:"price_percent"`
	PriceMinor      string `json:"price_minor"`
	Quantity        string `json:"quantity"`
	QuantityPercent string `json:"quantity_percent"`
	AmountMinor     int64  `json:"amount_minor"`
}

// ThreeWaySummary counts lines by status and totals amounts by currency.
type ThreeWaySummary struct {
	Lines            int `json:"lines"`
	Matched          int `json:"matched"`
	PriceVariance    int `json:"price_variance"`
	QuantityVariance int `json:"quantity_variance"`
	NotReceived      int `json:"not_received"`
	NotOrdered       int `json:"not_ordered"`
	NotInvoiced      int `json:"not_invoiced"`
	// Exceptions counts lines that block payment: every status except
	// matched and not_invoiced.
	Exceptions int `json:"exceptions"`
	// Totals holds one entry per currency, sorted by currency; "" when the
	// inputs carry no currency.
	Totals []ThreeWayTotals `json:"totals"`
}

// ThreeWayTotals sums line amounts in one currency.
type ThreeWayTotals struct {
	Currency string `json:"currency"`
	ThreeWayAmounts
}

// ThreeWayAmounts are amounts in minor units.
type ThreeWayAmounts struct {
	// OrderedMinor is the purchase order line amount, or quantity ordered ×
	// PO unit price.
	OrderedMinor int64 `json:"ordered_minor"`
	// ReceivedMinor is quantity received × PO unit price.
	ReceivedMinor int64 `json:"received_minor"`
	// InvoicedMinor sums the invoice line amounts.
	InvoicedMinor int64 `json:"invoiced_minor"`
	// ExpectedMinor is quantity invoiced × PO unit price: what the invoices
	// should total. It is 0 without a purchase order line.
	ExpectedMinor int64 `json:"expected_minor"`
	// VarianceMinor is InvoicedMinor - ExpectedMinor.
	VarianceMinor int64 `json:"variance_minor"`
}

// ThreeWayLine is one purchase order line with its receipts and invoices.
type ThreeWayLine struct {
	PONumber string `json:"po_number"`
	// Line and Item are the line number and item code, from the purchase
	// order line when there is one.
	Line     string `json:"line,omitempty"`
	Item     string `json:"item,omitempty"`
	Currency string `json:"currency,omitempty"`
	Status   string `json:"status"`
	// Issues lists every issue, in a fixed order; empty when matched.
	Issues   []string           `json:"issues"`
	Quantity ThreeWayQuantities `json:"quantity"`
	// UnitPriceMinor is the purchase order unit price.
	UnitPriceMinor string          `json:"unit_price_minor,omitempty"`
	Amounts        ThreeWayAmounts `json:"amounts"`
	PurchaseOrder  *ThreeWayRow    `json:"purchase_order,omitempty"`
	Receipts       []ThreeWayRow   `json:"receipts"`
	Invoices       []ThreeWayRow   `json:"invoices"`
}

// ThreeWayQuantities compares the quantities of a line.
type ThreeWayQuantities struct {
	Ordered  string `json:"ordered"`
	Received string `json:"received"`
	Invoiced string `json:"invoiced"`
	// InvoicedOverReceived is invoiced - received; positive when more was
	// invoiced than received.
	InvoicedOverReceived string `json:"invoiced_over_received"`
	// InvoicedOverOrdered is invoiced - ordered.
	InvoicedOverOrdered string `json:"invoiced_over_ordered"`
}

// ThreeWayRow is one input row.
type ThreeWayRow struct {
	// Document is the receipt or invoice number, when that column is read.
	Document       string `json:"document,omitempty"`
	PONumber       string `json:"po_number"`
	Line           string `json:"line,omitempty"`
	Item           string `json:"item,omitempty"`
	Quantity       string `json:"quantity"`
	UnitPriceMinor string `json:"unit_price_minor,omitempty"`
	AmountMinor    *int64 `json:"amount_minor,omitempty"`
	Currency       string `json:"currency,omitempty"`
	// Price compares an invoice row's unit price with the purchase order's.
	Price    *ThreeWayPriceCheck `json:"price,omitempty"`
	Location domain.Location     `json:"location"`
}

// ThreeWayPriceCheck compares one invoice unit price with the purchase order
// unit price. Prices are minor units per unit.
type ThreeWayPriceCheck struct {
	Status        string `json:"status"`
	ExpectedMinor string `json:"expected_minor,omitempty"`
	ActualMinor   string `json:"actual_minor,omitempty"`
	// DeltaMinor is actual - expected.
	DeltaMinor string `json:"delta_minor,omitempty"`
	// DeltaPercent is the delta as a percentage of the expected price,
	// rounded to 4 decimal places.
	DeltaPercent string `json:"delta_percent,omitempty"`
	// ToleranceMinor is the largest delta allowed for this price.
	ToleranceMinor string `json:"tolerance_minor,omitempty"`
}

// ThreeWayPurchaseOrder totals one purchase order.
type ThreeWayPurchaseOrder struct {
	PONumber string `json:"po_number"`
	Currency string `json:"currency,omitempty"`
	// Status is the most severe status among its lines.
	Status     string          `json:"status"`
	Lines      int             `json:"lines"`
	Exceptions int             `json:"exceptions"`
	Amounts    ThreeWayAmounts `json:"amounts"`
}

// ThreeWayInvoice totals one invoice.
type ThreeWayInvoice struct {
	Document  string   `json:"document"`
	PONumbers []string `json:"po_numbers"`
	Currency  string   `json:"currency,omitempty"`
	// Status is the most severe status among the lines it bills.
	Status string `json:"status"`
	// Lines counts its invoice rows.
	Lines         int   `json:"lines"`
	AmountMinor   int64 `json:"amount_minor"`
	ExpectedMinor int64 `json:"expected_minor"`
	VarianceMinor int64 `json:"variance_minor"`
}

//go:generate go run ../cmd/generate-three-way-schema -output reconify.engine.three-way.v1.json

// threeWaySchemaV1 is the checked-in schema served by the CLI.
//
//go:embed reconify.engine.three-way.v1.json
var threeWaySchemaV1 []byte

// ThreeWayV1 returns a copy of the published three-way schema document.
func ThreeWayV1() []byte {
	return append([]byte(nil), threeWaySchemaV1...)
}
