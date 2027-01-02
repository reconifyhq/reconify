package parser

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
)

func TestParseAmountCurrency(t *testing.T) {
	tests := []struct {
		name      string
		cell      string
		decimal   string
		thousands string
		want      int64
		currency  string
	}{
		// The cells from the issue.
		{name: "dollar grouped", cell: "$1,234.56", decimal: ".", thousands: ",", want: 123456, currency: "$"},
		{name: "negative dollar", cell: "-$45.00", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "euro suffix space thousands", cell: "1 234,56 €", decimal: ",", thousands: " ", want: 123456, currency: "EUR"},
		{name: "negative euro suffix", cell: "-45,00 €", decimal: ",", thousands: " ", want: -4500, currency: "EUR"},
		{name: "iso prefix", cell: "EUR 12,00", decimal: ",", thousands: " ", want: 1200, currency: "EUR"},
		{name: "plain french", cell: "1 234,56", decimal: ",", thousands: " ", want: 123456},

		// Sign in every position.
		{name: "sign after symbol", cell: "$-45.00", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "trailing minus", cell: "45.00-", decimal: ".", thousands: ",", want: -4500},
		{name: "trailing minus then symbol", cell: "45.00- $", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "trailing minus after symbol", cell: "45.00 $-", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "explicit plus", cell: "+$45.00", decimal: ".", thousands: ",", want: 4500, currency: "$"},
		{name: "symbol space sign", cell: "$ -45.00", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "minus space symbol", cell: "- $45.00", decimal: ".", thousands: ",", want: -4500, currency: "$"},

		// Parenthesized negatives.
		{name: "paren plain", cell: "(45.00)", decimal: ".", thousands: ",", want: -4500},
		{name: "paren symbol inside", cell: "($45.00)", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "paren symbol before", cell: "$(45.00)", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "paren symbol suffix inside", cell: "(45,00 €)", decimal: ",", thousands: " ", want: -4500, currency: "EUR"},
		{name: "paren symbol after", cell: "(45.00)$", decimal: ".", thousands: ",", want: -4500, currency: "$"},
		{name: "paren iso", cell: "(USD 1,250.00)", decimal: ".", thousands: ",", want: -125000, currency: "USD"},

		// Symbols and codes, with and without a space.
		{name: "pound", cell: "£100.00", decimal: ".", thousands: ",", want: 10000, currency: "£"},
		{name: "naira", cell: "₦1,500.50", decimal: ".", thousands: ",", want: 150050, currency: "NGN"},
		{name: "yen unmapped", cell: "¥1500", decimal: ".", thousands: ",", want: 150000, currency: "¥"},
		{name: "rupee suffix", cell: "1,500.00 ₹", decimal: ".", thousands: ",", want: 150000, currency: "INR"},
		{name: "real", cell: "R$ 1.234,56", decimal: ",", thousands: ".", want: 123456, currency: "BRL"},
		{name: "us dollar", cell: "US$12.00", decimal: ".", thousands: ",", want: 1200, currency: "USD"},
		{name: "euro prefix space", cell: "€ 1 000,00", decimal: ",", thousands: " ", want: 100000, currency: "EUR"},
		{name: "euro prefix no space", cell: "€12,50", decimal: ",", thousands: "", want: 1250, currency: "EUR"},
		{name: "iso suffix", cell: "1,234.56 USD", decimal: ".", thousands: ",", want: 123456, currency: "USD"},
		{name: "iso suffix no space", cell: "12.00GBP", decimal: ".", thousands: ",", want: 1200, currency: "GBP"},
		{name: "iso prefix no space", cell: "NGN12.00", decimal: ".", thousands: ",", want: 1200, currency: "NGN"},
		{name: "nbsp before symbol", cell: "12,00 €", decimal: ",", thousands: "", want: 1200, currency: "EUR"},
		{name: "surrounding whitespace", cell: "  $1.00  ", decimal: ".", thousands: ",", want: 100, currency: "$"},
		{name: "dollar sign and usd agree", cell: "USD 1.00", decimal: ".", thousands: ",", want: 100, currency: "USD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cur, err := ParseAmountCurrency(tt.cell, tt.decimal, tt.thousands, 100, false)
			if err != nil {
				t.Fatalf("ParseAmountCurrency(%q): %v", tt.cell, err)
			}
			if got != tt.want || cur != tt.currency {
				t.Fatalf("ParseAmountCurrency(%q) = %d, %q; want %d, %q", tt.cell, got, cur, tt.want, tt.currency)
			}
			// ParseAmount accepts the same cells.
			plain, err := ParseAmount(tt.cell, tt.decimal, tt.thousands, 100)
			if err != nil || plain != tt.want {
				t.Fatalf("ParseAmount(%q) = %d, %v; want %d", tt.cell, plain, err, tt.want)
			}
		})
	}
}

