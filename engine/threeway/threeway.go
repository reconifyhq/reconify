// Package threeway matches purchase order lines, goods receipt lines, and
// supplier invoice lines: the accounts payable three-way match.
//
// Lines are joined by purchase order number and by line number or item code.
// Each purchase order line is compared with the receipts and invoices that
// reference it: the quantity invoiced must not exceed the quantity received
// or ordered, and each invoice unit price must be within tolerance of the
// purchase order unit price.
package threeway

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

// Input is one document file.
type Input struct {
	// Path is the file opened.
	Path string
	// File is the name reported for it.
	File   string
	Parser config.ThreeWayParserCfg
}

// Options holds the line key and tolerances.
type Options struct {
	// MatchOn is "line", "item", or "" to choose: line when every document
	// has a line column, else item when every document has an item column.
	MatchOn    string
	Tolerances config.ThreeWayTolerances
}

// Inputs holds the three documents.
type Inputs struct {
	PurchaseOrders Input
	GoodsReceipts  Input
	Invoices       Input
}

func (in Inputs) get(role string) Input {
	switch role {
	case config.ThreeWayPurchaseOrders:
		return in.PurchaseOrders
	case config.ThreeWayGoodsReceipts:
		return in.GoodsReceipts
	default:
		return in.Invoices
	}
}

// InputError reports input rows that cannot be matched, such as a purchase
// order line listed twice.
type InputError struct {
	Role   string
	File   string
	Reason string
	// Rows are the rows involved.
	Rows []domain.Location
}

func (e *InputError) Error() string { return fmt.Sprintf("%s: %s", e.File, e.Reason) }

// row is one parsed input row.
type row struct {
	document, po, line, item string
	qty                      *big.Rat
	unitPrice                *big.Rat // minor units per unit; nil when not read
	priceDerived             bool     // unitPrice is amount / quantity
	amount                   *int64   // minor units; nil when not read
	currency                 string
	loc                      domain.Location
}

type document struct {
	role     string
	rows     []row
	cols     map[string]string
	detected []string
	file     string
	// rowsRounded counts rows with a rounded line total, and rounded lists
	// the first of them.
	rowsRounded int
	rounded     []domain.RoundedRow
}

// Match reads the three documents and returns the deterministic three-way
// report.
func Match(ctx context.Context, inputs Inputs, opts Options) (schemas.ThreeWay, error) {
	if errs := opts.Tolerances.Validate("tolerances"); len(errs) > 0 {
		return schemas.ThreeWay{}, errs[0]
	}
	docs := map[string]*document{}
	for _, role := range config.ThreeWayRoles {
		doc, err := readDocument(ctx, role, inputs.get(role))
		if err != nil {
			return schemas.ThreeWay{}, err
		}
		docs[role] = doc
	}
	matchOn, err := resolveMatchOn(opts.MatchOn, docs)
	if err != nil {
		return schemas.ThreeWay{}, err
	}
	m := newMatcher(matchOn, opts.Tolerances)
	if err := m.join(docs); err != nil {
		return schemas.ThreeWay{}, err
	}
	report := schemas.ThreeWay{
		Schema:  schemas.ThreeWaySchemaV1,
		MatchOn: matchOn,
		Documents: schemas.ThreeWayDocuments{
			PurchaseOrders: docs[config.ThreeWayPurchaseOrders].report(),
			GoodsReceipts:  docs[config.ThreeWayGoodsReceipts].report(),
			Invoices:       docs[config.ThreeWayInvoices].report(),
		},
		Tolerances: schemas.ThreeWayTolerances{
			PricePercent: formatDecimal(m.pricePct), PriceMinor: formatDecimal(m.priceMinor),
			Quantity: formatDecimal(m.qtyAbs), QuantityPercent: formatDecimal(m.qtyPct), AmountMinor: opts.Tolerances.AmountMinor,
		},
		Lines: []schemas.ThreeWayLine{}, PurchaseOrders: []schemas.ThreeWayPurchaseOrder{}, Invoices: []schemas.ThreeWayInvoice{},
	}
	for _, l := range m.lines {
		out, err := m.evaluate(l)
		if err != nil {
			return schemas.ThreeWay{}, err
		}
		report.Lines = append(report.Lines, out)
	}
	report.Warnings = m.warnings(docs)
	if !hasDocuments(docs[config.ThreeWayInvoices]) {
		m.billed = nil
	}
	if err := summarize(&report, m.billed); err != nil {
		return schemas.ThreeWay{}, err
	}
	return report, nil
}

