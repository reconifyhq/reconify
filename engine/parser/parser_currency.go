package parser

import (
	"fmt"
	"slices"
	"strings"

	"github.com/reconifyhq/reconify/config"
)

// currencySymbol maps a written currency symbol to its ISO 4217 code. iso is
// empty when several currencies share the symbol (see sharedSymbols): such a
// symbol is still stripped and tracked, but under its own text, because
// reading "$" as USD would be a guess.
type currencySymbol struct {
	symbol string
	iso    string
}

// currencySymbols is ordered so a longer symbol is tried before a shorter one
// it contains ("R$" and "US$" before "$").
var currencySymbols = []currencySymbol{
	{"US$", "USD"}, {"R$", "BRL"},
	{"$", ""}, {"€", "EUR"}, {"£", ""}, {"¥", ""}, {"₦", "NGN"},
	{"₹", "INR"}, {"₩", ""}, {"₽", "RUB"}, {"₺", "TRY"}, {"₪", "ILS"},
	{"₫", "VND"}, {"₱", "PHP"}, {"฿", "THB"}, {"₴", "UAH"}, {"₵", "GHS"},
	{"₡", "CRC"}, {"₸", "KZT"}, {"₼", "AZN"}, {"₾", "GEL"},
}

// sharedSymbols lists the currencies written with a symbol that more than one
// uses. Only parser.currency settles which one a cell means; without it the
// symbol is reported as written.
var sharedSymbols = map[string][]string{
	"$": {"USD", "ARS", "AUD", "BBD", "BMD", "BND", "BSD", "BZD", "CAD", "CLP", "COP", "CUP", "DOP", "FJD", "GYD",
		"HKD", "JMD", "KYD", "LRD", "MXN", "NAD", "NZD", "SBD", "SGD", "SRD", "TTD", "TWD", "UYU", "XCD"},
	"£": {"GBP", "EGP", "FKP", "GIP", "LBP", "SDG", "SHP", "SSP", "SYP"},
	"¥": {"JPY", "CNY"},
	"₩": {"KRW", "KPW"},
}

// IsSharedSymbol reports whether token is a currency symbol that several
// currencies use, such as "$", so that it does not name one by itself.
func IsSharedSymbol(token string) bool {
	_, ok := sharedSymbols[token]
	return ok
}

// ResolveCurrency returns the currency an amount is in, from the one its
// source states (parser.currency, "" for none) and the symbol or code its cell
// carried ("" for none). A code, or a symbol only one currency uses, wins over
// the stated currency. A shared symbol is read as the stated currency when
// that one uses it, is returned as written when none is stated, and is an
// error when it contradicts the stated one: which currency was meant is then
// unknown.
func ResolveCurrency(stated, token string) (string, error) {
	if token == "" {
		return stated, nil
	}
	if stated == "" || !IsSharedSymbol(token) {
		return canonicalOf(token), nil
	}
	if slices.Contains(sharedSymbols[token], stated) {
		return stated, nil
	}
	return "", fmt.Errorf("the amount is written with %q, which is not a %s symbol and is shared by several currencies", token, stated)
}

// leadingNumeric and trailingNumeric mark the bytes a plain numeric cell may
// start and end with once one sign or parenthesis is set aside.
var leadingNumeric, trailingNumeric = func() (lead, trail [256]bool) {
	for c := '0'; c <= '9'; c++ {
		lead[c], trail[c] = true, true
	}
	lead['.'], lead[','], trail['.'] = true, true, true
	return lead, trail
}()

// plainEdges reports whether the trimmed, non-empty cell s starts and ends the
// way a plain number does, so it cannot carry a currency token or a trailing
// sign at an edge. It is the only per-cell cost of currency support on the
// fast path: a leading sign or "(" and a trailing ")" are skipped, then the
// first and last byte are looked up in a table. Anything else (a symbol or
// letter, a trailing sign, a non-ASCII byte) returns false and is handled by
// splitCurrency.
func plainEdges(s string) bool {
	i, j := 0, len(s)-1
	switch s[0] {
	case '-', '+', '(':
		i = 1
	}
	if s[j] == ')' {
		j--
	}
	if i > j {
		return false
	}
	return leadingNumeric[s[i]] && trailingNumeric[s[j]]
}

// splitCurrency removes one leading or trailing currency symbol or ISO 4217
// code from the trimmed, non-empty cell s and returns the remainder together
// with the token as written ("$", "EUR"; "" when there was none). A sign or
// parenthesis may sit outside or inside the token ("-$45", "$-45", "45.00 €-",
// "(€45)"), and a trailing sign is moved to the front so the numeric parser
// sees one canonical form. The remainder is not validated: a second symbol, a
// symbol in the middle, or no digits at all is left for the numeric parser to
// reject.
func splitCurrency(s string) (rest, raw string) {
	rest = s
	if r, t, ok := stripLeadingToken(s); ok {
		rest, raw = r, t
	} else if r, t, ok := stripTrailingToken(s); ok {
		rest, raw = r, t
	}
	return moveTrailingSign(rest), raw
}

