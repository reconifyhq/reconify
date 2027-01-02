package parser

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
)

// camt.053 elements, matched by local name so every message version
// (camt.053.001.02 through .13) reads the same way. Fields renamed across
// versions are listed side by side.

type camtAmount struct {
	Value string `xml:",chardata"`
	Ccy   string `xml:"Ccy,attr"`
}

type camtDate struct {
	Dt   string `xml:"Dt"`
	DtTm string `xml:"DtTm"`
}

func (d camtDate) value() string { return isoDate(firstNonEmpty(d.Dt, d.DtTm)) }

type camtParty struct {
	Nm  string `xml:"Nm"`
	Pty struct {
		Nm string `xml:"Nm"`
	} `xml:"Pty"` // camt.053.001.08 and later
}

func (p camtParty) name() string { return firstNonEmpty(p.Nm, p.Pty.Nm) }

type camtAccount struct {
	ID struct {
		IBAN string `xml:"IBAN"`
		Othr struct {
			ID string `xml:"Id"`
		} `xml:"Othr"`
	} `xml:"Id"`
	Ccy string `xml:"Ccy"`
}

func (a camtAccount) id() string { return firstNonEmpty(a.ID.IBAN, a.ID.Othr.ID) }

type camtStatus struct {
	Cd   string `xml:"Cd"` // camt.053.001.08 and later
	Text string `xml:",chardata"`
}

type camtBankTxCode struct {
	Domn struct {
		Cd   string `xml:"Cd"`
		Fmly struct {
			Cd        string `xml:"Cd"`
			SubFmlyCd string `xml:"SubFmlyCd"`
		} `xml:"Fmly"`
	} `xml:"Domn"`
	Prtry struct {
		Cd string `xml:"Cd"`
	} `xml:"Prtry"`
}

func (c camtBankTxCode) value() string {
	if c.Domn.Cd != "" {
		parts := []string{c.Domn.Cd}
		for _, p := range []string{c.Domn.Fmly.Cd, c.Domn.Fmly.SubFmlyCd} {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, "/")
	}
	return strings.TrimSpace(c.Prtry.Cd)
}

type camtTxDetails struct {
	Refs struct {
		AcctSvcrRef string `xml:"AcctSvcrRef"`
		EndToEndID  string `xml:"EndToEndId"`
		TxID        string `xml:"TxId"`
		ChqNb       string `xml:"ChqNb"`
	} `xml:"Refs"`
	Amt       camtAmount `xml:"Amt"` // camt.053.001.04 and later
	CdtDbtInd string     `xml:"CdtDbtInd"`
	AmtDtls   struct {
		TxAmt struct {
			Amt camtAmount `xml:"Amt"`
		} `xml:"TxAmt"`
	} `xml:"AmtDtls"`
	RltdPties struct {
		Dbtr     camtParty   `xml:"Dbtr"`
		DbtrAcct camtAccount `xml:"DbtrAcct"`
		Cdtr     camtParty   `xml:"Cdtr"`
		CdtrAcct camtAccount `xml:"CdtrAcct"`
	} `xml:"RltdPties"`
	RmtInf struct {
		Ustrd []string `xml:"Ustrd"`
	} `xml:"RmtInf"`
	AddtlTxInf string `xml:"AddtlTxInf"`
}

type camtEntry struct {
	NtryRef     string         `xml:"NtryRef"`
	Amt         camtAmount     `xml:"Amt"`
	CdtDbtInd   string         `xml:"CdtDbtInd"`
	RvslInd     string         `xml:"RvslInd"`
	Sts         camtStatus     `xml:"Sts"`
	BookgDt     camtDate       `xml:"BookgDt"`
	ValDt       camtDate       `xml:"ValDt"`
	AcctSvcrRef string         `xml:"AcctSvcrRef"`
	BkTxCd      camtBankTxCode `xml:"BkTxCd"`
	NtryDtls    []struct {
		TxDtls []camtTxDetails `xml:"TxDtls"`
	} `xml:"NtryDtls"`
	AddtlNtryInf string `xml:"AddtlNtryInf"`
}