func (d *document) report() schemas.ThreeWayDocument {
	return schemas.ThreeWayDocument{File: d.file, Rows: len(d.rows), RowsRounded: d.rowsRounded, RoundedRows: d.rounded,
		Columns: reportColumns(d.cols), Detected: d.detected}
}

// warnings lists what the reader should know about the inputs: documents with
// rounded line totals, and documents whose currency is only a shared symbol
// where another document names a different one.
func (m *matcher) warnings(docs map[string]*document) []string {
	var out []string
	for _, role := range config.ThreeWayRoles {
		if d := docs[role]; d.rowsRounded > 0 {
			out = append(out, domain.RoundedRowsMessage(role, d.rowsRounded, d.rounded))
		}
	}
	for _, role := range config.ThreeWayRoles {
		if symbol := m.sharedSymbols[role]; symbol != "" {
			out = append(out, fmt.Sprintf("%s: %q is shared by several currencies, so its lines are not compared with lines in another currency; state it with three_way.%s.parser.currency", role, symbol, role))
		}
	}
	return out
}

func readDocument(ctx context.Context, role string, in Input) (*document, error) {
	pcfg := in.Parser.ParserCfg()
	parserType, err := parser.ResolveParserType(in.Path, pcfg)
	if err != nil {
		return nil, err
	}
	switch parserType {
	case "csv", "json", "xlsx":
	default:
		return nil, fmt.Errorf("%s: %s must be a csv, json, or xlsx file (got %s)", in.File, role, parserType)
	}
	var raw []map[string]string
	headers, _, err := parser.RawRowsEach(ctx, in.Path, pcfg, 0, func(values map[string]string, _ int) error {
		raw = append(raw, values)
		return nil
	})
	if err != nil {
		return nil, err
	}
	cols, detected, err := resolveColumns(role, in.File, in.Parser, headers)
	if err != nil {
		return nil, err
	}
	doc := &document{role: role, cols: cols, detected: detected, file: in.File, rows: make([]row, 0, len(raw))}
	p := in.Parser
	mult := p.ResolvedMultiplier()
	for i, values := range raw {
		loc := domain.Location{File: in.File, Row: i + 2, Sheet: p.Sheet}
		if parserType == "json" {
			loc.Row = i + 1
		}
		rowErr := func(field, reason string) error {
			return &parser.RowError{Source: role, File: in.File, Row: loc.Row, Sheet: loc.Sheet, Column: cols[field], Value: values[cols[field]], Reason: reason}
		}
		cell := func(field string) string {
			if cols[field] == "" {
				return ""
			}
			return strings.TrimSpace(values[cols[field]])
		}
		r := row{document: cell(fieldDocument), po: cell(fieldPONumber), line: cell(fieldLine), item: cell(fieldItem),
			currency: strings.ToUpper(cell(fieldCurrency)), loc: loc}
		var exactAmount *big.Rat
		qtyCell := cell(fieldQuantity)
		if qtyCell == "" {
			return nil, rowErr(fieldQuantity, fmt.Sprintf("quantity column %q is empty", cols[fieldQuantity]))
		}
		if r.qty, err = parseDecimal(qtyCell, p.Decimal, p.Thousands); err != nil {
			return nil, rowErr(fieldQuantity, fmt.Sprintf("quantity column %q: %v", cols[fieldQuantity], err))
		}
		token := ""
		if c := cell(fieldUnitPrice); c != "" {
			price, cur, err := parseMoney(c, p.Decimal, p.Thousands, mult, p.StrictAmounts)
			if err != nil {
				return nil, rowErr(fieldUnitPrice, fmt.Sprintf("unit price column %q: %v", cols[fieldUnitPrice], err))
			}
			r.unitPrice, token = price, cur
		}
		if c := cell(fieldAmount); c != "" {
			amount, cur, err := parseMoney(c, p.Decimal, p.Thousands, mult, p.StrictAmounts)
			if err != nil {
				return nil, rowErr(fieldAmount, fmt.Sprintf("amount column %q: %v", cols[fieldAmount], err))
			}
			if !amount.IsInt() {
				value := strings.TrimSpace(c)
				if p.OnExtraPrecision == config.ExtraPrecisionFail {
					return nil, &parser.RowError{Source: role, File: in.File, Row: loc.Row, Sheet: loc.Sheet, Column: cols[fieldAmount], Value: value,
						Reason: parser.ExtraPrecisionReason(value, mult), ExtraPrecision: true}
				}
				doc.rowsRounded++
				if len(doc.rounded) < domain.MaxRoundedRowsListed {
					doc.rounded = append(doc.rounded, domain.RoundedRow{File: in.File, Row: loc.Row, Sheet: loc.Sheet, Column: cols[fieldAmount], Value: value})
				}
			}
			minor, err := minorUnits(amount)
			if err != nil {
				return nil, rowErr(fieldAmount, fmt.Sprintf("amount column %q: %v", cols[fieldAmount], err))
			}
			r.amount, exactAmount = &minor, amount
			// A code in the amount says which currency a shared symbol in the
			// unit price means.
			if token == "" {
				token = cur
			} else if code, err := parser.ResolveCurrency(cur, token); err == nil && config.IsCurrencyCode(cur) {
				token = code
			}
		}
		if role != config.ThreeWayGoodsReceipts && r.unitPrice == nil && r.amount == nil {
			field := fieldUnitPrice
			if cols[field] == "" {
				field = fieldAmount
			}
			return nil, rowErr(field, fmt.Sprintf("%s column %q is empty", strings.ReplaceAll(field, "_", " "), cols[field]))
		}
		// A unit price derived from the amount, before rounding, when the file
		// has none.
		if r.unitPrice == nil && r.amount != nil && r.qty.Sign() != 0 {
			r.unitPrice = new(big.Rat).Quo(exactAmount, r.qty)
			r.priceDerived = true
		}
		if r.currency == "" {
			if r.currency, err = parser.ResolveCurrency(p.Currency, token); err != nil {
				field := fieldUnitPrice
				if cell(field) == "" {
					field = fieldAmount
				}
				return nil, rowErr(field, fmt.Sprintf("parser.currency is %s, but %v", p.Currency, err))
			}
		}
		doc.rows = append(doc.rows, r)
	}
	return doc, nil
}

