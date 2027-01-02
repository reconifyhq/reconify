package threeway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

var update = flag.Bool("update", false, "rewrite testdata/report.golden.json")

func fixtureInputs() Inputs {
	in := func(name string) Input {
		return Input{Path: filepath.Join("testdata", name), File: name}
	}
	return Inputs{PurchaseOrders: in("purchase_orders.csv"), GoodsReceipts: in("goods_receipts.csv"), Invoices: in("invoices.csv")}
}

func fixtureReport(t *testing.T) schemas.ThreeWay {
	t.Helper()
	report, err := Match(context.Background(), fixtureInputs(), Options{Tolerances: config.ThreeWayTolerances{PricePercent: 2}})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func lineFor(t *testing.T, report schemas.ThreeWay, po, line string) schemas.ThreeWayLine {
	t.Helper()
	for _, l := range report.Lines {
		if l.PONumber == po && l.Line == line {
			return l
		}
	}
	t.Fatalf("no line %s/%s in report", po, line)
	return schemas.ThreeWayLine{}
}

func TestMatchFixtureGolden(t *testing.T) {
	report := fixtureReport(t)
	got, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	golden := filepath.Join("testdata", "report.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden) // #nosec G304 -- fixed test fixture path.
	if err != nil {
		t.Fatalf("%v (run go test ./engine/threeway -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("report differs from testdata/report.golden.json; run go test ./engine/threeway -update and review the diff")
	}
	again, err := json.MarshalIndent(fixtureReport(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(again, '\n'), got) {
		t.Fatal("two runs over the same inputs produced different reports")
	}
}

func TestMatchFixtureOutcomes(t *testing.T) {
	report := fixtureReport(t)
	if report.MatchOn != config.ThreeWayMatchOnLine {
		t.Fatalf("match_on = %q, want line", report.MatchOn)
	}
	cases := []struct {
		po, line, status string
		issues           []string
	}{
		{"PO-1001", "1", schemas.ThreeWayStatusMatched, nil},                                                          // full match
		{"PO-1001", "2", schemas.ThreeWayStatusMatched, nil},                                                          // partial receipt, invoiced as received
		{"PO-1002", "1", schemas.ThreeWayStatusMatched, nil},                                                          // price within tolerance
		{"PO-1002", "2", schemas.ThreeWayStatusPriceVariance, []string{schemas.ThreeWayIssuePriceVariance}},           // price above tolerance
		{"PO-1003", "1", schemas.ThreeWayStatusNotInvoiced, []string{schemas.ThreeWayIssueNotInvoiced}},               // received, never invoiced
		{"PO-1003", "2", schemas.ThreeWayStatusNotInvoiced, []string{schemas.ThreeWayIssueNotInvoiced}},               // never received or invoiced
		{"PO-1004", "1", schemas.ThreeWayStatusQuantityVariance, []string{schemas.ThreeWayIssueInvoicedOverReceived}}, // partial receipt, invoiced in full
		{"PO-1004", "2", schemas.ThreeWayStatusNotReceived, []string{schemas.ThreeWayIssueNotReceived}},
		{"", "1", schemas.ThreeWayStatusNotOrdered, []string{schemas.ThreeWayIssueNotOrdered}},        // invoice without PO
		{"PO-1002", "3", schemas.ThreeWayStatusNotOrdered, []string{schemas.ThreeWayIssueNotOrdered}}, // line not on the PO
	}
	if len(report.Lines) != len(cases) {
		t.Fatalf("got %d lines, want %d", len(report.Lines), len(cases))
	}
	for _, tc := range cases {
		l := lineFor(t, report, tc.po, tc.line)
		if l.Status != tc.status || strings.Join(l.Issues, ",") != strings.Join(tc.issues, ",") {
			t.Errorf("%s/%s: status %q issues %v, want %q %v", tc.po, tc.line, l.Status, l.Issues, tc.status, tc.issues)
		}
	}

	partial := lineFor(t, report, "PO-1001", "2")
	if q := partial.Quantity; q.Ordered != "100" || q.Received != "60" || q.Invoiced != "60" || q.InvoicedOverOrdered != "-40" {
		t.Errorf("partial receipt quantities = %+v", q)
	}
	if len(partial.Receipts) != 2 || partial.Receipts[1].Document != "GR-507" || partial.Receipts[1].Location.Row != 8 {
		t.Errorf("partial receipt rows = %+v", partial.Receipts)
	}

	within := lineFor(t, report, "PO-1002", "1").Invoices[0].Price
	if within.Status != schemas.ThreeWayPriceWithinTolerance || within.DeltaMinor != "60" || within.DeltaPercent != "1.5" || within.ToleranceMinor != "80" {
		t.Errorf("within-tolerance price check = %+v", within)
	}
	above := lineFor(t, report, "PO-1002", "2")
	if p := above.Invoices[0].Price; p.Status != schemas.ThreeWayPriceVariance || p.DeltaMinor != "100" || p.DeltaPercent != "4" {
		t.Errorf("above-tolerance price check = %+v", p)
	}
	if a := above.Amounts; a.InvoicedMinor != 20800 || a.ExpectedMinor != 20000 || a.VarianceMinor != 800 {
		t.Errorf("price variance amounts = %+v", a)
	}

	s := report.Summary
	if s.Lines != 10 || s.Matched != 3 || s.PriceVariance != 1 || s.QuantityVariance != 1 || s.NotReceived != 1 ||
		s.NotOrdered != 2 || s.NotInvoiced != 2 || s.Exceptions != 5 {
		t.Errorf("summary = %+v", s)
	}
	if len(s.Totals) != 1 || s.Totals[0].Currency != "USD" || s.Totals[0].InvoicedMinor != 114900 {
		t.Errorf("totals = %+v", s.Totals)
	}

	if len(report.PurchaseOrders) != 4 || report.PurchaseOrders[2].PONumber != "PO-1003" ||
		report.PurchaseOrders[2].Status != schemas.ThreeWayStatusNotInvoiced || report.PurchaseOrders[2].Amounts.OrderedMinor != 66000 {
		t.Errorf("purchase orders = %+v", report.PurchaseOrders)
	}
	if len(report.Invoices) != 5 {
		t.Fatalf("invoices = %+v", report.Invoices)
	}
	if inv := report.Invoices[1]; inv.Document != "INV-9002" || inv.Status != schemas.ThreeWayStatusPriceVariance ||
		inv.AmountMinor != 41100 || inv.ExpectedMinor != 40000 || inv.VarianceMinor != 1100 {
		t.Errorf("INV-9002 = %+v", inv)
	}
	if inv := report.Invoices[3]; inv.Document != "INV-9004" || len(inv.PONumbers) != 0 || inv.ExpectedMinor != 0 || inv.VarianceMinor != 9500 {
		t.Errorf("INV-9004 = %+v", inv)
	}

	cols := report.Documents.Invoices.Columns
	if cols.Document != "Invoice Number" || cols.Quantity != "Qty Invoiced" || cols.Amount != "Line Total" {
		t.Errorf("detected invoice columns = %+v", cols)
	}
}

func writeFiles(t *testing.T, files map[string]string) Inputs {
	t.Helper()
	dir := t.TempDir()
	in := func(name string) Input {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(files[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		return Input{Path: path, File: name}
	}
	return Inputs{PurchaseOrders: in("po.csv"), GoodsReceipts: in("gr.csv"), Invoices: in("inv.csv")}
}

func TestMatchToleranceBoundaries(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,unit_price\nP1,1,10,10.00\nP2,1,100,1.00\n",
		"gr.csv":  "po,line,qty\nP1,1,10\nP2,1,100\n",
		"inv.csv": "po,line,qty,unit_price\nP1,1,10,10.20\nP2,1,102,1.00\n",
	})
	run := func(tol config.ThreeWayTolerances) schemas.ThreeWay {
		report, err := Match(context.Background(), inputs, Options{Tolerances: tol})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	exact := run(config.ThreeWayTolerances{})
	if exact.Lines[0].Status != schemas.ThreeWayStatusPriceVariance || exact.Lines[1].Status != schemas.ThreeWayStatusQuantityVariance {
		t.Fatalf("zero tolerance: %s, %s", exact.Lines[0].Status, exact.Lines[1].Status)
	}
	if got := exact.Lines[1].Issues; strings.Join(got, ",") != "invoiced_over_received,invoiced_over_ordered" {
		t.Fatalf("issues = %v", got)
	}
	// 2% of 10.00 is exactly the 0.20 delta, and 2% of 100 is exactly the 2 extra units.
	edge := run(config.ThreeWayTolerances{PricePercent: 2, QuantityPercent: 2})
	if edge.Lines[0].Status != schemas.ThreeWayStatusMatched || edge.Lines[1].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("tolerance at the boundary: %s, %s", edge.Lines[0].Status, edge.Lines[1].Status)
	}
	// The larger of the two limits applies.
	larger := run(config.ThreeWayTolerances{PricePercent: 1, PriceMinor: 20, Quantity: 2})
	if larger.Lines[0].Status != schemas.ThreeWayStatusMatched || larger.Lines[1].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("larger limit: %s, %s", larger.Lines[0].Status, larger.Lines[1].Status)
	}
	if larger.Tolerances.PriceMinor != "20" || larger.Tolerances.Quantity != "2" {
		t.Fatalf("tolerances = %+v", larger.Tolerances)
	}
}

func TestMatchOnItemWithLeadingZerosAndDecimals(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "PO,Line,SKU,Quantity,Price\npo-7,00010,abc,2.5,0.125\npo-7,00020,xyz,1,4\n",
		"gr.csv":  "PO,SKU,Quantity\nPO-7,ABC,2.5\nPO-7,XYZ,1\n",
		"inv.csv": "PO,SKU,Quantity,Amount\nPO-7,abc,2.5,0.31\nPO-7,xyz,1,4.00\n",
	})
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.MatchOn != config.ThreeWayMatchOnItem {
		t.Fatalf("match_on = %q, want item (receipts have no line column)", report.MatchOn)
	}
	l := report.Lines[0]
	if l.Status != schemas.ThreeWayStatusPriceVariance || l.UnitPriceMinor != "12.5" || l.Quantity.Invoiced != "2.5" {
		t.Fatalf("line = %+v", l)
	}
	// 0.31 / 2.5 = 12.4 minor per unit against 12.5 ordered.
	if p := l.Invoices[0].Price; p.ActualMinor != "12.4" || p.DeltaMinor != "-0.1" || p.DeltaPercent != "-0.8" {
		t.Fatalf("price = %+v", p)
	}
	if a := l.Amounts; a.OrderedMinor != 31 || a.InvoicedMinor != 31 || a.ExpectedMinor != 31 || a.VarianceMinor != 0 {
		t.Fatalf("amounts = %+v", a)
	}
	if report.Lines[1].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("second line = %+v", report.Lines[1])
	}
}

