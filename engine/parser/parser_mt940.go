package parser

import (
	"bufio"
	"context"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
)

// MT940 is a SWIFT text format: each field starts with :TAG: at the start of
// a line and continues on the following lines. A file holds one or more
// messages, optionally wrapped in SWIFT blocks ({1:...}{2:...}{4: ... -}).
// The fields read are :20: (reference), :25: (account), :28C: (statement
// number), :60F:/:60M: (opening balance), :61: (statement line), :86:
// (information for the preceding :61:), and :62F:/:62M: (closing balance).

var (
	mt940Tag = regexp.MustCompile(`^:([0-9]{2}[A-Z]?):(.*)$`)
	// :61: value date, optional entry date (MMDD), mark (C, D, RC, RD),
	// optional funds code, amount, transaction type, then references.
	mt940Line = regexp.MustCompile(`^([0-9]{6})([0-9]{4})?(RC|RD|C|D)([A-Z])?([0-9]+,[0-9]*)([A-Z][A-Z0-9]{3})(.*)$`)
	// :60F:/:62F: mark, date, currency, amount.
	mt940Balance = regexp.MustCompile(`^(C|D)([0-9]{6})([A-Z]{3})([0-9]+,[0-9]*)$`)
)

type mt940Reader struct {
	in       *statementInput
	emit     func(statementEntry) error
	balances []statementBalance

	reference string
	account   string
	number    string
	currency  string

	// pending is the :61: line read last, held until its :86: (if any) has
	// been read.
	pending      *statementEntry
	pendingStart int64
	// field is the tag being read and its lines so far.
	field      string
	fieldLines []string
	fieldLine  int
	fieldStart int64
	sawField   bool
}

// readMT940 reads every :61: statement line of an MT940 file, and the
// opening (:60F:/:60M:) and closing (:62F:/:62M:) balances of each message.
func readMT940(_ context.Context, in *statementInput, r io.Reader, emit func(statementEntry) error) ([]statementBalance, error) {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	m := &mt940Reader{in: in, emit: emit}
	lineNum := 0
	var offset int64
	for {
		raw, err := readMT940Line(br, in)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(raw) == 0 && err == io.EOF {
			break
		}
		lineNum++
		start := offset
		offset += int64(len(raw))
		line := strings.TrimRight(decodeText(string(raw)), "\r\n")
		if err := m.line(line, lineNum, start); err != nil {
			return nil, err
		}
		if err == io.EOF {
			break
		}
	}
	if err := m.finishField(offset); err != nil {
		return nil, err
	}
	if err := m.flush(); err != nil {
		return nil, err
	}
	if !m.sawField {
		return nil, in.errorf(0, StatementReasonUnsupportedDocument, "the file has no MT940 fields (lines starting :20:, :25:, :60F:, :61:)")
	}
	return m.balances, nil
}