func resolveMatchOn(requested string, docs map[string]*document) (string, error) {
	has := func(field string) (bool, string) {
		for _, role := range config.ThreeWayRoles {
			if docs[role].cols[field] == "" {
				return false, role
			}
		}
		return true, ""
	}
	switch requested {
	case config.ThreeWayMatchOnLine, config.ThreeWayMatchOnItem:
		field := fieldLine
		if requested == config.ThreeWayMatchOnItem {
			field = fieldItem
		}
		if ok, missing := has(field); !ok {
			d := docs[missing]
			return "", &ColumnError{Role: missing, File: d.file, Field: field, Headers: headerList(d)}
		}
		return requested, nil
	case "":
		if ok, _ := has(fieldLine); ok {
			return config.ThreeWayMatchOnLine, nil
		}
		if ok, _ := has(fieldItem); ok {
			return config.ThreeWayMatchOnItem, nil
		}
		return "", errors.New("three-way match needs a line number column (line_col) or an item code column (item_col) in all three documents; " +
			"set them under three_way.<document>.parser")
	default:
		return "", fmt.Errorf("match_on must be line or item (got %q)", requested)
	}
}

// headerList lists the columns read from a document; used when a field is
// missing after resolution.
func headerList(d *document) []string {
	var out []string
	for _, f := range fieldOrder {
		if c := d.cols[f]; c != "" {
			out = append(out, c)
		}
	}
	return out
}

// lineKey normalizes a line number or item code: case and surrounding space
// are ignored, and an integer line number loses its leading zeros, so "00010"
// and "10" are the same line.
func lineKey(v string, matchOn string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	if matchOn == config.ThreeWayMatchOnLine {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			return strconv.FormatUint(n, 10)
		}
	}
	return v
}