// SplitCurrency removes one leading or trailing currency symbol or ISO 4217
// code from an amount cell, the way ParseAmount does. It returns the cell
// without it (trimmed, with a trailing sign moved to the front), the token as
// written ("$", "EUR"), and its canonical form: the ISO 4217 code for a known
// symbol or code ("€" and "EUR" both give "EUR"), or the symbol itself when
// several currencies share it ("$", "¥"). The remainder is not validated as a number.
func SplitCurrency(cell string) (rest, raw, currency string) {
	cell = strings.TrimSpace(cell)
	if cell == "" || plainEdges(cell) {
		return cell, "", ""
	}
	rest, raw = splitCurrency(cell)
	return rest, raw, canonicalOf(raw)
}

// stripLeadingToken handles "$45", "-$45", "(€45)", "EUR 12,00", "$ -45".
func stripLeadingToken(s string) (rest, raw string, ok bool) {
	i := 0
	for i < len(s) && strings.IndexByte("-+( \t", s[i]) >= 0 {
		i++
	}
	n := matchPrefixToken(s[i:])
	if n == 0 {
		return "", "", false
	}
	head := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s[:i])
	return head + strings.TrimSpace(s[i+n:]), s[i : i+n], true
}

// stripTrailingToken handles "45 €", "-45,00 €", "12.00 EUR", "(45 €)".
func stripTrailingToken(s string) (rest, raw string, ok bool) {
	end := len(s)
	for end > 0 && strings.IndexByte(")-+ \t", s[end-1]) >= 0 {
		end--
	}
	n := matchSuffixToken(s[:end])
	if n == 0 {
		return "", "", false
	}
	tail := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s[end:])
	return strings.TrimSpace(s[:end-n]) + tail, s[end-n : end], true
}

// matchPrefixToken returns the byte length of the currency symbol or ISO code
// s starts with, or 0.
func matchPrefixToken(s string) int {
	for _, sym := range currencySymbols {
		if strings.HasPrefix(s, sym.symbol) {
			return len(sym.symbol)
		}
	}
	if len(s) >= 3 && isUpperAlpha3(s[:3]) && (len(s) == 3 || !isLetter(s[3])) {
		if config.IsCurrencyCode(s[:3]) {
			return 3
		}
	}
	return 0
}

// matchSuffixToken returns the byte length of the currency symbol or ISO code
// s ends with, or 0.
func matchSuffixToken(s string) int {
	for _, sym := range currencySymbols {
		if strings.HasSuffix(s, sym.symbol) {
			return len(sym.symbol)
		}
	}
	if len(s) >= 3 && isUpperAlpha3(s[len(s)-3:]) && (len(s) == 3 || !isLetter(s[len(s)-4])) {
		if config.IsCurrencyCode(s[len(s)-3:]) {
			return 3
		}
	}
	return 0
}

// canonicalOf maps a token as written to its canonical form: the ISO 4217 code
// for a symbol that has one, otherwise the token itself.
func canonicalOf(raw string) string {
	for _, sym := range currencySymbols {
		if raw == sym.symbol && sym.iso != "" {
			return sym.iso
		}
	}
	return raw
}

func isLetter(b byte) bool { return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') }

func isUpperAlpha3(s string) bool {
	return len(s) == 3 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' && s[2] >= 'A' && s[2] <= 'Z'
}

// moveTrailingSign rewrites "45.00-" as "-45.00". A cell that already has a
// leading sign or parenthesis keeps its trailing sign, so the numeric parser
// rejects "-45.00-" as two signs.
func moveTrailingSign(s string) string {
	n := len(s)
	if n < 2 || (s[n-1] != '-' && s[n-1] != '+') {
		return s
	}
	switch s[0] {
	case '-', '+', '(':
		return s
	}
	return s[n-1:] + s[:n-1]
}

// MixedCurrencyError reports a source amount column that carries more than one
// currency, for example "$" on one row and "€" on another. The CLI maps it to
// the INPUT_MIXED_CURRENCY diagnostic.
type MixedCurrencyError struct {
	// Source is the configured source name.
	Source string
	// File is the input path.
	File string
	// Column is the amount column that carried the second currency.
	Column string
	// Row is the 1-based physical row (header is row 1) with the second currency.
	Row int
	// First is the first currency seen in the source and FirstRow its row.
	First    string
	FirstRow int
	// Found is the currency on Row.
	Found string
}

func (e *MixedCurrencyError) Error() string {
	msg := fmt.Sprintf("%s: row %d: source %q: amount column %q mixes currencies: %s here, but %s at row %d",
		e.File, e.Row, e.Source, e.Column, e.Found, e.First, e.FirstRow)
	if symbol := e.SharedSymbol(); symbol != "" {
		msg += fmt.Sprintf("; %s is shared by several currencies, so parser.currency must say which one it is", symbol)
	}
	return msg
}

// SharedSymbol returns the symbol that stating parser.currency would settle:
// one that several currencies use, such as "$", next to the code of one of
// them. It returns "" when the two can only be different currencies.
func (e *MixedCurrencyError) SharedSymbol() string {
	for _, pair := range [][2]string{{e.First, e.Found}, {e.Found, e.First}} {
		if slices.Contains(sharedSymbols[pair[0]], pair[1]) {
			return pair[0]
		}
	}
	return ""
}