func TestMatchLeadingZeroLineNumbers(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,unit_price\nP1,00010,1,5\n",
		"gr.csv":  "po,line,qty\nP1,10,1\n",
		"inv.csv": "po,line,qty,unit_price\np1,010,1,5\n",
	})
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Lines) != 1 || report.Lines[0].Status != schemas.ThreeWayStatusMatched || report.Lines[0].Line != "00010" {
		t.Fatalf("lines = %+v", report.Lines)
	}
}

func TestMatchCurrencyAndLineTotal(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,unit_price\nP1,1,2,EUR 10.00\nP1,2,1,10\n",
		"gr.csv":  "po,line,qty\nP1,1,2\nP1,2,1\n",
		"inv.csv": "po,line,qty,unit_price,amount\nP1,1,2,$10.00,$20.00\nP1,2,1,10,10.05\n",
	})
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	first := report.Lines[0]
	if first.Status != schemas.ThreeWayStatusPriceVariance || strings.Join(first.Issues, ",") != schemas.ThreeWayIssueCurrencyMismatch ||
		first.Invoices[0].Price.Status != schemas.ThreeWayPriceUnchecked || first.Currency != "EUR" || first.Invoices[0].Currency != "$" {
		t.Fatalf("currency mismatch line = %+v", first)
	}
	second := report.Lines[1]
	if strings.Join(second.Issues, ",") != schemas.ThreeWayIssueLineTotalMismatch {
		t.Fatalf("line total line = %+v", second)
	}
	report, err = Match(context.Background(), inputs, Options{Tolerances: config.ThreeWayTolerances{AmountMinor: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Lines[1].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("within amount tolerance = %+v", report.Lines[1])
	}
	if len(report.Summary.Totals) != 2 || report.Summary.Totals[0].Currency != "" || report.Summary.Totals[1].Currency != "EUR" {
		t.Fatalf("totals = %+v", report.Summary.Totals)
	}
}

func TestMatchReportsRoundedLineTotals(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,amount\nP1,1,1,10.005\nP1,2,1,5.0000\n",
		"gr.csv":  "po,line,qty\nP1,1,1\nP1,2,1\n",
		"inv.csv": "po,line,qty,unit_price,amount\nP1,1,1,10.01,10.01\nP1,2,1,5,5\n",
	})
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	po := report.Documents.PurchaseOrders
	want := domain.RoundedRow{File: "po.csv", Row: 2, Column: "amount", Value: "10.005"}
	if po.RowsRounded != 1 || len(po.RoundedRows) != 1 || po.RoundedRows[0] != want || report.Documents.Invoices.RowsRounded != 0 {
		t.Fatalf("documents = %+v", report.Documents)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], `"purchase_orders": rounded amounts in 1 row`) {
		t.Fatalf("warnings = %q", report.Warnings)
	}
	// The unit price derived from the total keeps its decimals, so the
	// rounded total does not make two different prices equal.
	if first := report.Lines[0]; first.UnitPriceMinor != "1000.5" || *first.PurchaseOrder.AmountMinor != 1001 ||
		first.Status != schemas.ThreeWayStatusPriceVariance || report.Lines[1].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("lines = %+v", report.Lines)
	}

	inputs.PurchaseOrders.Parser.OnExtraPrecision = config.ExtraPrecisionFail
	_, err = Match(context.Background(), inputs, Options{})
	var rowErr *parser.RowError
	if !errors.As(err, &rowErr) || !rowErr.ExtraPrecision || rowErr.Row != 2 || rowErr.Column != "amount" || rowErr.Value != "10.005" {
		t.Fatalf("fail: err = %v", err)
	}
}