func poKey(v string) string { return strings.ToUpper(strings.TrimSpace(v)) }

// line gathers the rows of one purchase order line, or one unordered row.
type line struct {
	po       *row
	receipts []row
	invoices []row
	// first is the first row seen, for lines without a purchase order.
	first row
}

type matcher struct {
	matchOn    string
	pricePct   *big.Rat
	priceMinor *big.Rat
	qtyAbs     *big.Rat
	qtyPct     *big.Rat
	amountTol  int64
	lines      []*line
	byKey      map[string]*line
	// billed holds each invoice row's amount and expected amount, in
	// line order, for the per-invoice totals.
	billed []billed
	// sharedSymbols holds, by document role, a currency symbol that several
	// currencies use and that kept a line from being compared.
	sharedSymbols map[string]string
}

// billed is one invoice row's contribution to its invoice's totals.
type billed struct {
	document, po, currency, status string
	amount, expected               int64
}

func newMatcher(matchOn string, t config.ThreeWayTolerances) *matcher {
	return &matcher{
		matchOn: matchOn, pricePct: ratFromFloat(t.PricePercent), priceMinor: ratFromFloat(t.PriceMinor),
		qtyAbs: ratFromFloat(t.Quantity), qtyPct: ratFromFloat(t.QuantityPercent), amountTol: t.AmountMinor,
		byKey: map[string]*line{}, sharedSymbols: map[string]string{},
	}
}

func (m *matcher) key(r row) string {
	v := r.line
	if m.matchOn == config.ThreeWayMatchOnItem {
		v = r.item
	}
	return poKey(r.po) + "\x00" + lineKey(v, m.matchOn)
}

// join groups receipt and invoice rows under their purchase order line.
// Rows with no purchase order line form lines of their own: rows naming the
// same PO number and line share one.
func (m *matcher) join(docs map[string]*document) error {
	po := docs[config.ThreeWayPurchaseOrders]
	for i := range po.rows {
		r := po.rows[i]
		k := m.key(r)
		if prev, ok := m.byKey[k]; ok {
			name := "line " + strconv.Quote(r.line)
			if m.matchOn == config.ThreeWayMatchOnItem {
				name = "item " + strconv.Quote(r.item)
			}
			hint := "each purchase order line must appear once"
			if m.matchOn == config.ThreeWayMatchOnItem {
				hint += "; map line_col in all three documents to tell lines of the same item apart"
			}
			return &InputError{Role: config.ThreeWayPurchaseOrders, File: po.file, Rows: []domain.Location{prev.po.loc, r.loc},
				Reason: fmt.Sprintf("purchase order %q %s appears twice (rows %d and %d); %s", r.po, name, prev.po.loc.Row, r.loc.Row, hint)}
		}
		l := &line{po: &r, first: r}
		m.byKey[k] = l
		m.lines = append(m.lines, l)
	}
	for _, role := range []string{config.ThreeWayGoodsReceipts, config.ThreeWayInvoices} {
		for _, r := range docs[role].rows {
			k := m.key(r)
			if poKey(r.po) == "" {
				// No PO number: nothing to join with, so each row is its own line.
				k = role + "\x00" + strconv.Itoa(r.loc.Row)
			}
			l, ok := m.byKey[k]
			if !ok {
				l = &line{first: r}
				m.byKey[k] = l
				m.lines = append(m.lines, l)
			}
			if role == config.ThreeWayGoodsReceipts {
				l.receipts = append(l.receipts, r)
			} else {
				l.invoices = append(l.invoices, r)
			}
		}
	}
	return nil
}

// qtyTolerance is the quantity a line may exceed base by.
func (m *matcher) qtyTolerance(base *big.Rat) *big.Rat {
	return maxRat(m.qtyAbs, percentOf(base, m.qtyPct))
}