// readMT940Line reads one line, bounded by max_cell_bytes.
func readMT940Line(br *bufio.Reader, in *statementInput) ([]byte, error) {
	var buf []byte
	max := in.limits.MaxCellBytes
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if max > 0 && int64(len(buf)) > max {
			return nil, in.limit(LimitMaxCellBytes, int64(len(buf)), max, 0)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

func (m *mt940Reader) line(line string, lineNum int, offset int64) error {
	// Strip SWIFT block wrappers: everything up to "{4:" opens the text
	// block, and "-}" closes it.
	if i := strings.Index(line, "{4:"); i >= 0 {
		line = line[i+3:]
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "-}" || trimmed == "-" || strings.HasPrefix(trimmed, "-}") {
		if err := m.finishField(offset); err != nil {
			return err
		}
		return m.flush()
	}
	if trimmed == "" {
		return nil
	}
	if match := mt940Tag.FindStringSubmatch(line); match != nil {
		if err := m.finishField(offset); err != nil {
			return err
		}
		m.field, m.fieldLines, m.fieldLine, m.fieldStart = match[1], []string{match[2]}, lineNum, offset
		m.sawField = true
		return nil
	}
	if m.field != "" {
		m.fieldLines = append(m.fieldLines, line)
	}
	return nil
}

// finishField interprets the field read so far.
func (m *mt940Reader) finishField(end int64) error {
	field, lines, lineNum := m.field, m.fieldLines, m.fieldLine
	m.field, m.fieldLines = "", nil
	if field == "" {
		return nil
	}
	first := strings.TrimSpace(lines[0])
	switch field {
	case "20":
		if err := m.flush(); err != nil {
			return err
		}
		m.reference, m.account, m.number = first, "", ""
	case "25":
		m.account = first
	case "28C", "28":
		m.number = first
	case "60F", "60M":
		return m.balance(first, true, lineNum)
	case "62F", "62M":
		if err := m.flush(); err != nil {
			return err
		}
		return m.balance(first, false, lineNum)
	case "61":
		if err := m.flush(); err != nil {
			return err
		}
		entry := m.statementLine(lines, lineNum)
		entry.rawBytes = end - m.fieldStart
		m.pending, m.pendingStart = &entry, m.fieldStart
	case "86":
		if m.pending != nil {
			applyMT940Info(m.pending.fields, lines)
			// The entry spans its :61: and this :86:.
			m.pending.rawBytes = end - m.pendingStart
			return m.flush()
		}
	}
	return nil
}

// flush emits the pending :61: line.
func (m *mt940Reader) flush() error {
	if m.pending == nil {
		return nil
	}
	entry := *m.pending
	m.pending = nil
	return m.emit(entry)
}

func (m *mt940Reader) balance(value string, opening bool, lineNum int) error {
	match := mt940Balance.FindStringSubmatch(strings.ReplaceAll(value, " ", ""))
	if match == nil {
		return m.in.errorf(lineNum, StatementReasonMalformed, "balance %q is not mark, YYMMDD date, currency, and amount", value)
	}
	m.currency = match[3]
	m.balances = append(m.balances, statementBalance{
		opening:  opening,
		amount:   signedAmount(match[4], match[1] == "D"),
		date:     mt940Date(match[2]),
		account:  m.account,
		currency: match[3],
		line:     lineNum,
	})
	return nil
}

// statementLine parses a :61: field. A line that does not parse becomes a
// row error, so parser.on_row_error decides whether it stops the run.
func (m *mt940Reader) statementLine(lines []string, lineNum int) statementEntry {
	fields := newStatementFields()
	fields[config.StatementFieldAccount] = m.account
	fields[config.StatementFieldCurrency] = m.currency
	fields[config.StatementFieldStatementID] = firstNonEmpty(m.number, m.reference)
	entry := statementEntry{fields: fields, line: lineNum}
	first := strings.TrimSpace(lines[0])
	match := mt940Line.FindStringSubmatch(first)
	if match == nil {
		entry.reason = "malformed :61: statement line: expected value date, entry date, mark, amount, and transaction type"
		entry.column, entry.value = ":61:", first
		return entry
	}
	valueDate := mt940Date(match[1])
	fields[config.StatementFieldValueDate] = valueDate
	fields[config.StatementFieldDate] = valueDate
	if match[2] != "" {
		fields[config.StatementFieldDate] = mt940EntryDate(valueDate, match[2])
	}
	mark := match[3]
	fields[config.StatementFieldReversal] = strconv.FormatBool(strings.HasPrefix(mark, "R"))
	fields[config.StatementFieldAmount] = signedAmount(match[5], mark == "D" || mark == "RC")
	fields[config.StatementFieldType] = match[6]
	refs := match[7]
	customer, bank, _ := strings.Cut(refs, "//")
	customer = strings.TrimSpace(customer)
	bank = strings.TrimSpace(bank)
	fields[config.StatementFieldCustomerReference] = customer
	fields[config.StatementFieldBankReference] = bank
	fields[config.StatementFieldEntryReference] = bank
	if customer != "" && !strings.EqualFold(customer, "NONREF") {
		fields[config.StatementFieldReference] = customer
	} else {
		fields[config.StatementFieldReference] = bank
	}
	if len(lines) > 1 {
		fields[config.StatementFieldDescription] = strings.TrimSpace(strings.Join(lines[1:], " "))
	}
	return entry
}

// applyMT940Info reads a :86: field onto the preceding statement line. A
// field in the structured ?NN form (used by German and Austrian banks) gives
// the counterparty (?32, ?33), its account (?31), and the purpose (?20-?29,
// ?60-?63); a field with /NAME/ and /REMI/ codes gives those; anything else
// is the description as written.
func applyMT940Info(fields map[string]string, lines []string) {
	text := strings.Join(lines, "")
	if len(text) >= 4 && digits(text[:3]) && text[3] == '?' {
		sub := map[string]string{}
		for _, part := range strings.Split(text[4:], "?") {
			if len(part) < 2 || !digits(part[:2]) {
				continue
			}
			sub[part[:2]] += part[2:]
		}
		var purpose []string
		for i := 20; i <= 29; i++ {
			purpose = append(purpose, sub[strconv.Itoa(i)])
		}
		for i := 60; i <= 63; i++ {
			purpose = append(purpose, sub[strconv.Itoa(i)])
		}
		fields[config.StatementFieldDescription] = strings.TrimSpace(strings.Join(purpose, ""))
		fields[config.StatementFieldCounterparty] = strings.TrimSpace(sub["32"] + sub["33"])
		fields[config.StatementFieldCounterpartyAccount] = strings.TrimSpace(sub["31"])
		if gvc := text[:3]; fields[config.StatementFieldType] == "" {
			fields[config.StatementFieldType] = gvc
		}
		return
	}
	if strings.Contains(text, "/NAME/") || strings.Contains(text, "/REMI/") {
		if name := mt940Code(text, "NAME"); name != "" {
			fields[config.StatementFieldCounterparty] = name
		}
		if remi := mt940Code(text, "REMI"); remi != "" {
			fields[config.StatementFieldDescription] = remi
		}
		if iban := mt940Code(text, "IBAN"); iban != "" {
			fields[config.StatementFieldCounterpartyAccount] = iban
		}
		return
	}
	fields[config.StatementFieldDescription] = strings.TrimSpace(strings.Join(lines, " "))
}

// mt940Code returns the value of /CODE/ in a slash-coded :86: field: the
// text up to the next /XXXX/ code or the end.
func mt940Code(text, code string) string {
	_, rest, ok := strings.Cut(text, "/"+code+"/")
	if !ok {
		return ""
	}
	if loc := mt940NextCode.FindStringIndex(rest); loc != nil {
		rest = rest[:loc[0]]
	}
	return strings.TrimSpace(rest)
}

var mt940NextCode = regexp.MustCompile(`/[A-Z]{2,4}/`)

// mt940Date turns YYMMDD into YYYY-MM-DD, reading years 80-99 as 19xx.
func mt940Date(yymmdd string) string {
	yy, _ := strconv.Atoi(yymmdd[:2])
	year := 2000 + yy
	if yy >= 80 {
		year = 1900 + yy
	}
	return strconv.Itoa(year) + "-" + yymmdd[2:4] + "-" + yymmdd[4:6]
}

// mt940EntryDate returns the entry date MMDD in the year that puts it
// nearest the value date, so an entry booked on 31 December for a value date
// of 2 January lands in the earlier year.
func mt940EntryDate(valueDate, mmdd string) string {
	year, _ := strconv.Atoi(valueDate[:4])
	valueMonth, _ := strconv.Atoi(valueDate[5:7])
	entryMonth, _ := strconv.Atoi(mmdd[:2])
	switch {
	case entryMonth-valueMonth > 6:
		year--
	case valueMonth-entryMonth > 6:
		year++
	}
	return strconv.Itoa(year) + "-" + mmdd[:2] + "-" + mmdd[2:4]
}
