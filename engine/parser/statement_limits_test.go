package parser

import (
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"golang.org/x/text/encoding/unicode"
)

const camtTestEntry = `<Ntry><Amt Ccy="EUR">1.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><BookgDt><Dt>2026-11-02</Dt></BookgDt></Ntry>`

func camtDoc(entries int) string {
	return camtHead + camtStmt("DE01", strings.Repeat(camtTestEntry, entries)) + `</BkToCstmrStmt></Document>`
}

// TestStatementHostileXML covers the attacks an XML parser must refuse:
// entity expansion (billion laughs), external entities (XXE), and nesting
// deep enough to exhaust a recursive decoder. Each is a *StatementError,
// which the CLI reports as INPUT_STATEMENT_INVALID.
func TestStatementHostileXML(t *testing.T) {
	laughs := `<?xml version="1.0"?>
<!DOCTYPE lolz [
 <!ENTITY lol "lol">
 <!ENTITY lol1 "&lol;&lol;&lol;&lol;&lol;&lol;&lol;&lol;&lol;&lol;">
 <!ENTITY lol2 "&lol1;&lol1;&lol1;&lol1;&lol1;&lol1;&lol1;&lol1;&lol1;&lol1;">
 <!ENTITY lol3 "&lol2;&lol2;&lol2;&lol2;&lol2;&lol2;&lol2;&lol2;&lol2;&lol2;">
]>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrStmt><Stmt><Ntry><AddtlNtryInf>&lol3;</AddtlNtryInf></Ntry></Stmt></BkToCstmrStmt></Document>`
	xxe := `<?xml version="1.0"?><!DOCTYPE Document [<!ENTITY xxe SYSTEM "file:///etc/passwd">]>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrStmt><Stmt><Ntry><AddtlNtryInf>&xxe;</AddtlNtryInf></Ntry></Stmt></BkToCstmrStmt></Document>`
	undeclared := camtHead + camtStmt("DE01", `<Ntry><AddtlNtryInf>&undeclared;</AddtlNtryInf></Ntry>`) + `</BkToCstmrStmt></Document>`
	deep := camtHead + strings.Repeat("<X>", 10000) + strings.Repeat("</X>", 10000) + `</BkToCstmrStmt></Document>`
	ofxDoctype := "<?xml version=\"1.0\"?>\n<!DOCTYPE OFX [<!ENTITY xxe SYSTEM \"file:///etc/passwd\">]>\n<OFX><NAME>&xxe;</NAME></OFX>"
	ofxDeep := "<OFX>" + strings.Repeat("<AGG>", 1000) + "<NAME>x" + strings.Repeat("</AGG>", 1000) + "</OFX>"

	for _, tc := range []struct {
		name, file, content, parserType, reason string
		line                                    int
	}{
		{"billion laughs", "laughs.xml", laughs, "camt053", StatementReasonDoctypeForbidden, 2},
		{"external entity", "xxe.xml", xxe, "camt053", StatementReasonDoctypeForbidden, 1},
		{"undeclared entity", "undeclared.xml", undeclared, "camt053", StatementReasonMalformed, 0},
		{"deep nesting", "deep.xml", deep, "camt053", StatementReasonDepthExceeded, 0},
		{"ofx doctype", "xxe.ofx", ofxDoctype, "ofx", StatementReasonDoctypeForbidden, 2},
		{"ofx deep nesting", "deep.ofx", ofxDeep, "ofx", StatementReasonDepthExceeded, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeStatement(t, tc.file, tc.content)
			var parseErr error
			allocated := allocatedDuring(func() {
				_, parseErr = parseWithLimits(path, config.ParserCfg{Type: tc.parserType}, InputLimits{})
			})
			stmtErr := requireStatementError(t, parseErr, tc.reason)
			if tc.line > 0 && stmtErr.Line != tc.line {
				t.Errorf("line = %d, want %d", stmtErr.Line, tc.line)
			}
			if stmtErr.Format != tc.parserType || stmtErr.File != path {
				t.Errorf("error = %+v", stmtErr)
			}
			if allocated > 8<<20 {
				t.Errorf("allocated %d bytes refusing the file", allocated)
			}
			// Profiling (inspect, config infer) refuses it the same way.
			_, _, rawErr := RawRowsEach(t.Context(), path, config.ParserCfg{Type: tc.parserType}, 10, func(map[string]string, int) error { return nil })
			requireStatementError(t, rawErr, tc.reason)
		})
	}
}