func TestMatchDoesNotGuessSharedSymbols(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,unit_price,currency\nP1,1,1,10,CAD\n",
		"gr.csv":  "po,line,qty\nP1,1,1\n",
		"inv.csv": "po,line,qty,unit_price\nP1,1,1,$10.00\n",
	})
	match := func(currency string) (schemas.ThreeWay, error) {
		inputs.Invoices.Parser.Currency = currency
		return Match(context.Background(), inputs, Options{})
	}
	report, err := match("")
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Lines[0]; strings.Join(got.Issues, ",") != schemas.ThreeWayIssueCurrencyMismatch || got.Invoices[0].Currency != "$" {
		t.Fatalf("line = %+v", got)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "three_way.invoices.parser.currency") {
		t.Fatalf("warnings = %q", report.Warnings)
	}
	if report, err = match("CAD"); err != nil || report.Lines[0].Status != schemas.ThreeWayStatusMatched || report.Warnings != nil {
		t.Fatalf("CAD stated: %+v, %v", report.Lines, err)
	}
	if report, err = match("USD"); err != nil || report.Lines[0].Invoices[0].Currency != "USD" || report.Lines[0].Status != schemas.ThreeWayStatusPriceVariance {
		t.Fatalf("USD stated: %+v, %v", report.Lines, err)
	}
	var rowErr *parser.RowError
	if _, err = match("EUR"); !errors.As(err, &rowErr) || rowErr.Column != "unit_price" || rowErr.Value != "$10.00" {
		t.Fatalf("EUR stated: err = %v", err)
	}
}

