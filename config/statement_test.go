package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func statementConfig(source Source) *Config {
	cfg := baseValidConfig()
	cfg.Sources["left"] = source
	return &cfg
}

func TestConfigValidate_StatementTypesNeedNoColumns(t *testing.T) {
	for _, source := range []Source{
		{FilePattern: "bank.xml", Parser: ParserCfg{Type: ParserTypeCAMT053}},
		{FilePattern: "bank.ofx", Parser: ParserCfg{Type: ParserTypeOFX}},
		{FilePattern: "bank.sta", Parser: ParserCfg{Type: ParserTypeMT940}},
		{FilePattern: "bank.qfx", Parser: ParserCfg{}},
		{FilePattern: "bank.940", Parser: ParserCfg{Type: "auto"}},
		{FilePattern: "bank.xml", Parser: ParserCfg{Type: ParserTypeCAMT053, DateCol: "value_date", RefCol: "end_to_end_id",
			NameCol: "description", Multiplier: 1, Statement: &StatementCfg{SplitBatches: true},
			Filter: []RowFilterCfg{{Column: "status", Equals: new("BOOK")}}, Balance: &BalanceCfg{OpeningMinor: new(int64(0))}}},
	} {
		if errs := statementConfig(source).Validate(); len(errs) > 0 {
			t.Errorf("%s %+v: unexpected errors: %v", source.FilePattern, source.Parser, errs)
		}
	}
	// A .xml file is anything until parsed, so auto still needs a mapping.
	if errs := statementConfig(Source{FilePattern: "bank.xml", Parser: ParserCfg{Type: "auto"}}).Validate(); len(errs) == 0 {
		t.Error("auto .xml without a mapping: expected errors")
	}
}

func TestConfigValidate_StatementRejectsLayoutSettings(t *testing.T) {
	for key, parser := range map[string]ParserCfg{
		"delimiter":               {Delimiter: ";"},
		"sheet":                   {Sheet: "Sheet1"},
		"date_layout":             {DateLayout: "02/01/2006"},
		"debit_col":               {DebitCol: "amount", CreditCol: "x"},
		"sign":                    {Sign: AmountSignCreditPositive},
		"decimal":                 {Decimal: ","},
		"thousands":               {Thousands: "."},
		"financials":              {Financials: &FinancialsCfg{}},
		"balance.running_col":     {Balance: &BalanceCfg{RunningCol: "amount"}},
		"amount_col":              {AmountCol: "Betrag"},
		"ref_col":                 {RefCol: "Verwendungszweck"},
		"filter":                  {Filter: []RowFilterCfg{{Column: "Buchungsstatus", Equals: new("BOOK")}}},
		"statement.split_batches": {Statement: &StatementCfg{SplitBatches: true}},
	} {
		parser.Type = ParserTypeOFX
		errs := statementConfig(Source{FilePattern: "bank.ofx", Parser: parser}).Validate()
		found := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "sources.left.parser."+key) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: errors %v do not name sources.left.parser.%s", key, errs, key)
		}
	}
	errs := statementConfig(Source{FilePattern: "bank.csv", Parser: ParserCfg{
		Type: "csv", DateCol: "d", DateLayout: "2006-01-02", AmountCol: "a", Multiplier: 100, Statement: &StatementCfg{},
	}}).Validate()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "sources.left.parser.statement") {
		t.Errorf("statement block on csv: errors = %v", errs)
	}
}

func TestLoad_FillsStatementColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reconify.yaml")
	yaml := `version: 1
sources:
  bank:
    file_pattern: bank.sta
    parser: {ref_col: bank_reference}
  ledger:
    file_pattern: ledger.csv
    parser: {type: csv, date_col: d, date_layout: "2006-01-02", amount_col: a, multiplier: 100}
pairs:
  p: {left: bank, right: ledger}
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Sources["bank"].Parser
	if got.DateCol != "date" || got.AmountCol != "amount" || got.CurrencyCol != "currency" || got.NameCol != "counterparty" ||
		got.RefCol != "bank_reference" || got.Multiplier != 100 || got.DateLayout != "" {
		t.Fatalf("parser = %+v, want the statement columns filled and ref_col kept", got)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if ledger := cfg.Sources["ledger"].Parser; ledger.CurrencyCol != "" || ledger.NameCol != "" {
		t.Fatalf("csv source changed: %+v", ledger)
	}
}
