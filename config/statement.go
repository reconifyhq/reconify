package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Bank statement parser types. Their files have a fixed structure, so the
// parser maps every entry onto StatementFields and no column mapping is
// needed.
const (
	ParserTypeOFX     = "ofx"
	ParserTypeCAMT053 = "camt053"
	ParserTypeMT940   = "mt940"
)

// StatementTypes lists the bank statement parser types.
var StatementTypes = []string{ParserTypeOFX, ParserTypeCAMT053, ParserTypeMT940}

// Canonical fields of a bank statement entry. Every statement parser emits
// each one per entry, blank when the format or file does not carry it.
const (
	StatementFieldDate                = "date"
	StatementFieldValueDate           = "value_date"
	StatementFieldAmount              = "amount"
	StatementFieldCurrency            = "currency"
	StatementFieldReference           = "reference"
	StatementFieldCounterparty        = "counterparty"
	StatementFieldCounterpartyAccount = "counterparty_account"
	StatementFieldDescription         = "description"
	StatementFieldType                = "type"
	StatementFieldStatus              = "status"
	StatementFieldReversal            = "reversal"
	StatementFieldAccount             = "account"
	StatementFieldStatementID         = "statement_id"
	StatementFieldEntryReference      = "entry_reference"
	StatementFieldEndToEndID          = "end_to_end_id"
	StatementFieldFITID               = "fitid"
	StatementFieldCheckNumber         = "check_number"
	StatementFieldCustomerReference   = "customer_reference"
	StatementFieldBankReference       = "bank_reference"
	StatementFieldBatchEntry          = "batch_entry"
)

// StatementFields lists the canonical statement entry fields in the order
// inspect and parse report them.
var StatementFields = []string{
	StatementFieldDate,
	StatementFieldValueDate,
	StatementFieldAmount,
	StatementFieldCurrency,
	StatementFieldReference,
	StatementFieldCounterparty,
	StatementFieldCounterpartyAccount,
	StatementFieldDescription,
	StatementFieldType,
	StatementFieldStatus,
	StatementFieldReversal,
	StatementFieldAccount,
	StatementFieldStatementID,
	StatementFieldEntryReference,
	StatementFieldEndToEndID,
	StatementFieldFITID,
	StatementFieldCheckNumber,
	StatementFieldCustomerReference,
	StatementFieldBankReference,
	StatementFieldBatchEntry,
}

// StatementDateLayout is the layout statement parsers write dates in.
const StatementDateLayout = "2006-01-02"

// StatementCfg holds options for bank statement parser types.
type StatementCfg struct {
	// SplitBatches emits one row per transaction detail (TxDtls) of a
	// camt.053 entry instead of one row per entry (Ntry). Only valid for
	// camt053.
	SplitBatches bool `yaml:"split_batches,omitempty"`
}

// IsStatementType reports whether parserType is a bank statement type.
func IsStatementType(parserType string) bool {
	switch strings.ToLower(strings.TrimSpace(parserType)) {
	case ParserTypeOFX, ParserTypeCAMT053, ParserTypeMT940:
		return true
	default:
		return false
	}
}

// StatementTypeForPath returns the statement type an unambiguous file
// extension names (.ofx and .qfx are OFX; .sta, .mt940, and .940 are MT940),
// or "". A .xml file may be camt.053 or anything else, so only its content
// can tell; see the parser's type resolution.
func StatementTypeForPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ofx", ".qfx":
		return ParserTypeOFX
	case ".sta", ".mt940", ".940":
		return ParserTypeMT940
	default:
		return ""
	}
}

// StatementType returns the statement type of a source: its explicit parser
// type, or for an empty or auto type the one its file pattern's extension
// names. It returns "" for every other source.
func (s Source) StatementType() string {
	parserType := strings.ToLower(strings.TrimSpace(s.Parser.Type))
	if IsStatementType(parserType) {
		return parserType
	}
	if parserType == "" || parserType == "auto" {
		return StatementTypeForPath(s.FilePattern)
	}
	return ""
}