type camtBalance struct {
	Tp struct {
		CdOrPrtry struct {
			Cd    string `xml:"Cd"`
			Prtry string `xml:"Prtry"`
		} `xml:"CdOrPrtry"`
	} `xml:"Tp"`
	Amt       camtAmount `xml:"Amt"`
	CdtDbtInd string     `xml:"CdtDbtInd"`
	Dt        camtDate   `xml:"Dt"`
}

// camtStatement is the context of the Stmt being read.
type camtStatement struct {
	id       string
	account  string
	currency string
	opening  *statementBalance // OPBD
	previous *statementBalance // PRCD, used when there is no OPBD
	closing  *statementBalance // CLBD
}

// readCAMT053 reads an ISO 20022 camt.053 bank-to-customer statement: every
// Ntry of every Stmt, and each Stmt's opening (OPBD, else PRCD) and closing
// (CLBD) booked balances.
func readCAMT053(_ context.Context, in *statementInput, r io.Reader, emit func(statementEntry) error) ([]statementBalance, error) {
	s := newXMLStream(in, r)
	root, err := s.rootElement()
	if err != nil {
		return nil, err
	}
	if root.Name.Local != "Document" || root.Name.Space != "" && !strings.Contains(root.Name.Space, "camt.053") {
		return nil, in.errorf(s.line(), StatementReasonUnsupportedDocument,
			"root element <%s> in namespace %q is not an ISO 20022 camt.053 Document", root.Name.Local, root.Name.Space)
	}
	split := in.cfg.Statement != nil && in.cfg.Statement.SplitBatches
	multiplier := in.cfg.Multiplier
	if multiplier <= 0 {
		multiplier = 100
	}

	var balances []statementBalance
	var stmt *camtStatement
	// path holds the local names of the open elements below Document.
	var path []string
	sawMessage := false
	entryNum := 0
	for {
		before := s.d.InputOffset()
		tok, err := s.token()
		if err == io.EOF {
			return nil, in.errorf(s.line(), StatementReasonMalformed, "unexpected end of file")
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if len(path) == 0 {
				// </Document>
				if !sawMessage {
					return nil, in.errorf(s.line(), StatementReasonUnsupportedDocument, "the Document has no BkToCstmrStmt message")
				}
				return balances, nil
			}
			if t.Name.Local == "Stmt" && len(path) == 2 && stmt != nil {
				balances = append(balances, stmt.balances()...)
				stmt = nil
			}
			path = path[:len(path)-1]
		case xml.StartElement:
			name := t.Name.Local
			switch {
			case len(path) == 0:
				if name != "BkToCstmrStmt" {
					return nil, in.errorf(s.line(), StatementReasonUnsupportedDocument,
						"message <%s> is not a camt.053 bank-to-customer statement (BkToCstmrStmt)", name)
				}
				sawMessage = true
				path = append(path, name)
			case len(path) == 1 && name == "Stmt":
				stmt = &camtStatement{}
				path = append(path, name)
			case len(path) == 2 && stmt != nil:
				line := s.line()
				switch name {
				case "Id":
					var id string
					if err := s.decode(&id, &t); err != nil {
						return nil, err
					}
					stmt.id = strings.TrimSpace(id)
				case "Acct":
					var acct camtAccount
					if err := s.decode(&acct, &t); err != nil {
						return nil, err
					}
					stmt.account, stmt.currency = acct.id(), strings.TrimSpace(acct.Ccy)
				case "Bal":
					var bal camtBalance
					if err := s.decode(&bal, &t); err != nil {
						return nil, err
					}
					stmt.addBalance(bal, line)
				case "Ntry":
					var entry camtEntry
					if err := s.decode(&entry, &t); err != nil {
						return nil, err
					}
					entryNum++
					raw := s.d.InputOffset() - before
					for _, row := range camtRows(entry, stmt, entryNum, split, multiplier) {
						row.line, row.rawBytes = line, raw
						if err := emit(row); err != nil {
							return nil, err
						}
					}
				default:
					if err := s.skip(); err != nil {
						return nil, err
					}
				}
			default:
				if err := s.skip(); err != nil {
					return nil, err
				}
			}
		}
	}
}