func TestStatementMalformedAndForeignFiles(t *testing.T) {
	for _, tc := range []struct {
		name, file, content, parserType, reason string
	}{
		{"truncated xml", "trunc.xml", camtHead + `<Stmt><Ntry><Amt`, "camt053", StatementReasonMalformed},
		{"truncated after root", "trunc2.xml", camtHead + camtStmt("DE01", camtTestEntry), "camt053", StatementReasonMalformed},
		{"empty file", "empty.xml", "", "camt053", StatementReasonMalformed},
		{"payment file", "pain.xml", `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:pain.001.001.09"><CstmrCdtTrfInitn/></Document>`, "camt053", StatementReasonUnsupportedDocument},
		{"account report", "camt052.xml", `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrAcctRpt/></Document>`, "camt053", StatementReasonUnsupportedDocument},
		{"unknown charset", "ebcdic.xml", `<?xml version="1.0" encoding="EBCDIC-US"?><Document/>`, "camt053", StatementReasonCharsetUnsupported},
		{"csv read as ofx", "a.ofx", "date,amount\n2026-01-01,1\n", "ofx", StatementReasonUnsupportedDocument},
		{"unterminated ofx tag", "b.ofx", "<OFX><STMTTRN><TRNAMT", "ofx", StatementReasonMalformed},
		{"unclosed ofx", "c.ofx", "<OFX><BANKMSGSRSV1>", "ofx", StatementReasonMalformed},
		{"csv read as mt940", "a.sta", "date,amount\n2026-01-01,1\n", "mt940", StatementReasonUnsupportedDocument},
		{"bad mt940 balance", "b.sta", ":20:X\n:60F:C26AB01EUR1,00\n", "mt940", StatementReasonMalformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeStatement(t, tc.file, tc.content)
			_, err := parseWithLimits(path, config.ParserCfg{Type: tc.parserType}, InputLimits{})
			requireStatementError(t, err, tc.reason)
		})
	}
}

func TestStatementWindows1252XML(t *testing.T) {
	doc := `<?xml version="1.0" encoding="windows-1252"?>` + camtHead[len(`<?xml version="1.0" encoding="UTF-8"?>`):] +
		camtStmt("DE01", `<Ntry><Amt Ccy="EUR">1.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><BookgDt><Dt>2026-11-02</Dt></BookgDt><AddtlNtryInf>Caf`+"\xe9"+`</AddtlNtryInf></Ntry>`) +
		`</BkToCstmrStmt></Document>`
	rows := rawStatementRows(t, writeStatement(t, "w.xml", doc), config.ParserCfg{Type: "camt053"})
	if rows[0]["description"] != "Café" {
		t.Fatalf("description = %q, want Café", rows[0]["description"])
	}
}

// TestStatementByteOrderMarks covers exports from Windows tools: a UTF-8
// byte order mark is dropped (encoding/xml would reject it as text before
// the root element), and a UTF-16 file with a byte order mark is transcoded
// for every format.
func TestStatementByteOrderMarks(t *testing.T) {
	camt := camtDoc(1)
	ofx := "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><STMTRS><CURDEF>EUR<STMTTRN><DTPOSTED>20261102<TRNAMT>1.00<FITID>F1<NAME>Caf\u00e9</STMTTRN></STMTRS></OFX>"
	mt := ":20:X\n:25:A\n:60F:C261101EUR0,00\n:61:261102C1,00NTRFREF1\n:86:Caf\u00e9\n:62F:C261102EUR1,00\n"
	utf16 := func(s string, bigEndian bool) string {
		order := unicode.LittleEndian
		if bigEndian {
			order = unicode.BigEndian
		}
		out, err := unicode.UTF16(order, unicode.UseBOM).NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tc := range []struct{ name, content, ref string }{
		{"bom.xml", "\xef\xbb\xbf" + camt, ""},
		{"bom.ofx", "\xef\xbb\xbf" + ofx, "F1"},
		{"bom.sta", "\xef\xbb\xbf" + mt, "REF1"},
		{"le.xml", utf16(strings.Replace(camt, "UTF-8", "UTF-16", 1), false), ""},
		{"be.xml", utf16(strings.Replace(camt, "UTF-8", "UTF-16", 1), true), ""},
		{"le.ofx", utf16(ofx, false), "F1"},
		{"be.sta", utf16(mt, true), "REF1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := rawStatementRows(t, writeStatement(t, tc.name, tc.content), config.ParserCfg{})
			if len(rows) != 1 || rows[0]["amount"] != "1.00" || rows[0]["reference"] != tc.ref {
				t.Fatalf("rows = %v, want one 1.00 entry with reference %q", rows, tc.ref)
			}
			if tc.ref != "" {
				if got := rows[0]["counterparty"] + rows[0]["description"]; got != "Caf\u00e9" {
					t.Errorf("text = %q, want Caf\u00e9", got)
				}
			}
		})
	}
	t.Run("UTF-16 declared without a byte order mark", func(t *testing.T) {
		path := writeStatement(t, "nobom.xml", strings.Replace(camt, "UTF-8", "UTF-16", 1))
		_, _, err := parseStatement(t, path, config.ParserCfg{Type: "camt053"})
		requireStatementError(t, err, StatementReasonCharsetUnsupported)
	})
}

