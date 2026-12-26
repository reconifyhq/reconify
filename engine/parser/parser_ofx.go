package parser

import (
	"bufio"
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
)

// OFX comes in two syntaxes: 1.x is SGML, where leaf elements have no end
// tag (<TRNAMT>-12.50), and 2.x is XML. One tolerant tokenizer reads both: an
// element followed by text is a leaf whose end tag, if any, is optional, and
// an element followed by another tag is an aggregate closed by its end tag
// (or by the end tag of an enclosing aggregate).

type ofxTokenKind int

const (
	ofxOpen ofxTokenKind = iota
	ofxClose
	ofxText
)

type ofxToken struct {
	kind  ofxTokenKind
	name  string // upper-cased element name for open and close
	value string // decoded, trimmed text
	line  int
	// offset is the byte offset the token starts at.
	offset int64
}

// ofxTokenizer splits an OFX file into tags and text, refusing directives
// and bounding every run of bytes by max_cell_bytes.
type ofxTokenizer struct {
	r      *bufio.Reader
	in     *statementInput
	line   int
	offset int64
	peeked []ofxToken
}

func (t *ofxTokenizer) readByte() (byte, error) {
	b, err := t.r.ReadByte()
	if err != nil {
		return 0, err
	}
	t.offset++
	if b == '\n' {
		t.line++
	}
	return b, nil
}

// readUntil reads up to and including stop, returning the bytes before it.
// It enforces max_cell_bytes on the run.
func (t *ofxTokenizer) readUntil(stop byte) ([]byte, error) {
	var buf []byte
	max := t.in.limits.MaxCellBytes
	for {
		b, err := t.readByte()
		if err != nil {
			return buf, err
		}
		if b == stop {
			return buf, nil
		}
		buf = append(buf, b)
		if max > 0 && int64(len(buf)) > max {
			return nil, t.in.limit(LimitMaxCellBytes, int64(len(buf)), max, 0)
		}
	}
}

func (t *ofxTokenizer) unread(tok ofxToken) { t.peeked = append(t.peeked, tok) }

// next returns the next tag or non-blank text token, or io.EOF.
func (t *ofxTokenizer) next() (ofxToken, error) {
	if n := len(t.peeked); n > 0 {
		tok := t.peeked[n-1]
		t.peeked = t.peeked[:n-1]
		return tok, nil
	}
	for {
		line, offset := t.line, t.offset
		b, err := t.r.Peek(1)
		if err == io.EOF {
			return ofxToken{}, io.EOF
		}
		if err != nil {
			return ofxToken{}, err
		}
		if b[0] != '<' {
			text, err := t.readText()
			if err != nil && err != io.EOF {
				return ofxToken{}, err
			}
			if value := strings.TrimSpace(text); value != "" {
				return ofxToken{kind: ofxText, value: value, line: line, offset: offset}, nil
			}
			if err == io.EOF {
				return ofxToken{}, io.EOF
			}
			continue
		}
		_, _ = t.readByte() // '<'
		tag, err := t.readUntil('>')
		if err == io.EOF {
			return ofxToken{}, t.in.errorf(line, StatementReasonMalformed, "unterminated tag <%s", truncate(string(tag), 40))
		}
		if err != nil {
			return ofxToken{}, err
		}
		s := string(tag)
		switch {
		case strings.HasPrefix(s, "?"):
			// Processing instruction: the XML declaration or the OFX 2.x
			// header. Text is decoded per token, so the encoding it names
			// needs no action.
			continue
		case strings.HasPrefix(s, "!--"):
			for !strings.HasSuffix(s, "--") {
				more, err := t.readUntil('>')
				if err == io.EOF {
					return ofxToken{}, t.in.errorf(line, StatementReasonMalformed, "unterminated comment")
				}
				if err != nil {
					return ofxToken{}, err
				}
				s += ">" + string(more)
				if max := t.in.limits.MaxCellBytes; max > 0 && int64(len(s)) > max {
					return ofxToken{}, t.in.limit(LimitMaxCellBytes, int64(len(s)), max, 0)
				}
			}
			continue
		case strings.HasPrefix(s, "!"):
			name := "directive"
			if f := strings.Fields(s[1:]); len(f) > 0 {
				name = f[0]
			}
			return ofxToken{}, t.in.errorf(line, StatementReasonDoctypeForbidden, "the file declares <!%s>; statements must not carry a DOCTYPE or entity declarations", name)
		case strings.HasPrefix(s, "/"):
			return ofxToken{kind: ofxClose, name: tagName(s[1:]), line: line, offset: offset}, nil
		default:
			name := tagName(s)
			if strings.HasSuffix(s, "/") {
				// <MEMO/> is an empty leaf.
				t.unread(ofxToken{kind: ofxClose, name: name, line: line, offset: offset})
			}
			return ofxToken{kind: ofxOpen, name: name, line: line, offset: offset}, nil
		}
	}
}