func (st *camtStatement) addBalance(bal camtBalance, line int) {
	b := &statementBalance{
		amount:   signedAmount(bal.Amt.Value, strings.EqualFold(strings.TrimSpace(bal.CdtDbtInd), "DBIT")),
		date:     bal.Dt.value(),
		account:  st.account,
		currency: strings.TrimSpace(bal.Amt.Ccy),
		line:     line,
	}
	switch strings.ToUpper(strings.TrimSpace(firstNonEmpty(bal.Tp.CdOrPrtry.Cd, bal.Tp.CdOrPrtry.Prtry))) {
	case "OPBD":
		b.opening = true
		st.opening = b
	case "PRCD":
		b.opening = true
		st.previous = b
	case "CLBD":
		st.closing = b
	}
}

// balances returns the statement's opening and closing booked balances.
func (st *camtStatement) balances() []statementBalance {
	var out []statementBalance
	switch {
	case st.opening != nil:
		out = append(out, *st.opening)
	case st.previous != nil:
		out = append(out, *st.previous)
	}
	if st.closing != nil {
		out = append(out, *st.closing)
	}
	for i := range out {
		if out[i].account == "" {
			out[i].account = st.account
		}
	}
	return out
}

// camtRows maps one Ntry onto canonical rows: one row, or with split one
// per TxDtls when the entry carries several.
func camtRows(n camtEntry, st *camtStatement, entryNum int, split bool, multiplier int64) []statementEntry {
	entryDebit := isDebit(n.CdtDbtInd)
	base := newStatementFields()
	base[config.StatementFieldDate] = isoDate(firstNonEmpty(n.BookgDt.value(), n.ValDt.value()))
	base[config.StatementFieldValueDate] = n.ValDt.value()
	base[config.StatementFieldAmount] = signedAmount(n.Amt.Value, entryDebit)
	base[config.StatementFieldCurrency] = firstNonEmpty(n.Amt.Ccy, st.currency)
	base[config.StatementFieldStatus] = strings.ToUpper(firstNonEmpty(n.Sts.Cd, n.Sts.Text))
	base[config.StatementFieldReversal] = strconv.FormatBool(strings.EqualFold(strings.TrimSpace(n.RvslInd), "true"))
	base[config.StatementFieldType] = n.BkTxCd.value()
	base[config.StatementFieldAccount] = st.account
	base[config.StatementFieldStatementID] = st.id
	base[config.StatementFieldEntryReference] = firstNonEmpty(n.AcctSvcrRef, n.NtryRef)
	base[config.StatementFieldBatchEntry] = strconv.Itoa(entryNum)
	base[config.StatementFieldDescription] = strings.TrimSpace(n.AddtlNtryInf)

	var details []camtTxDetails
	for _, d := range n.NtryDtls {
		details = append(details, d.TxDtls...)
	}

	if !split || len(details) <= 1 {
		row := cloneFields(base)
		if len(details) == 1 {
			applyCAMTDetails(row, details[0], entryDebit)
		}
		setCAMTReference(row)
		return []statementEntry{{fields: row}}
	}

	rows := make([]statementEntry, 0, len(details))
	// The details must add up to the entry both as written and in minor units:
	// rounding could otherwise hide a difference, or create one.
	var sum int64
	exact := new(big.Rat)
	for i, d := range details {
		amount := firstNonEmpty(d.Amt.Value, d.AmtDtls.TxAmt.Amt.Value)
		if amount == "" {
			return []statementEntry{camtSplitError(base, fmt.Sprintf("split_batches: transaction detail %d of the entry has no amount (TxDtls/Amt or AmtDtls/TxAmt/Amt)", i+1))}
		}
		debit := entryDebit
		if ind := strings.TrimSpace(d.CdtDbtInd); ind != "" {
			debit = isDebit(ind)
		}
		row := cloneFields(base)
		row[config.StatementFieldAmount] = signedAmount(amount, debit)
		row[config.StatementFieldCurrency] = firstNonEmpty(d.Amt.Ccy, d.AmtDtls.TxAmt.Amt.Ccy, base[config.StatementFieldCurrency])
		applyCAMTDetails(row, d, debit)
		if ref := strings.TrimSpace(d.Refs.AcctSvcrRef); ref != "" {
			row[config.StatementFieldEntryReference] = ref
		}
		setCAMTReference(row)
		v, err := parseAmount(row[config.StatementFieldAmount], ".", "", multiplier)
		if err != nil {
			return []statementEntry{camtSplitError(base, fmt.Sprintf("split_batches: transaction detail %d amount %q: %v", i+1, amount, err))}
		}
		sum, err = domain.CheckedAddInt64("split_batches", sum, v)
		if err != nil {
			return []statementEntry{camtSplitError(base, fmt.Sprintf("split_batches: %v", err))}
		}
		if r, ok := exactAmount(row[config.StatementFieldAmount]); ok {
			exact.Add(exact, r)
		}
		rows = append(rows, statementEntry{fields: row})
	}
	total, err := parseAmount(base[config.StatementFieldAmount], ".", "", multiplier)
	if err != nil || total != sum {
		return []statementEntry{camtSplitError(base, fmt.Sprintf("split_batches: the %d transaction details sum to %s, not the entry amount %s",
			len(details), formatMinor(sum, multiplier), base[config.StatementFieldAmount]))}
	}
	if entry, ok := exactAmount(base[config.StatementFieldAmount]); ok && entry.Cmp(exact) != 0 {
		return []statementEntry{camtSplitError(base, fmt.Sprintf("split_batches: the %d transaction details sum to %s before rounding, not the entry amount %s",
			len(details), strings.TrimSuffix(strings.TrimRight(exact.FloatString(18), "0"), "."), base[config.StatementFieldAmount]))}
	}
	return rows
}