func (m *matcher) evaluate(l *line) (schemas.ThreeWayLine, error) {
	issues := map[string]bool{}
	ordered, received, invoiced := new(big.Rat), new(big.Rat), new(big.Rat)
	var price *big.Rat
	currency := l.first.currency
	out := schemas.ThreeWayLine{PONumber: l.first.po, Line: l.first.line, Item: l.first.item,
		Receipts: []schemas.ThreeWayRow{}, Invoices: []schemas.ThreeWayRow{}}
	if l.po != nil {
		ordered.Set(l.po.qty)
		price = l.po.unitPrice
		currency = l.po.currency
		pr := reportRow(*l.po)
		out.PurchaseOrder = &pr
		out.UnitPriceMinor = formatDecimal(price)
	} else {
		issues[schemas.ThreeWayIssueNotOrdered] = true
	}
	for _, r := range l.receipts {
		received.Add(received, r.qty)
		out.Receipts = append(out.Receipts, reportRow(r))
	}
	var amounts schemas.ThreeWayAmounts
	var err error
	var bills []billed
	for _, r := range l.invoices {
		invoiced.Add(invoiced, r.qty)
		if currency == "" {
			currency = r.currency
		}
		row := reportRow(r)
		amount, lineIssue, err := m.invoiceAmount(r)
		if err != nil {
			return out, err
		}
		if lineIssue {
			issues[schemas.ThreeWayIssueLineTotalMismatch] = true
		}
		if amounts.InvoicedMinor, err = addInt64(amounts.InvoicedMinor, amount); err != nil {
			return out, err
		}
		row.Price = m.priceCheck(l.po, r, issues)
		out.Invoices = append(out.Invoices, row)
		b := billed{document: r.document, po: r.po, currency: r.currency, amount: amount}
		if l.po != nil && price != nil {
			if b.expected, err = minorUnits(mul(r.qty, price)); err != nil {
				return out, err
			}
		}
		bills = append(bills, b)
	}
	out.Currency = currency

	if l.po != nil {
		if len(l.invoices) == 0 {
			issues[schemas.ThreeWayIssueNotInvoiced] = true
		} else {
			if received.Sign() <= 0 && invoiced.Sign() > 0 {
				issues[schemas.ThreeWayIssueNotReceived] = true
			} else if sub(invoiced, received).Cmp(m.qtyTolerance(received)) > 0 {
				issues[schemas.ThreeWayIssueInvoicedOverReceived] = true
			}
			if sub(invoiced, ordered).Cmp(m.qtyTolerance(ordered)) > 0 {
				issues[schemas.ThreeWayIssueInvoicedOverOrdered] = true
			}
		}
	}
	out.Quantity = schemas.ThreeWayQuantities{
		Ordered: formatDecimal(ordered), Received: formatDecimal(received), Invoiced: formatDecimal(invoiced),
		InvoicedOverReceived: formatDecimal(sub(invoiced, received)), InvoicedOverOrdered: formatDecimal(sub(invoiced, ordered)),
	}

	if l.po != nil {
		if l.po.amount != nil {
			amounts.OrderedMinor = *l.po.amount
		} else if price != nil {
			if amounts.OrderedMinor, err = minorUnits(mul(ordered, price)); err != nil {
				return out, err
			}
		}
		if price != nil {
			if amounts.ReceivedMinor, err = minorUnits(mul(received, price)); err != nil {
				return out, err
			}
			if amounts.ExpectedMinor, err = minorUnits(mul(invoiced, price)); err != nil {
				return out, err
			}
		}
	}
	amounts.VarianceMinor = amounts.InvoicedMinor - amounts.ExpectedMinor
	out.Amounts = amounts

	out.Issues = []string{}
	for _, issue := range schemas.ThreeWayIssues {
		if issues[issue] {
			out.Issues = append(out.Issues, issue)
		}
	}
	out.Status = statusOf(issues)
	for _, b := range bills {
		b.status = out.Status
		m.billed = append(m.billed, b)
	}
	return out, nil
}

// invoiceAmount returns an invoice row's amount: its amount column, else
// quantity × unit price. lineIssue reports an amount that disagrees with
// quantity × unit price beyond the amount tolerance.
func (m *matcher) invoiceAmount(r row) (amount int64, lineIssue bool, err error) {
	if r.amount == nil {
		amount, err = minorUnits(mul(r.qty, r.unitPrice))
		return amount, false, err
	}
	if r.unitPrice != nil && !r.priceDerived {
		computed, err := minorUnits(mul(r.qty, r.unitPrice))
		if err != nil {
			return 0, false, err
		}
		diff := *r.amount - computed
		if diff < 0 {
			diff = -diff
		}
		lineIssue = diff > m.amountTol
	}
	return *r.amount, lineIssue, nil
}