// WithStatementColumns fills the column mapping of a statement source with
// the canonical fields: date_col, amount_col, currency_col, ref_col, and
// name_col when unset, and multiplier 100 when unset. Columns the source sets
// are kept, so a source can match on value_date or end_to_end_id instead.
func (p ParserCfg) WithStatementColumns() ParserCfg {
	if p.DateCol == "" {
		p.DateCol = StatementFieldDate
	}
	if p.AmountCol == "" && !p.SplitAmount() {
		p.AmountCol = StatementFieldAmount
	}
	if p.CurrencyCol == "" {
		p.CurrencyCol = StatementFieldCurrency
	}
	if p.RefCol == "" {
		p.RefCol = StatementFieldReference
	}
	if p.NameCol == "" {
		p.NameCol = StatementFieldCounterparty
	}
	if p.Multiplier <= 0 {
		p.Multiplier = 100
	}
	return p
}

// WithStatementDefaults returns the parser config a statement parser
// normalizes its canonical rows with: WithStatementColumns plus the fixed
// layout statement parsers write, an ISO date and a plain signed amount with
// a "." decimal.
func (p ParserCfg) WithStatementDefaults() ParserCfg {
	p = p.WithStatementColumns()
	p.DateLayout = StatementDateLayout
	p.Decimal = "."
	p.Thousands = ""
	p.StrictAmounts = true
	return p
}

// applyStatementDefaults fills the column mapping of every statement source.
func (c *Config) applyStatementDefaults() {
	for name, source := range c.Sources {
		if source.StatementType() == "" {
			continue
		}
		source.Parser = source.Parser.WithStatementColumns()
		c.Sources[name] = source
	}
}

// validateStatementSource checks a bank statement source: the columns it maps
// must be canonical fields, and settings that describe a file layout are
// rejected because the format fixes them.
func validateStatementSource(name, statementType string, parser ParserCfg) []error {
	var errs []error
	known := make(map[string]bool, len(StatementFields))
	for _, field := range StatementFields {
		known[field] = true
	}
	fields := StatementFieldList()
	for _, col := range []struct{ key, value string }{
		{"date_col", parser.DateCol},
		{"currency_col", parser.CurrencyCol},
		{"ref_col", parser.RefCol},
		{"name_col", parser.NameCol},
		{"group_col", parser.GroupCol},
		{"settlement_col", parser.SettlementCol},
	} {
		if col.value != "" && !known[strings.ToLower(strings.TrimSpace(col.value))] {
			errs = append(errs, fmt.Errorf("sources.%s.parser.%s: %q is not a %s field (valid: %s)", name, col.key, col.value, statementType, fields))
		}
	}
	if parser.AmountCol != "" && !strings.EqualFold(strings.TrimSpace(parser.AmountCol), StatementFieldAmount) {
		errs = append(errs, fmt.Errorf("sources.%s.parser.amount_col: a %s source always reads %q (got %q)", name, statementType, StatementFieldAmount, parser.AmountCol))
	}
	for _, filter := range parser.Filter {
		if filter.Column != "" && !known[strings.ToLower(strings.TrimSpace(filter.Column))] {
			errs = append(errs, fmt.Errorf("sources.%s.parser.filter: column %q is not a %s field (valid: %s)", name, filter.Column, statementType, fields))
		}
	}
	fixed := []struct {
		key string
		set bool
	}{
		{"delimiter", parser.Delimiter != ""},
		{"sheet", parser.Sheet != ""},
		{"date_layout", parser.DateLayout != ""},
		{"debit_col", parser.DebitCol != ""},
		{"credit_col", parser.CreditCol != ""},
		{"sign", parser.Sign != ""},
		{"decimal", parser.Decimal != ""},
		{"thousands", parser.Thousands != ""},
		{"financials", parser.Financials != nil},
		{"balance.running_col", parser.Balance != nil && parser.Balance.RunningCol != ""},
	}
	for _, f := range fixed {
		if f.set {
			errs = append(errs, fmt.Errorf("sources.%s.parser.%s: not used by a %s source, whose format fixes it; remove it", name, f.key, statementType))
		}
	}
	if parser.Statement != nil && parser.Statement.SplitBatches && statementType != ParserTypeCAMT053 {
		errs = append(errs, fmt.Errorf("sources.%s.parser.statement.split_batches: only applies to camt053 sources (this source is %s)", name, statementType))
	}
	return errs
}

// StatementFieldList returns StatementFields joined for messages.
func StatementFieldList() string {
	return strings.Join(StatementFields, ", ")
}
