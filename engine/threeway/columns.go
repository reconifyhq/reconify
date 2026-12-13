package threeway

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/schemas"
)

// Field names, as reported in documents.*.detected and in errors.
const (
	fieldDocument  = "document"
	fieldPONumber  = "po_number"
	fieldLine      = "line"
	fieldItem      = "item"
	fieldQuantity  = "quantity"
	fieldUnitPrice = "unit_price"
	fieldAmount    = "amount"
	fieldCurrency  = "currency"
)

// fieldOrder is the order fields are resolved in: a header claimed by an
// earlier field is not offered to a later one.
var fieldOrder = []string{fieldPONumber, fieldDocument, fieldLine, fieldItem, fieldQuantity, fieldUnitPrice, fieldAmount, fieldCurrency}

// configKeys names the parser key of each field, for messages.
var configKeys = map[string]string{
	fieldDocument: "document_col", fieldPONumber: "po_col", fieldLine: "line_col", fieldItem: "item_col",
	fieldQuantity: "quantity_col", fieldUnitPrice: "unit_price_col", fieldAmount: "amount_col", fieldCurrency: "currency_col",
}

// aliases are the normalized header names detected for each field, most
// specific first. Normalization lowercases and drops everything but letters
// and digits, so "PO Number", "po_number", and "PO-Number" are all ponumber.
var aliases = map[string][]string{
	fieldPONumber: {"ponumber", "pono", "ponum", "poid", "poref", "poreference", "po", "purchaseordernumber", "purchaseorderno",
		"purchaseorderid", "purchaseorder", "ordernumber", "orderno", "orderid"},
	fieldLine: {"polinenumber", "polineno", "poline", "linenumber", "lineno", "linenum", "lineid", "line", "lineitem", "itemline", "position", "posnr"},
	fieldItem: {"itemcode", "itemnumber", "itemno", "itemid", "item", "sku", "partnumber", "partno", "part", "materialnumber", "material",
		"productcode", "productid", "product", "articlenumber", "article"},
	fieldUnitPrice: {"unitprice", "unitcost", "priceperunit", "netprice", "price", "rate"},
	fieldAmount:    {"lineamount", "linetotal", "extendedamount", "extendedprice", "netamount", "amount", "total", "value"},
	fieldCurrency:  {"currency", "currencycode", "ccy", "cur"},
}

// roleAliases are the role-specific names of the document and quantity
// fields; role quantity names are tried before the generic ones.
var roleAliases = map[string]map[string][]string{
	config.ThreeWayPurchaseOrders: {
		fieldQuantity: {"quantityordered", "qtyordered", "orderedquantity", "orderedqty", "orderquantity", "orderqty"},
	},
	config.ThreeWayGoodsReceipts: {
		fieldDocument: {"receiptnumber", "receiptno", "receiptid", "receipt", "grnnumber", "grnno", "grn", "grnumber", "grno",
			"goodsreceiptnumber", "goodsreceiptno", "goodsreceipt", "deliverynotenumber", "deliverynote", "deliverynumber"},
		fieldQuantity: {"quantityreceived", "qtyreceived", "receivedquantity", "receivedqty", "receiptquantity", "receiptqty"},
	},
	config.ThreeWayInvoices: {
		fieldDocument: {"invoicenumber", "invoiceno", "invoiceid", "invoice", "invno", "invoiceref", "billnumber", "billno"},
		fieldQuantity: {"quantityinvoiced", "qtyinvoiced", "invoicedquantity", "invoicedqty", "quantitybilled", "billedqty",
			"invoicequantity", "invoiceqty"},
	},
}

var genericQuantity = []string{"quantity", "qty"}

func normalizeHeader(h string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, h)
}