func TestMatchAmountCodeSettlesTheSymbol(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "po,line,qty,unit_price,currency\nP1,1,1,10,CAD\n",
		"gr.csv":  "po,line,qty\nP1,1,1\n",
		"inv.csv": "po,line,qty,unit_price,amount\nP1,1,1,$10.00,CAD 10.00\n",
	})
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil || report.Lines[0].Invoices[0].Currency != "CAD" || report.Lines[0].Status != schemas.ThreeWayStatusMatched {
		t.Fatalf("lines = %+v, err = %v", report.Lines, err)
	}
}

func TestMatchErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		opts  Options
		check func(error) bool
		want  string
	}{
		{
			name: "duplicate PO line",
			files: map[string]string{
				"po.csv": "po,line,qty,unit_price\nP1,1,1,5\nP1,1,2,5\n", "gr.csv": "po,line,qty\n", "inv.csv": "po,line,qty,unit_price\n",
			},
			check: func(err error) bool { var e *InputError; return errors.As(err, &e) && len(e.Rows) == 2 },
			want:  `purchase order "P1" line "1" appears twice (rows 2 and 3)`,
		},
		{
			name: "no line or item",
			files: map[string]string{
				"po.csv": "po,qty,unit_price\nP1,1,5\n", "gr.csv": "po,qty\n", "inv.csv": "po,qty,unit_price\n",
			},
			want: "needs a line number column",
		},
		{
			name: "missing configured column",
			files: map[string]string{
				"po.csv": "po,line,qty,unit_price\n", "gr.csv": "po,line,qty\n", "inv.csv": "po,line,qty,unit_price\n",
			},
			opts:  Options{},
			check: func(err error) bool { var e *ColumnError; return errors.As(err, &e) && e.Field == fieldPONumber },
			want:  `no po number column found for goods_receipts`,
		},
		{
			name: "bad quantity",
			files: map[string]string{
				"po.csv": "po,line,qty,unit_price\nP1,1,ten,5\n", "gr.csv": "po,line,qty\n", "inv.csv": "po,line,qty,unit_price\n",
			},
			check: func(err error) bool {
				var e *parser.RowError
				return errors.As(err, &e) && e.Row == 2 && e.Column == "qty"
			},
			want: `quantity column "qty"`,
		},
		{
			name: "match_on line without line in receipts",
			files: map[string]string{
				"po.csv": "po,line,sku,qty,unit_price\n", "gr.csv": "po,sku,qty\n", "inv.csv": "po,line,sku,qty,unit_price\n",
			},
			opts: Options{MatchOn: config.ThreeWayMatchOnLine},
			want: "no line column found for goods_receipts",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			if tc.name == "missing configured column" {
				files = map[string]string{"po.csv": files["po.csv"], "gr.csv": "purchase,line,qty\n", "inv.csv": files["inv.csv"]}
			}
			_, err := Match(context.Background(), writeFiles(t, files), tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.check != nil && !tc.check(err) {
				t.Fatalf("err %T does not carry the expected detail: %v", err, err)
			}
		})
	}
}