// priceCheck compares an invoice row's unit price with the purchase order's
// and records any issue.
func (m *matcher) priceCheck(po *row, r row, issues map[string]bool) *schemas.ThreeWayPriceCheck {
	check := &schemas.ThreeWayPriceCheck{Status: schemas.ThreeWayPriceUnchecked, ActualMinor: formatDecimal(r.unitPrice)}
	if po == nil || po.unitPrice == nil || r.unitPrice == nil {
		return check
	}
	check.ExpectedMinor = formatDecimal(po.unitPrice)
	if po.currency != "" && r.currency != "" && po.currency != r.currency {
		issues[schemas.ThreeWayIssueCurrencyMismatch] = true
		if parser.IsSharedSymbol(po.currency) {
			m.sharedSymbols[config.ThreeWayPurchaseOrders] = po.currency
		}
		if parser.IsSharedSymbol(r.currency) {
			m.sharedSymbols[config.ThreeWayInvoices] = r.currency
		}
		return check
	}
	delta := sub(r.unitPrice, po.unitPrice)
	tolerance := maxRat(m.priceMinor, percentOf(po.unitPrice, m.pricePct))
	check.DeltaMinor = formatDecimal(delta)
	check.ToleranceMinor = formatDecimal(tolerance)
	if po.unitPrice.Sign() != 0 {
		check.DeltaPercent = formatRat(new(big.Rat).Quo(mul(delta, ratHundred), new(big.Rat).Abs(po.unitPrice)), 4)
	}
	switch abs := new(big.Rat).Abs(delta); {
	case abs.Sign() == 0:
		check.Status = schemas.ThreeWayPriceMatch
	case abs.Cmp(tolerance) <= 0:
		check.Status = schemas.ThreeWayPriceWithinTolerance
	default:
		check.Status = schemas.ThreeWayPriceVariance
		issues[schemas.ThreeWayIssuePriceVariance] = true
	}
	return check
}

func statusOf(issues map[string]bool) string {
	switch {
	case issues[schemas.ThreeWayIssueNotOrdered]:
		return schemas.ThreeWayStatusNotOrdered
	case issues[schemas.ThreeWayIssueNotReceived]:
		return schemas.ThreeWayStatusNotReceived
	case issues[schemas.ThreeWayIssueInvoicedOverReceived], issues[schemas.ThreeWayIssueInvoicedOverOrdered]:
		return schemas.ThreeWayStatusQuantityVariance
	case issues[schemas.ThreeWayIssuePriceVariance], issues[schemas.ThreeWayIssueCurrencyMismatch], issues[schemas.ThreeWayIssueLineTotalMismatch]:
		return schemas.ThreeWayStatusPriceVariance
	case issues[schemas.ThreeWayIssueNotInvoiced]:
		return schemas.ThreeWayStatusNotInvoiced
	default:
		return schemas.ThreeWayStatusMatched
	}
}

func reportRow(r row) schemas.ThreeWayRow {
	return schemas.ThreeWayRow{
		Document: r.document, PONumber: r.po, Line: r.line, Item: r.item, Quantity: formatDecimal(r.qty),
		UnitPriceMinor: formatDecimal(r.unitPrice), AmountMinor: r.amount, Currency: r.currency, Location: r.loc,
	}
}

var severity = func() map[string]int {
	out := map[string]int{}
	for i, s := range schemas.ThreeWayStatuses {
		out[s] = i
	}
	return out
}()

// worse returns the more severe of two statuses; "" is the least severe.
func worse(a, b string) string {
	if a == "" {
		return b
	}
	if b != "" && severity[b] < severity[a] {
		return b
	}
	return a
}

func isException(status string) bool {
	return status != schemas.ThreeWayStatusMatched && status != schemas.ThreeWayStatusNotInvoiced
}