func configuredColumns(p config.ThreeWayParserCfg) map[string]string {
	return map[string]string{
		fieldDocument: p.DocumentCol, fieldPONumber: p.POCol, fieldLine: p.LineCol, fieldItem: p.ItemCol,
		fieldQuantity: p.QuantityCol, fieldUnitPrice: p.UnitPriceCol, fieldAmount: p.AmountCol, fieldCurrency: p.CurrencyCol,
	}
}

func fieldsFor(role string) []string {
	out := make([]string, 0, len(fieldOrder))
	for _, f := range fieldOrder {
		switch {
		case f == fieldDocument && role == config.ThreeWayPurchaseOrders:
			// The PO number is the purchase order's document.
		case (f == fieldUnitPrice || f == fieldAmount) && role == config.ThreeWayGoodsReceipts:
			// Receipts are priced at the purchase order price.
		default:
			out = append(out, f)
		}
	}
	return out
}

func candidates(role, field string) []string {
	specific := roleAliases[role][field]
	switch field {
	case fieldQuantity:
		return append(append([]string(nil), specific...), genericQuantity...)
	case fieldDocument:
		return specific
	default:
		return aliases[field]
	}
}

// ColumnError reports a configured column missing from a file, or a required
// field no header could be detected for.
type ColumnError struct {
	Role    string
	File    string
	Field   string
	Column  string
	Headers []string
}

func (e *ColumnError) Error() string {
	if e.Column != "" {
		return fmt.Sprintf("%s: %s column %q (three_way.%s.parser.%s) is not in the file; columns: %s",
			e.File, e.Role, e.Column, e.Role, configKeys[e.Field], strings.Join(e.Headers, ", "))
	}
	return fmt.Sprintf("%s: no %s column found for %s; set three_way.%s.parser.%s (columns: %s)",
		e.File, strings.ReplaceAll(e.Field, "_", " "), e.Role, e.Role, configKeys[e.Field], strings.Join(e.Headers, ", "))
}

// resolveColumns maps each field to a header: the configured column, else
// the first header matching one of the field's names. It returns the columns
// and the fields that were detected.
func resolveColumns(role, file string, p config.ThreeWayParserCfg, headers []string) (map[string]string, []string, error) {
	configured := configuredColumns(p)
	present := make(map[string]bool, len(headers))
	byName := map[string]string{}
	for _, h := range headers {
		present[h] = true
		if n := normalizeHeader(h); n != "" {
			if _, seen := byName[n]; !seen {
				byName[n] = h
			}
		}
	}
	cols := map[string]string{}
	used := map[string]bool{}
	fields := fieldsFor(role)
	for _, f := range fields {
		if c := configured[f]; c != "" {
			if !present[c] {
				return nil, nil, &ColumnError{Role: role, File: file, Field: f, Column: c, Headers: headers}
			}
			cols[f], used[c] = c, true
		}
	}
	detected := []string{}
	for _, f := range fields {
		if cols[f] != "" {
			continue
		}
		for _, name := range candidates(role, f) {
			if h, ok := byName[name]; ok && !used[h] {
				cols[f], used[h] = h, true
				detected = append(detected, f)
				break
			}
		}
	}
	for _, f := range []string{fieldPONumber, fieldQuantity} {
		if cols[f] == "" {
			return nil, nil, &ColumnError{Role: role, File: file, Field: f, Headers: headers}
		}
	}
	if role != config.ThreeWayGoodsReceipts && cols[fieldUnitPrice] == "" && cols[fieldAmount] == "" {
		return nil, nil, &ColumnError{Role: role, File: file, Field: fieldUnitPrice, Headers: headers}
	}
	return cols, detected, nil
}

func reportColumns(cols map[string]string) schemas.ThreeWayColumns {
	return schemas.ThreeWayColumns{
		Document: cols[fieldDocument], PONumber: cols[fieldPONumber], Line: cols[fieldLine], Item: cols[fieldItem],
		Quantity: cols[fieldQuantity], UnitPrice: cols[fieldUnitPrice], Amount: cols[fieldAmount], Currency: cols[fieldCurrency],
	}
}
