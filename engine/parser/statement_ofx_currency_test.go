package parser

import (
	"testing"

	"github.com/reconifyhq/reconify/config"
)

// OFX 2.0.2, section 5.2: <CURRENCY> means the amounts were not converted to
// the statement currency (CURDEF); <ORIGCURRENCY> means they already were.
const (
	ofxOriginalUSD = "<ORIGCURRENCY><CURRATE>0.92<CURSYM>USD</ORIGCURRENCY>" //nolint:misspell // CURRATE is the OFX exchange-rate element
	ofxInUSD       = "<CURRENCY><CURRATE>0.92<CURSYM>USD</CURRENCY>"         //nolint:misspell // CURRATE is the OFX exchange-rate element
)

func ofxPayment(id, currency string) string {
	return "<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261102<TRNAMT>-92.00<FITID>" + id +
		"<NAME>Example Supplier" + currency + "</STMTTRN>"
}

func ofxBankSGML(payments string) string {
	return "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n" +
		"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>EUR<BANKACCTFROM><ACCTID>0001</BANKACCTFROM>" +
		"<BANKTRANLIST>" + payments + "</BANKTRANLIST>" +
		"<LEDGERBAL><BALAMT>500.00<DTASOF>20261130</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}

func TestOFXCurrencyOfAPayment(t *testing.T) {
	xmlOriginal := `<?xml version="1.0" encoding="UTF-8"?><?OFX OFXHEADER="200" VERSION="220"?>` +
		"<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>EUR</CURDEF>" +
		"<CCACCTFROM><ACCTID>4111</ACCTID></CCACCTFROM><BANKTRANLIST><STMTTRN>" +
		"<TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20261102</DTPOSTED><TRNAMT>-92.00</TRNAMT><FITID>A</FITID>" +
		"<ORIGCURRENCY><CURRATE>0.92</CURRATE><CURSYM>USD</CURSYM></ORIGCURRENCY>" + //nolint:misspell // CURRATE is the OFX exchange-rate element
		"</STMTTRN></BANKTRANLIST></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>"

	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"converted amount keeps the statement currency", ofxBankSGML(ofxPayment("A", ofxOriginalUSD)), []string{"EUR"}},
		{"converted amount in OFX 2 and on a card", xmlOriginal, []string{"EUR"}},
		{"unconverted amount takes its own currency", ofxBankSGML(ofxPayment("A", ofxInUSD)), []string{"USD"}},
		{"neither takes the statement currency", ofxBankSGML(ofxPayment("A", "")), []string{"EUR"}},
		{
			"one payment's currency stays its own",
			ofxBankSGML(ofxPayment("A", ofxInUSD) + ofxPayment("B", ofxOriginalUSD) + ofxPayment("C", "")),
			[]string{"USD", "EUR", "EUR"},
		},
		{
			"CURRENCY decides when a file has both",
			ofxBankSGML(ofxPayment("A", ofxInUSD+"<ORIGCURRENCY><CURSYM>GBP</ORIGCURRENCY>") +
				ofxPayment("B", "<ORIGCURRENCY><CURSYM>GBP</ORIGCURRENCY>"+ofxInUSD)),
			[]string{"USD", "USD"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := rawStatementRows(t, writeStatement(t, "statement.ofx", tc.content), config.ParserCfg{})
			if len(rows) != len(tc.want) {
				t.Fatalf("rows = %d, want %d", len(rows), len(tc.want))
			}
			for i, want := range tc.want {
				if rows[i]["currency"] != want || rows[i]["amount"] != "-92.00" {
					t.Errorf("row %d = %s %s, want -92.00 %s", i, rows[i]["amount"], rows[i]["currency"], want)
				}
			}
		})
	}
}