func TestParseAmountCurrencyRejectsJunk(t *testing.T) {
	cells := []string{
		"$$45.00",     // two symbols, same
		"$45.00€",     // two symbols, different
		"€45.00 $",    // symbol each side
		"$ USD 45.00", // symbol and code
		"USD EUR 5",   // two codes
		"1$234.56",    // symbol in the middle
		"12$.50",      // symbol next to the separator
		"$",           // bare symbol
		"€",           // bare symbol
		"EUR",         // bare code
		"$ ",          // bare symbol with space
		"-$",          // sign and symbol only
		"$-",          // symbol and sign only
		"ABC 12.00",   // not an ISO 4217 code
		"usd 12.00",   // lowercase code
		"EURO 12.00",  // longer word
		"12.00 EURO",  // longer word
		"-45.00-",     // two signs
		"--$45.00",    // two signs
		"$12.00.00",   // two decimal points
		"1,2$3",       // symbol inside digits
		"$1,2 3",      // junk
	}
	for _, cell := range cells {
		if v, _, err := ParseAmountCurrency(cell, ".", ",", 100, false); err == nil {
			t.Errorf("ParseAmountCurrency(%q) = %d, want error", cell, v)
		}
	}
}

func TestParseAmountCurrencyStrict(t *testing.T) {
	for _, cell := range []string{"$1,234.56", "1,234.56 EUR", "-$45.00", "45.00-"} {
		if v, _, err := ParseAmountCurrency(cell, ".", ",", 100, true); err == nil {
			t.Errorf("strict ParseAmountCurrency(%q) = %d, want error", cell, v)
		}
	}
	for cell, want := range map[string]int64{"1,234.56": 123456, "-45.00": -4500, "(12.00)": -1200} {
		got, cur, err := ParseAmountCurrency(cell, ".", ",", 100, true)
		if err != nil || got != want || cur != "" {
			t.Errorf("strict ParseAmountCurrency(%q) = %d, %q, %v; want %d", cell, got, cur, err, want)
		}
	}
}

func TestPlainEdgesKeepsPlainCellsOffTheSlowPath(t *testing.T) {
	for _, cell := range []string{"1", "1234.56", "-45.00", "+7", "(12.50)", ".5", ",5", "1,234.56", "1 234,56", "100."} {
		if !plainEdges(cell) {
			t.Errorf("plainEdges(%q) = false, want true", cell)
		}
	}
	for _, cell := range []string{"$1", "-$1", "($1)", "1€", "1 €", "EUR 1", "1 EUR", "45.00-", "(", ")", "-", "()", "-)"} {
		if plainEdges(cell) {
			t.Errorf("plainEdges(%q) = true, want false", cell)
		}
	}
}

func TestParseSplitAmountCurrency(t *testing.T) {
	got, debitCur, creditCur, err := ParseSplitAmountCurrency("", "€ 12,50", "", ",", " ", 100, false)
	if err != nil || got != -1250 || debitCur != "" || creditCur != "EUR" {
		t.Fatalf("got %d, %q, %q, %v", got, debitCur, creditCur, err)
	}
	if _, _, _, err := ParseSplitAmountCurrency("€ 12,50", "", "", ",", " ", 100, true); err == nil {
		t.Fatal("strict split amount accepted a symbol")
	}
}