// readText reads text up to the next '<' without consuming it.
func (t *ofxTokenizer) readText() (string, error) {
	var buf []byte
	max := t.in.limits.MaxCellBytes
	for {
		b, err := t.r.Peek(1)
		if err != nil {
			return decodeOFXText(buf), err
		}
		if b[0] == '<' {
			return decodeOFXText(buf), nil
		}
		c, _ := t.readByte()
		buf = append(buf, c)
		if max > 0 && int64(len(buf)) > max {
			return "", t.in.limit(LimitMaxCellBytes, int64(len(buf)), max, 0)
		}
	}
}

func tagName(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	if i := strings.IndexAny(s, " \t\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.ToUpper(s)
}

// decodeOFXText decodes the predefined XML entities and numeric character
// references. Any other '&' is kept as written: SGML OFX files carry a bare
// ampersand in names such as "AT&T".
func decodeOFXText(raw []byte) string {
	s := decodeText(string(raw))
	if !strings.Contains(s, "&") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '&' {
			b.WriteByte(s[i])
			continue
		}
		end := strings.IndexByte(s[i:], ';')
		if end < 2 || end > 10 {
			b.WriteByte('&')
			continue
		}
		entity := s[i+1 : i+end]
		if r, ok := ofxEntity(entity); ok {
			b.WriteString(r)
			i += end
			continue
		}
		b.WriteByte('&')
	}
	return b.String()
}