func TestStatementLimits(t *testing.T) {
	t.Run("max_input_bytes before reading", func(t *testing.T) {
		path := writeStatement(t, "big.xml", camtDoc(50))
		_, err := parseWithLimits(path, config.ParserCfg{Type: "camt053"}, InputLimits{MaxInputBytes: 1024})
		requireLimit(t, err, LimitMaxInputBytes, 1024)
	})
	t.Run("max_rows counts entries", func(t *testing.T) {
		for name, content := range map[string]string{
			"camt.xml": camtDoc(5),
			"bank.ofx": "<OFX><STMTRS>" + strings.Repeat("<STMTTRN><DTPOSTED>20261102<TRNAMT>1.00<FITID>F</STMTTRN>", 5) + "</STMTRS></OFX>",
			"bank.sta": ":20:X\n:25:A\n" + strings.Repeat(":61:261102C1,00NTRFREF\n", 5),
		} {
			path := writeStatement(t, name, content)
			_, err := parseWithLimits(path, config.ParserCfg{}, InputLimits{MaxRows: 3})
			if limitErr := requireLimit(t, err, LimitMaxRows, 3); limitErr.Row != 4 {
				t.Errorf("%s: row = %d, want 4", name, limitErr.Row)
			}
		}
	})
	t.Run("max_cell_bytes stops a huge text node before it is buffered", func(t *testing.T) {
		const size = 50 << 20
		huge := camtHead + camtStmt("DE01", `<Ntry><AddtlNtryInf>`+strings.Repeat("A", size)+`</AddtlNtryInf></Ntry>`) + `</BkToCstmrStmt></Document>`
		path := writeStatement(t, "huge.xml", huge)
		var err error
		allocated := allocatedDuring(func() {
			_, err = parseWithLimits(path, config.ParserCfg{Type: "camt053"}, InputLimits{MaxCellBytes: 1 << 20})
		})
		requireLimit(t, err, LimitMaxCellBytes, 1<<20)
		if allocated > 16<<20 {
			t.Fatalf("allocated %d bytes rejecting a %d-byte text node", allocated, size)
		}
	})
	t.Run("max_cell_bytes on ofx and mt940", func(t *testing.T) {
		long := strings.Repeat("x", 5000)
		for name, content := range map[string]string{
			"long.ofx": "<OFX><STMTRS><STMTTRN><MEMO>" + long + "</STMTTRN></STMTRS></OFX>",
			"long.sta": ":20:X\n:61:261102C1,00NTRF" + long + "\n",
		} {
			path := writeStatement(t, name, content)
			_, err := parseWithLimits(path, config.ParserCfg{}, InputLimits{MaxCellBytes: 1000})
			requireLimit(t, err, LimitMaxCellBytes, 1000)
		}
	})
	t.Run("max_row_bytes per entry", func(t *testing.T) {
		padded := camtHead + camtStmt("DE01", `<Ntry><Amt Ccy="EUR">1.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><BookgDt><Dt>2026-11-02</Dt></BookgDt>`+
			strings.Repeat("<AddtlNtryInf>pad</AddtlNtryInf>", 200)+`</Ntry>`) + `</BkToCstmrStmt></Document>`
		path := writeStatement(t, "padded.xml", padded)
		_, err := parseWithLimits(path, config.ParserCfg{Type: "camt053"}, InputLimits{MaxRowBytes: 2000})
		requireLimit(t, err, LimitMaxRowBytes, 2000)
	})
}