func writeCurrencyCSV(t *testing.T, amounts ...string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("date,amount,reference\n")
	for i, a := range amounts {
		b.WriteString("2024-01-0" + string(rune('1'+i)) + ",\"" + a + "\",REF-" + string(rune('1'+i)) + "\n")
	}
	path := filepath.Join(t.TempDir(), "currency.csv")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func currencyParserCfg() config.CSVParserCfg {
	return config.CSVParserCfg{
		Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount",
		Multiplier: 100, RefCol: "reference",
	}
}

func TestParseCSV_CurrencySymbols(t *testing.T) {
	path := writeCurrencyCSV(t, "$1,234.56", "-$45.00", "10.00", "($5.00)")
	cfg := currencyParserCfg()
	cfg.Thousands = ","
	txs, err := ParseCSV("bank", path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{123456, -4500, 1000, -500}
	if len(txs) != len(want) {
		t.Fatalf("got %d rows, want %d", len(txs), len(want))
	}
	for i, w := range want {
		if txs[i].Amount != w {
			t.Errorf("row %d amount = %d, want %d", i, txs[i].Amount, w)
		}
	}
}

func TestParseCSV_MixedCurrencyNamesTheRow(t *testing.T) {
	// Row 2 sets "$", row 3 is plain, row 4 carries EUR.
	path := writeCurrencyCSV(t, "$10.00", "20.00", "€30.00")
	_, err := ParseCSV("bank", path, currencyParserCfg())
	if err == nil {
		t.Fatal("expected a mixed currency error")
	}
	var mixed *MixedCurrencyError
	if !errors.As(err, &mixed) {
		t.Fatalf("error %v is not a *MixedCurrencyError", err)
	}
	if mixed.Row != 4 || mixed.FirstRow != 2 || mixed.First != "$" || mixed.Found != "EUR" || mixed.SharedSymbol() != "" ||
		mixed.Column != "amount" || mixed.Source != "bank" || mixed.File != path {
		t.Fatalf("unexpected details: %+v", mixed)
	}
	for _, want := range []string{path, "row 4", `source "bank"`, "$", "EUR"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestParseCSV_SharedSymbolNeedsAStatedCurrency(t *testing.T) {
	path := writeCurrencyCSV(t, "$10.00", "USD 20.00", "30.00 US$")
	cfg := currencyParserCfg()
	_, err := ParseCSV("bank", path, cfg)
	var mixed *MixedCurrencyError
	if !errors.As(err, &mixed) || mixed.First != "$" || mixed.Found != "USD" || mixed.SharedSymbol() != "$" ||
		!strings.Contains(err.Error(), "parser.currency") {
		t.Fatalf("err = %v, want $ and USD mixed, naming parser.currency", err)
	}
	cfg.Currency = "USD"
	if _, err := ParseCSV("bank", path, cfg); err != nil {
		t.Fatalf("USD stated: %v", err)
	}
	// "$" is then Canadian, which the USD row is not.
	cfg.Currency = "CAD"
	if _, err := ParseCSV("bank", path, cfg); !errors.As(err, &mixed) || mixed.First != "CAD" {
		t.Fatalf("CAD stated: %v", err)
	}
	if _, err := ParseCSV("bank", writeCurrencyCSV(t, "€10.00", "EUR 20.00"), currencyParserCfg()); err != nil {
		t.Fatalf("a symbol one currency uses agrees with its code: %v", err)
	}
}

func TestParseCSV_StrictAmountsRejectsSymbols(t *testing.T) {
	path := writeCurrencyCSV(t, "$10.00")
	cfg := currencyParserCfg()
	cfg.StrictAmounts = true
	_, err := ParseCSV("bank", path, cfg)
	if err == nil || !strings.Contains(err.Error(), "not a number") || !strings.Contains(err.Error(), "row 2") {
		t.Fatalf("err = %v, want a row 2 parse error", err)
	}
}

func TestParseCSV_MixedCurrencyInSplitColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "split.csv")
	content := "date,debit,credit,reference\n2024-01-01,$10.00,,A\n2024-01-02,,€5.00,B\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ParseCSV("ledger", path, config.CSVParserCfg{
		Type: "csv", DateCol: "date", DateLayout: "2006-01-02", DebitCol: "debit", CreditCol: "credit",
		Multiplier: 100, RefCol: "reference",
	})
	var mixed *MixedCurrencyError
	if !errors.As(err, &mixed) || mixed.Row != 3 || mixed.Column != "credit" {
		t.Fatalf("err = %v, want mixed currency at row 3 in credit", err)
	}
}
