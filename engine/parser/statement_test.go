//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

const statementDir = "testdata/statements"

// rawStatementRows returns the canonical rows of a statement file.
func rawStatementRows(t *testing.T, path string, cfg config.ParserCfg) []map[string]string {
	t.Helper()
	var rows []map[string]string
	headers, _, err := RawRowsEach(context.Background(), path, cfg, 0, func(row map[string]string, _ int) error {
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(headers, ",") != strings.Join(config.StatementFields, ",") {
		t.Fatalf("headers = %v, want the statement fields", headers)
	}
	return rows
}

func writeStatement(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// parseStatement parses a statement file with input stats collected, and
// returns the transactions and the count recorded for the read.
func parseStatement(t *testing.T, path string, cfg config.ParserCfg) ([]Transaction, InputCount, error) {
	t.Helper()
	stats := NewInputStats()
	ctx := WithInputStats(context.Background(), stats)
	var txns []Transaction
	err := ParseEach(ctx, "bank", path, cfg, func(tx Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	})
	count, _ := stats.Lookup("bank", path)
	return txns, count, err
}

func requireStatementError(t *testing.T, err error, reason string) *StatementError {
	t.Helper()
	var stmtErr *StatementError
	if !errors.As(err, &stmtErr) {
		t.Fatalf("err = %v (%T), want *StatementError %s", err, err, reason)
	}
	if stmtErr.Reason != reason {
		t.Fatalf("reason = %q (%v), want %q", stmtErr.Reason, stmtErr, reason)
	}
	return stmtErr
}

func TestResolveParserTypeStatements(t *testing.T) {
	for path, want := range map[string]string{
		"a.ofx": "ofx", "a.QFX": "ofx", "a.sta": "mt940", "a.mt940": "mt940", "a.940": "mt940",
		filepath.Join(statementDir, "camt053_v08.xml"): "camt053",
	} {
		got, err := ResolveParserType(path, config.ParserCfg{})
		if err != nil || got != want {
			t.Errorf("ResolveParserType(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
	prefixed := writeStatement(t, "prefixed.xml", `<?xml version="1.0"?><c:Document xmlns:c="urn:iso:std:iso:20022:tech:xsd:camt.053.001.13"/>`)
	if got, err := ResolveParserType(prefixed, config.ParserCfg{}); err != nil || got != "camt053" {
		t.Errorf("prefixed camt.053 root = %q, %v; want camt053", got, err)
	}
	pain := writeStatement(t, "pain.xml", `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:pain.001.001.09"/>`)
	if _, err := ResolveParserType(pain, config.ParserCfg{}); err == nil || !strings.Contains(err.Error(), "pain.001") {
		t.Errorf("pain.001 err = %v, want an error naming its namespace", err)
	}
	for _, typ := range []string{"ofx", "camt053", "mt940"} {
		if got, err := ResolveParserType("any.txt", config.ParserCfg{Type: typ}); err != nil || got != typ {
			t.Errorf("explicit %s = %q, %v", typ, got, err)
		}
	}
}

func TestStatementFieldsPerFormat(t *testing.T) {
	ofx := rawStatementRows(t, filepath.Join(statementDir, "statement.ofx"), config.ParserCfg{})
	if len(ofx) != 5 {
		t.Fatalf("ofx rows = %d, want 5", len(ofx))
	}
	wantOFX := map[string]string{
		"date": "2026-11-02", "amount": "1500.00", "currency": "EUR", "reference": "INV-1001", "fitid": "INV-1001",
		"counterparty": "ACME GmbH", "description": "Invoice 1001", "type": "CREDIT", "account": "DE89370400440532013000",
	}
	for k, v := range wantOFX {
		if ofx[0][k] != v {
			t.Errorf("ofx row 1 %s = %q, want %q", k, ofx[0][k], v)
		}
	}
	if ofx[3]["counterparty"] != "Beta & Co Ltd" {
		t.Errorf("ofx bare ampersand: counterparty = %q", ofx[3]["counterparty"])
	}

	v2 := rawStatementRows(t, filepath.Join(statementDir, "statement_v2.ofx"), config.ParserCfg{})
	if v2[1]["counterparty"] != "Office Supplies AG" || v2[3]["counterparty"] != "Beta & Co Ltd" || v2[2]["description"] != "" {
		t.Errorf("ofx 2.x PAYEE/NAME, &amp;, or empty MEMO: %v / %v / %v", v2[1], v2[3], v2[2])
	}

	camt := rawStatementRows(t, filepath.Join(statementDir, "camt053_v08.xml"), config.ParserCfg{Type: "camt053"})
	wantCAMT := map[string]string{
		"date": "2026-11-02", "value_date": "2026-11-02", "amount": "-250.00", "currency": "EUR", "reference": "PO-2002",
		"end_to_end_id": "PO-2002", "entry_reference": "BANK-0002", "counterparty": "Office Supplies AG",
		"counterparty_account": "DE02120300000000202051", "description": "PO 2002", "type": "PMNT/ICDT/ESCT",
		"status": "BOOK", "reversal": "false", "account": "DE89370400440532013000", "statement_id": "STMT-2026-11-05", "batch_entry": "2",
	}
	for k, v := range wantCAMT {
		if camt[1][k] != v {
			t.Errorf("camt row 2 %s = %q, want %q", k, camt[1][k], v)
		}
	}
	// NOTPROVIDED is no end-to-end ID: the reference falls back to the bank's.
	if camt[4]["end_to_end_id"] != "" || camt[4]["reference"] != "FEE-5005" {
		t.Errorf("camt NOTPROVIDED: %v", camt[4])
	}

	mt := rawStatementRows(t, filepath.Join(statementDir, "statement.sta"), config.ParserCfg{})
	wantMT := map[string]string{
		"date": "2026-11-02", "value_date": "2026-11-02", "amount": "1500.00", "currency": "EUR", "reference": "INV-1001",
		"customer_reference": "INV-1001", "bank_reference": "BANK-0001", "counterparty": "ACME GmbH",
		"counterparty_account": "DE44500105175407324931", "description": "Invoice 1001", "type": "NTRF",
		"account": "DE89370400440532013000", "statement_id": "00105/001", "reversal": "false",
	}
	for k, v := range wantMT {
		if mt[0][k] != v {
			t.Errorf("mt940 row 1 %s = %q, want %q", k, mt[0][k], v)
		}
	}
	if mt[1]["counterparty"] != "Office Supplies AG" || mt[1]["description"] != "PO 2002" {
		t.Errorf("mt940 /NAME/ /REMI/: %v", mt[1])
	}
	if mt[2]["statement_id"] != "00105/002" || mt[4]["bank_reference"] != "" || mt[4]["reference"] != "FEE-5005" {
		t.Errorf("mt940 second page: %v / %v", mt[2], mt[4])
	}
}

func TestStatementLocationIsEntryAndLine(t *testing.T) {
	txns, _, err := parseStatement(t, filepath.Join(statementDir, "statement.sta"), config.ParserCfg{})
	if err != nil {
		t.Fatal(err)
	}
	if got := txns[2].Location; got.Row != 3 || got.Line != 17 {
		t.Fatalf("location = %+v, want row 3 (third entry) on line 17", got)
	}
	if txns[2].ID != "bank-3" {
		t.Fatalf("ID = %q, want bank-3", txns[2].ID)
	}
}

const camtHead = `<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrStmt><GrpHdr><MsgId>M</MsgId></GrpHdr>`

func camtStmt(account, body string) string {
	return `<Stmt><Id>S-` + account + `</Id><Acct><Id><IBAN>` + account + `</IBAN></Id></Acct>` + body + `</Stmt>`
}

func camtBal(code, amount, indicator, date string) string {
	return `<Bal><Tp><CdOrPrtry><Cd>` + code + `</Cd></CdOrPrtry></Tp><Amt Ccy="EUR">` + amount + `</Amt><CdtDbtInd>` + indicator + `</CdtDbtInd><Dt><Dt>` + date + `</Dt></Dt></Bal>`
}

const camtBatch = `<Ntry><Amt Ccy="EUR">300.00</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
<BookgDt><Dt>2026-11-03</Dt></BookgDt><AcctSvcrRef>BATCH-1</AcctSvcrRef>
<NtryDtls>
<TxDtls><Refs><EndToEndId>PAY-1</EndToEndId></Refs><Amt Ccy="EUR">100.00</Amt><CdtDbtInd>DBIT</CdtDbtInd><RltdPties><Cdtr><Pty><Nm>Alice</Nm></Pty></Cdtr></RltdPties></TxDtls>
<TxDtls><Refs><EndToEndId>PAY-2</EndToEndId></Refs><AmtDtls><TxAmt><Amt Ccy="EUR">%s</Amt></TxAmt></AmtDtls><RltdPties><Cdtr><Nm>Bob</Nm></Cdtr></RltdPties></TxDtls>
</NtryDtls></Ntry>`

func TestCAMTSplitBatches(t *testing.T) {
	doc := func(second string) string {
		return camtHead + camtStmt("DE01", strings.Replace(camtBatch, "%s", second, 1)) + `</BkToCstmrStmt></Document>`
	}
	path := writeStatement(t, "batch.xml", doc("200.00"))

	whole, _, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
	if err != nil {
		t.Fatal(err)
	}
	if len(whole) != 1 || whole[0].Amount != -30000 || whole[0].Reference != "BATCH-1" || whole[0].Name != "" {
		t.Fatalf("default = %+v, want one -300.00 row referenced by the bank (no single counterparty)", whole)
	}

	split := config.ParserCfg{Type: "camt053", Statement: &config.StatementCfg{SplitBatches: true}}
	rows, count, err := parseStatement(t, path, split)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Amount != -10000 || rows[1].Amount != -20000 ||
		rows[0].Reference != "PAY-1" || rows[1].Reference != "PAY-2" || rows[0].Name != "Alice" || rows[1].Name != "Bob" {
		t.Fatalf("split = %+v", rows)
	}
	if rows[0].Raw["batch_entry"] != "1" || rows[1].Raw["batch_entry"] != "1" || rows[1].Location.Row != 2 {
		t.Fatalf("split rows must share batch_entry and have their own row: %+v", rows)
	}
	if count.Balance.Movement != -30000 {
		t.Fatalf("movement = %d, want -30000", count.Balance.Movement)
	}

	// Details that do not add up to the entry fail the entry as a row error,
	// which on_row_error decides.
	bad := writeStatement(t, "bad.xml", doc("150.00"))
	_, _, err = parseStatement(t, bad, split)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || rowErr.Column != "TxDtls/Amt" || !strings.Contains(rowErr.Reason, "sum to -250.00") {
		t.Fatalf("err = %v, want a TxDtls/Amt row error naming the sum", err)
	}
	skip := split
	skip.OnRowError = config.RowErrorSkip
	rows, count, err = parseStatement(t, bad, skip)
	if err != nil || len(rows) != 0 || count.RowsSkipped != 1 {
		t.Fatalf("skip: rows=%d count=%+v err=%v", len(rows), count, err)
	}
}

func TestCAMTPendingReversalsAndStatusFilter(t *testing.T) {
	entry := func(amount, indicator, status, reversal string) string {
		return `<Ntry><Amt Ccy="EUR">` + amount + `</Amt><CdtDbtInd>` + indicator + `</CdtDbtInd>` + reversal +
			`<Sts><Cd>` + status + `</Cd></Sts><BookgDt><Dt>2026-11-02</Dt></BookgDt><ValDt><Dt>2026-11-02</Dt></ValDt></Ntry>`
	}
	body := camtBal("OPBD", "100.00", "CRDT", "2026-11-01") + camtBal("CLBD", "130.00", "CRDT", "2026-11-02") +
		entry("50.00", "CRDT", "BOOK", "") +
		entry("20.00", "DBIT", "BOOK", "<RvslInd>true</RvslInd>") +
		entry("999.00", "CRDT", "PDNG", "")
	path := writeStatement(t, "pending.xml", camtHead+camtStmt("DE01", body)+`</BkToCstmrStmt></Document>`)

	rows := rawStatementRows(t, path, config.ParserCfg{Type: "camt053"})
	if rows[1]["reversal"] != "true" || rows[1]["amount"] != "-20.00" || rows[2]["status"] != "PDNG" {
		t.Fatalf("rows = %v", rows)
	}

	// Every entry is kept by default, so the pending one breaks the booked
	// balance check; filtering on status keeps booked entries only.
	_, count, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
	if err != nil {
		t.Fatal(err)
	}
	if s := count.Balance.BalanceSummary("bank", nil); s.Status != BalanceDiff || *s.DifferenceMinor != -99900 {
		t.Fatalf("all entries: %+v, want the pending entry as the difference", s)
	}
	booked := config.ParserCfg{Type: "camt053", Filter: []config.RowFilterCfg{{Column: "status", Equals: new("BOOK")}}}
	_, count, err = parseStatement(t, path, booked)
	if err != nil {
		t.Fatal(err)
	}
	if s := count.Balance.BalanceSummary("bank", nil); s.Status != BalanceMatch || count.RowsFiltered != 1 {
		t.Fatalf("booked only: %+v (filtered %d), want a match", s, count.RowsFiltered)
	}
}

func TestStatementBalances(t *testing.T) {
	t.Run("previous closing stands in for opening", func(t *testing.T) {
		body := camtBal("PRCD", "10.00", "DBIT", "2026-10-31") + camtBal("CLBD", "0.00", "CRDT", "2026-11-01") +
			`<Ntry><Amt Ccy="EUR">10.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts>BOOK</Sts><BookgDt><Dt>2026-11-01</Dt></BookgDt></Ntry>`
		path := writeStatement(t, "prcd.xml", camtHead+camtStmt("DE01", body)+`</BkToCstmrStmt></Document>`)
		_, count, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
		if err != nil {
			t.Fatal(err)
		}
		s := count.Balance.BalanceSummary("bank", nil)
		if s.Status != BalanceMatch || *s.OpeningMinor != -1000 || s.OpeningFrom != BalanceFromStatement {
			t.Fatalf("summary = %+v, want a debit PRCD opening of -1000 that matches", s)
		}
		// Configured balances win over the file's.
		s = count.Balance.BalanceSummary("bank", &config.BalanceCfg{OpeningMinor: new(int64(0))})
		if s.OpeningFrom != BalanceFromConfig || s.ClosingFrom != BalanceFromStatement || s.Status != BalanceDiff {
			t.Fatalf("summary = %+v, want the configured opening and the statement closing", s)
		}
	})
	t.Run("several statements of one account span the period", func(t *testing.T) {
		day := func(open, close, date, amount string) string {
			return camtStmt("DE01", camtBal("OPBD", open, "CRDT", date)+camtBal("CLBD", close, "CRDT", date)+
				`<Ntry><Amt Ccy="EUR">`+amount+`</Amt><CdtDbtInd>CRDT</CdtDbtInd><BookgDt><Dt>`+date+`</Dt></BookgDt></Ntry>`)
		}
		// Listed newest first: the earliest opening and latest closing win.
		path := writeStatement(t, "days.xml", camtHead+day("15.00", "20.00", "2026-11-02", "5.00")+day("10.00", "15.00", "2026-11-01", "5.00")+`</BkToCstmrStmt></Document>`)
		_, count, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
		if err != nil {
			t.Fatal(err)
		}
		if s := count.Balance.BalanceSummary("bank", nil); s.Status != BalanceMatch || *s.OpeningMinor != 1000 || *s.ClosingMinor != 2000 {
			t.Fatalf("summary = %+v, want 10.00 to 20.00", s)
		}
	})
	t.Run("several accounts cannot be added up", func(t *testing.T) {
		path := writeStatement(t, "accounts.xml", camtHead+
			camtStmt("DE01", camtBal("OPBD", "1.00", "CRDT", "2026-11-01")+camtBal("CLBD", "1.00", "CRDT", "2026-11-01"))+
			camtStmt("DE02", camtBal("OPBD", "2.00", "CRDT", "2026-11-01")+camtBal("CLBD", "2.00", "CRDT", "2026-11-01"))+
			`</BkToCstmrStmt></Document>`)
		_, count, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
		if err != nil {
			t.Fatal(err)
		}
		s := count.Balance.BalanceSummary("bank", nil)
		if s.Status != BalanceUnchecked || s.Reason != BalanceReasonMultipleAccounts || s.OpeningMinor != nil {
			t.Fatalf("summary = %+v, want unchecked multiple_accounts", s)
		}
	})
}

func TestOFXCreditCardCharsetAndEntities(t *testing.T) {
	content := "OFXHEADER:100\nDATA:OFXSGML\nCHARSET:1252\n\n" +
		"<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>4111</CCACCTFROM>" +
		"<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261102093000.000[-5:EST]<TRNAMT>-12,50<FITID>F1" +
		"<NAME>Caf\xe9 &amp; Bar &#38; AT&T<MEMO>x<CURRENCY><CURRATE>1.1<CURSYM>EUR</CURRENCY><CHECKNUM>77</STMTTRN>" + //nolint:misspell // CURRATE is the OFX exchange-rate element
		"</BANKTRANLIST><LEDGERBAL><BALAMT>-12.50<DTASOF>20261102</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>"
	path := writeStatement(t, "cc.qfx", content)
	rows := rawStatementRows(t, path, config.ParserCfg{})
	want := map[string]string{
		"date": "2026-11-02", "amount": "-12.50", "counterparty": "Café & Bar & AT&T", "currency": "EUR",
		"account": "4111", "check_number": "77", "description": "x",
	}
	for k, v := range want {
		if rows[0][k] != v {
			t.Errorf("%s = %q, want %q", k, rows[0][k], v)
		}
	}
	_, count, err := parseStatement(t, path, config.ParserCfg{})
	if err != nil {
		t.Fatal(err)
	}
	if count.Balance.StatementClosing == nil || *count.Balance.StatementClosing != -1250 {
		t.Fatalf("closing = %v, want -1250", count.Balance.StatementClosing)
	}
}

func TestMT940MarksAndEntryDates(t *testing.T) {
	content := ":20:REF\n:25:ACC\n:60F:D261231EUR10,00\n" +
		":61:2601021231D1,00NMSCNONREF//B1\nsupplementary\n" + // entry date in the previous year
		":61:260102RC2,00NTRFC2\n" + // reversal of a credit: money out
		":61:260102RD3,00NTRFC3\n" + // reversal of a debit: money in
		":62F:D260102EUR10,00\n-\n"
	path := writeStatement(t, "marks.sta", content)
	rows := rawStatementRows(t, path, config.ParserCfg{})
	if rows[0]["date"] != "2025-12-31" || rows[0]["value_date"] != "2026-01-02" || rows[0]["reference"] != "B1" || rows[0]["description"] != "supplementary" {
		t.Errorf("row 1 = %v", rows[0])
	}
	if rows[1]["amount"] != "-2.00" || rows[1]["reversal"] != "true" || rows[2]["amount"] != "3.00" {
		t.Errorf("reversal signs: %v / %v", rows[1], rows[2])
	}
	_, count, err := parseStatement(t, path, config.ParserCfg{})
	if err != nil {
		t.Fatal(err)
	}
	if s := count.Balance.BalanceSummary("bank", nil); s.Status != BalanceMatch || *s.OpeningMinor != -1000 {
		t.Fatalf("summary = %+v, want a debit opening of -10.00 that matches", s)
	}
}

func TestStatementColumnOverrides(t *testing.T) {
	cfg := config.ParserCfg{Type: "camt053", DateCol: "value_date", RefCol: "entry_reference", NameCol: "description", Multiplier: 1000}
	txns, _, err := parseStatement(t, filepath.Join(statementDir, "camt053_v08.xml"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if txns[1].Reference != "BANK-0002" || txns[1].Name != "PO 2002" || txns[1].Amount != -250000 {
		t.Fatalf("tx = %+v, want entry_reference, description, and a 1000 multiplier", txns[1])
	}
}

func TestStatementBalancePrecision(t *testing.T) {
	entry := `<Ntry><Amt Ccy="EUR">5.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><BookgDt><Dt>2026-11-01</Dt></BookgDt></Ntry>`
	camt := func(opening, closing string) string {
		return writeStatement(t, "b.xml", camtHead+camtStmt("DE01",
			camtBal("OPBD", opening, "DBIT", "2026-11-01")+camtBal("CLBD", closing, "CRDT", "2026-11-01")+entry)+`</BkToCstmrStmt></Document>`)
	}
	cfg := config.ParserCfg{Type: "camt053"}
	balance := func(path string, cfg config.ParserCfg) BalanceSummary {
		t.Helper()
		_, count, err := parseStatement(t, path, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return count.Balance.BalanceSummary("bank", cfg.Balance)
	}

	// -1.005 + 5.00 is 3.995, which rounds to 4.00 and not to 3.99.
	path := camt("1.005", "3.9950")
	s := balance(path, cfg)
	if *s.OpeningMinor != -101 || s.OpeningRoundedFrom != "-1.005" || *s.ClosingMinor != 400 || s.ClosingRoundedFrom != "3.9950" {
		t.Fatalf("rounded = %+v", s)
	}
	if msg := RoundedBalanceMessage(s); !strings.Contains(msg, `opening "-1.005" to -101; closing "3.9950" to 400`) {
		t.Fatalf("message = %q", msg)
	}
	// Trailing zeros lose nothing.
	if s := balance(camt("1.0000", "4.0"), cfg); s.OpeningRoundedFrom != "" || s.ClosingRoundedFrom != "" || RoundedBalanceMessage(s) != "" {
		t.Fatalf("exact = %+v", s)
	}

	path = camt("1.00", "4.001")
	fail := cfg
	fail.OnExtraPrecision = config.ExtraPrecisionFail
	// The balance is not a row, so skipping rows does not excuse it.
	fail.OnRowError = config.RowErrorSkip
	_, _, err := parseStatement(t, path, fail)
	if stmtErr := requireStatementError(t, err, StatementReasonExtraPrecision); !strings.Contains(stmtErr.Detail, "4.001") || stmtErr.Line == 0 {
		t.Fatalf("err = %+v", stmtErr)
	}
	// A balance the config overrides is not used, so it is not checked.
	fail.Balance = &config.BalanceCfg{ClosingMinor: new(int64(400))}
	if s := balance(path, fail); s.Status != BalanceMatch || s.ClosingFrom != BalanceFromConfig || s.ClosingRoundedFrom != "" {
		t.Fatalf("overridden = %+v", s)
	}

	t.Run("mt940 and ofx", func(t *testing.T) {
		for name, content := range map[string]string{
			"b.sta": ":20:X\n:25:1\n:28C:1/1\n:60F:C261101EUR1,005\n:61:2611011101C5,00NTRFA\n:62F:C261101EUR6,01\n-\n",
			"b.ofx": "OFXHEADER:100\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>EUR<BANKACCTFROM><ACCTID>1</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261101<TRNAMT>5.00<FITID>A</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>6.005<DTASOF>20261101</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
		} {
			s := balance(writeStatement(t, name, content), config.ParserCfg{})
			if s.OpeningRoundedFrom == "" && s.ClosingRoundedFrom == "" {
				t.Errorf("%s: no rounded balance in %+v", name, s)
			}
			_, _, err := parseStatement(t, writeStatement(t, name, content), config.ParserCfg{OnExtraPrecision: config.ExtraPrecisionFail})
			requireStatementError(t, err, StatementReasonExtraPrecision)
		}
	})
}

// TestCAMTSplitBatchesCompareExactAmounts checks that rounding each detail
// cannot hide that the details do not add up to the entry.
func TestCAMTSplitBatchesCompareExactAmounts(t *testing.T) {
	split := config.ParserCfg{Type: "camt053", Statement: &config.StatementCfg{SplitBatches: true}}
	path := writeStatement(t, "batch.xml", camtHead+camtStmt("DE01", strings.Replace(camtBatch, "%s", "200.004", 1))+`</BkToCstmrStmt></Document>`)
	_, _, err := parseStatement(t, path, split)
	var rowErr *RowError
	if !errors.As(err, &rowErr) || !strings.Contains(rowErr.Reason, "sum to -300.004 before rounding, not the entry amount -300.00") {
		t.Fatalf("err = %v", err)
	}
}