func addAmounts(dst *schemas.ThreeWayAmounts, a schemas.ThreeWayAmounts) error {
	var err error
	for _, p := range []struct {
		dst *int64
		v   int64
	}{
		{&dst.OrderedMinor, a.OrderedMinor}, {&dst.ReceivedMinor, a.ReceivedMinor}, {&dst.InvoicedMinor, a.InvoicedMinor},
		{&dst.ExpectedMinor, a.ExpectedMinor}, {&dst.VarianceMinor, a.VarianceMinor},
	} {
		if *p.dst, err = addInt64(*p.dst, p.v); err != nil {
			return err
		}
	}
	return nil
}

// summarize counts statuses and builds the per-currency, per-PO, and
// per-invoice totals.
func summarize(report *schemas.ThreeWay, billed []billed) error {
	s := &report.Summary
	totals := map[string]*schemas.ThreeWayTotals{}
	pos := map[string]*schemas.ThreeWayPurchaseOrder{}
	var poOrder []string
	invoices := map[string]*schemas.ThreeWayInvoice{}
	var invoiceOrder []string
	for _, l := range report.Lines {
		s.Lines++
		switch l.Status {
		case schemas.ThreeWayStatusMatched:
			s.Matched++
		case schemas.ThreeWayStatusPriceVariance:
			s.PriceVariance++
		case schemas.ThreeWayStatusQuantityVariance:
			s.QuantityVariance++
		case schemas.ThreeWayStatusNotReceived:
			s.NotReceived++
		case schemas.ThreeWayStatusNotOrdered:
			s.NotOrdered++
		case schemas.ThreeWayStatusNotInvoiced:
			s.NotInvoiced++
		}
		if isException(l.Status) {
			s.Exceptions++
		}
		t, ok := totals[l.Currency]
		if !ok {
			t = &schemas.ThreeWayTotals{Currency: l.Currency}
			totals[l.Currency] = t
		}
		if err := addAmounts(&t.ThreeWayAmounts, l.Amounts); err != nil {
			return err
		}
		if l.PurchaseOrder != nil {
			k := poKey(l.PONumber)
			po, ok := pos[k]
			if !ok {
				po = &schemas.ThreeWayPurchaseOrder{PONumber: l.PONumber, Currency: l.Currency}
				pos[k] = po
				poOrder = append(poOrder, k)
			}
			po.Lines++
			po.Status = worse(po.Status, l.Status)
			if isException(l.Status) {
				po.Exceptions++
			}
			if po.Currency != l.Currency {
				po.Currency = ""
			}
			if err := addAmounts(&po.Amounts, l.Amounts); err != nil {
				return err
			}
		}
	}
	for _, b := range billed {
		k := strings.ToUpper(b.document)
		doc, ok := invoices[k]
		if !ok {
			doc = &schemas.ThreeWayInvoice{Document: b.document, PONumbers: []string{}, Currency: b.currency}
			invoices[k] = doc
			invoiceOrder = append(invoiceOrder, k)
		}
		doc.Lines++
		doc.Status = worse(doc.Status, b.status)
		if b.po != "" && !contains(doc.PONumbers, b.po) {
			doc.PONumbers = append(doc.PONumbers, b.po)
		}
		if doc.Currency != b.currency {
			doc.Currency = ""
		}
		var err error
		if doc.AmountMinor, err = addInt64(doc.AmountMinor, b.amount); err != nil {
			return err
		}
		if doc.ExpectedMinor, err = addInt64(doc.ExpectedMinor, b.expected); err != nil {
			return err
		}
		doc.VarianceMinor = doc.AmountMinor - doc.ExpectedMinor
	}
	currencies := make([]string, 0, len(totals))
	for c := range totals {
		currencies = append(currencies, c)
	}
	sort.Strings(currencies)
	s.Totals = make([]schemas.ThreeWayTotals, 0, len(currencies))
	for _, c := range currencies {
		s.Totals = append(s.Totals, *totals[c])
	}
	for _, k := range poOrder {
		report.PurchaseOrders = append(report.PurchaseOrders, *pos[k])
	}
	for _, k := range invoiceOrder {
		report.Invoices = append(report.Invoices, *invoices[k])
	}
	return nil
}

// hasDocuments reports whether d has a document number column, so its rows
// can be totalled per document.
func hasDocuments(d *document) bool { return d.cols[fieldDocument] != "" }

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