func ofxEntity(name string) (string, bool) {
	switch name {
	case "amp":
		return "&", true
	case "lt":
		return "<", true
	case "gt":
		return ">", true
	case "quot":
		return `"`, true
	case "apos":
		return "'", true
	case "nbsp":
		return " ", true
	}
	if strings.HasPrefix(name, "#") {
		num, base := name[1:], 10
		if strings.HasPrefix(num, "x") || strings.HasPrefix(num, "X") {
			num, base = num[1:], 16
		}
		v, err := strconv.ParseInt(num, base, 32)
		if err != nil || v <= 0 || v > 0x10FFFF {
			return "", false
		}
		return string(rune(v)), true
	}
	return "", false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ofxAggregates are the aggregates whose leaves the reader uses. A leaf is
// attributed to the nearest of these enclosing it, so an unexpected empty
// element (which looks like an aggregate in SGML) cannot hide its siblings.
var ofxAggregates = map[string]bool{
	"OFX": true, "STMTRS": true, "CCSTMTRS": true, "BANKACCTFROM": true, "CCACCTFROM": true,
	"BANKTRANLIST": true, "STMTTRN": true, "PAYEE": true, "CURRENCY": true, "ORIGCURRENCY": true,
	"BANKACCTTO": true, "CCACCTTO": true, "LEDGERBAL": true, "AVAILBAL": true,
}

type ofxStatement struct {
	account  string
	currency string
}

type ofxTransaction struct {
	fields    map[string]string
	name      string
	payeeName string
	currency  string
	line      int
	offset    int64
}

type ofxBalance struct {
	amount, date string
	line         int
}

// readOFX reads the bank (STMTRS) and credit card (CCSTMTRS) statements of
// an OFX 1.x or 2.x file: every STMTTRN, and each statement's LEDGERBAL as
// its closing balance. OFX states no opening balance.
func readOFX(_ context.Context, in *statementInput, r io.Reader, emit func(statementEntry) error) ([]statementBalance, error) {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	t := &ofxTokenizer{r: br, in: in, line: 1}
	var (
		stack    []string
		stmt     *ofxStatement
		txn      *ofxTransaction
		bal      *ofxBalance
		balances []statementBalance
		sawOFX   bool
	)
	nearest := func() string {
		for i := len(stack) - 1; i >= 0; i-- {
			if ofxAggregates[stack[i]] {
				return stack[i]
			}
		}
		return ""
	}
	closeAggregate := func(name string, end int64) error {
		switch name {
		case "STMTTRN":
			if txn == nil {
				return nil
			}
			row := txn.fields
			row[config.StatementFieldCounterparty] = firstNonEmpty(txn.name, txn.payeeName)
			if stmt != nil {
				row[config.StatementFieldAccount] = stmt.account
				row[config.StatementFieldCurrency] = firstNonEmpty(txn.currency, stmt.currency)
			} else {
				row[config.StatementFieldCurrency] = txn.currency
			}
			row[config.StatementFieldReference] = row[config.StatementFieldFITID]
			entry := statementEntry{fields: row, line: txn.line, rawBytes: end - txn.offset}
			txn = nil
			return emit(entry)
		case "LEDGERBAL":
			if bal != nil && stmt != nil && bal.amount != "" {
				balances = append(balances, statementBalance{
					amount:   signedAmount(bal.amount, false),
					date:     ofxDate(bal.date),
					account:  stmt.account,
					currency: stmt.currency,
					line:     bal.line,
				})
			}
			bal = nil
		case "STMTRS", "CCSTMTRS":
			stmt = nil
		}
		return nil
	}
	openAggregate := func(tok ofxToken) error {
		stack = append(stack, tok.name)
		if len(stack) > maxStatementDepth {
			return in.errorf(tok.line, StatementReasonDepthExceeded, "elements nest more than %d levels deep", maxStatementDepth)
		}
		switch tok.name {
		case "OFX":
			sawOFX = true
		case "STMTRS", "CCSTMTRS":
			stmt = &ofxStatement{}
		case "STMTTRN":
			txn = &ofxTransaction{fields: newStatementFields(), line: tok.line, offset: tok.offset}
		case "LEDGERBAL":
			bal = &ofxBalance{line: tok.line}
		}
		return nil
	}
	leaf := func(name, value string) {
		switch parent := nearest(); {
		case txn != nil && parent == "STMTTRN":
			f := txn.fields
			switch name {
			case "TRNTYPE":
				f[config.StatementFieldType] = value
			case "DTPOSTED":
				f[config.StatementFieldDate] = ofxDate(value)
			case "DTUSER":
				f[config.StatementFieldValueDate] = ofxDate(value)
			case "TRNAMT":
				f[config.StatementFieldAmount] = signedAmount(value, false)
			case "FITID":
				f[config.StatementFieldFITID] = value
			case "CHECKNUM":
				f[config.StatementFieldCheckNumber] = value
			case "REFNUM":
				f[config.StatementFieldEntryReference] = value
			case "NAME":
				txn.name = value
			case "MEMO":
				f[config.StatementFieldDescription] = value
			}
		case txn != nil && parent == "PAYEE" && name == "NAME":
			txn.payeeName = value
		// Only <CURRENCY> says what TRNAMT is in. <ORIGCURRENCY> names what an
		// amount, already converted to CURDEF, was first in.
		case txn != nil && parent == "CURRENCY" && name == "CURSYM":
			txn.currency = value
		case txn != nil && (parent == "BANKACCTTO" || parent == "CCACCTTO") && name == "ACCTID":
			txn.fields[config.StatementFieldCounterpartyAccount] = value
		case stmt != nil && (parent == "STMTRS" || parent == "CCSTMTRS") && name == "CURDEF":
			stmt.currency = value
		case stmt != nil && txn == nil && (parent == "BANKACCTFROM" || parent == "CCACCTFROM") && name == "ACCTID":
			stmt.account = value
		case bal != nil && parent == "LEDGERBAL":
			switch name {
			case "BALAMT":
				bal.amount = value
			case "DTASOF":
				bal.date = value
			}
		}
	}

	for {
		tok, err := t.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch tok.kind {
		case ofxText:
			// Text outside a leaf: the OFX 1.x header (OFXHEADER:100 ...)
			// or stray content, neither of which carries entries.
		case ofxClose:
			idx := -1
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == tok.name {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			for len(stack) > idx {
				name := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if err := closeAggregate(name, t.offset); err != nil {
					return nil, err
				}
			}
		case ofxOpen:
			nextTok, err := t.next()
			if err == io.EOF {
				return nil, in.errorf(t.line, StatementReasonMalformed, "unexpected end of file after <%s>", tok.name)
			}
			if err != nil {
				return nil, err
			}
			switch {
			case nextTok.kind == ofxText:
				leaf(tok.name, nextTok.value)
				after, err := t.next()
				if err != nil && err != io.EOF {
					return nil, err
				}
				if err == nil && (after.kind != ofxClose || after.name != tok.name) {
					t.unread(after)
				}
			case nextTok.kind == ofxClose && nextTok.name == tok.name:
				leaf(tok.name, "")
			default:
				t.unread(nextTok)
				if err := openAggregate(tok); err != nil {
					return nil, err
				}
			}
		}
	}
	if !sawOFX {
		return nil, in.errorf(t.line, StatementReasonUnsupportedDocument, "the file has no <OFX> element")
	}
	if len(stack) > 0 {
		return nil, in.errorf(t.line, StatementReasonMalformed, "unexpected end of file: <%s> is not closed", stack[len(stack)-1])
	}
	return balances, nil
}

// ofxDate returns the calendar date of an OFX datetime
// (YYYYMMDD[HHMMSS[.XXX]][[gmt offset[:tz name]]]) as YYYY-MM-DD, as written,
// without moving it across the offset. A value that does not start with
// eight digits is returned as is, so the normalizer reports it.
func ofxDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 8 && digits(value[:8]) {
		return value[0:4] + "-" + value[4:6] + "-" + value[6:8]
	}
	return value
}