func TestConfiguredColumnsWin(t *testing.T) {
	inputs := writeFiles(t, map[string]string{
		"po.csv":  "order,ln,ordered,cost,price\nP1,1,2,5,999\n",
		"gr.csv":  "order,ln,got\nP1,1,2\n",
		"inv.csv": "order,ln,billed,cost\nP1,1,2,5\n",
	})
	inputs.PurchaseOrders.Parser = config.ThreeWayParserCfg{POCol: "order", LineCol: "ln", QuantityCol: "ordered", UnitPriceCol: "cost"}
	inputs.GoodsReceipts.Parser = config.ThreeWayParserCfg{POCol: "order", LineCol: "ln", QuantityCol: "got"}
	inputs.Invoices.Parser = config.ThreeWayParserCfg{POCol: "order", LineCol: "ln", QuantityCol: "billed", UnitPriceCol: "cost"}
	report, err := Match(context.Background(), inputs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Lines[0].Status != schemas.ThreeWayStatusMatched || len(report.Documents.PurchaseOrders.Detected) != 0 {
		t.Fatalf("report = %+v", report)
	}
	inputs.PurchaseOrders.Parser.UnitPriceCol = "missing"
	if _, err := Match(context.Background(), inputs, Options{}); err == nil || !strings.Contains(err.Error(), `"missing" (three_way.purchase_orders.parser.unit_price_col) is not in the file`) {
		t.Fatalf("err = %v", err)
	}
}

func TestFormatRat(t *testing.T) {
	for in, want := range map[string]string{"0": "0", "12.5": "12.5", "-0.1": "-0.1", "1/3": "0.333333", "2/3": "0.666667", "-1/2000000": "-0.000001", "1/4000000": "0", "-1/4000000": "0", "-1/1000000": "-0.000001"} {
		r, _ := new(big.Rat).SetString(in)
		if got := formatDecimal(r); got != want {
			t.Errorf("formatDecimal(%s) = %q, want %q", in, got, want)
		}
	}
}