// exactAmount reads an amount as written. It reports false for a form that
// only parseAmount accepts.
func exactAmount(amount string) (*big.Rat, bool) {
	return new(big.Rat).SetString(strings.TrimSpace(amount))
}

// applyCAMTDetails copies one TxDtls onto a row. The counterparty is the
// creditor of a debit and the debtor of a credit.
func applyCAMTDetails(row map[string]string, d camtTxDetails, debit bool) {
	if e2e := strings.TrimSpace(d.Refs.EndToEndID); e2e != "" && !strings.EqualFold(e2e, "NOTPROVIDED") {
		row[config.StatementFieldEndToEndID] = e2e
	}
	row[config.StatementFieldCheckNumber] = strings.TrimSpace(d.Refs.ChqNb)
	party, account := d.RltdPties.Dbtr, d.RltdPties.DbtrAcct
	if debit {
		party, account = d.RltdPties.Cdtr, d.RltdPties.CdtrAcct
	}
	row[config.StatementFieldCounterparty] = party.name()
	row[config.StatementFieldCounterpartyAccount] = account.id()
	var remittance []string
	for _, u := range d.RmtInf.Ustrd {
		if u = strings.TrimSpace(u); u != "" {
			remittance = append(remittance, u)
		}
	}
	if desc := firstNonEmpty(strings.Join(remittance, " "), d.AddtlTxInf); desc != "" {
		row[config.StatementFieldDescription] = desc
	}
}

// setCAMTReference sets the matching reference: the end-to-end ID, else the
// bank's entry reference.
func setCAMTReference(row map[string]string) {
	row[config.StatementFieldReference] = firstNonEmpty(row[config.StatementFieldEndToEndID], row[config.StatementFieldEntryReference])
}

func camtSplitError(base map[string]string, reason string) statementEntry {
	return statementEntry{fields: cloneFields(base), reason: reason, column: "TxDtls/Amt", value: base[config.StatementFieldAmount]}
}

func isDebit(indicator string) bool {
	return strings.EqualFold(strings.TrimSpace(indicator), "DBIT")
}

func cloneFields(fields map[string]string) map[string]string {
	out := make(map[string]string, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	return out
}

// formatMinor renders a minor-unit amount as a decimal for messages.
func formatMinor(v, multiplier int64) string {
	if multiplier <= 1 {
		return strconv.FormatInt(v, 10)
	}
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	places := len(strconv.FormatInt(multiplier, 10)) - 1
	return fmt.Sprintf("%s%d.%0*d", sign, v/multiplier, places, v%multiplier)
}
