//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/config"
)

// ParseAmount parses an amount string to int64 minor units using the given
// decimal separator, thousands separator, and minor-unit multiplier. It is
// exported so callers outside this package (such as file profiling) can
// probe candidate amount formats without a full ParserCfg/source mapping.
//
// One leading or trailing currency symbol or ISO 4217 code is accepted and
// ignored; use ParseAmountCurrency to learn which one was present.
func ParseAmount(s string, decimal string, thousands string, multiplier int64) (int64, error) {
	v, _, err := parseAmountCurrency(s, decimal, thousands, multiplier, false)
	return v, err
}

// ParseAmountCurrency is ParseAmount that also reports the currency token that
// was stripped from the cell: the ISO 4217 code for a known symbol or code
// ("$" and "USD" both report "USD"), the symbol itself when it has no single
// code (such as "¥"), or "" when the cell carried none. With strict set, no
// token is stripped and a cell carrying one fails to parse, which is the
// behavior of parser.strict_amounts.
func ParseAmountCurrency(s string, decimal string, thousands string, multiplier int64, strict bool) (int64, string, error) {
	return parseAmountCurrency(s, decimal, thousands, multiplier, strict)
}

// parseAmount parses an amount string to int64 minor units, ignoring any
// currency token.
func parseAmount(s string, decimal string, thousands string, multiplier int64) (int64, error) {
	v, _, err := parseAmountCurrency(s, decimal, thousands, multiplier, false)
	return v, err
}

// parseAmountCurrency removes a currency token (unless strict), removes the
// thousands separator, normalizes the decimal separator to ".", then parses
// using integer/string arithmetic (no float64 round-trip) to avoid precision
// loss on large or high-precision amounts.
//
// Hot path: the currency check looks only at the first and last byte of the
// trimmed cell (past one sign or parenthesis). A plain numeric cell never
// enters stripCurrency; see plainEdges.
func parseAmountCurrency(s string, decimal string, thousands string, multiplier int64, strict bool) (int64, string, error) {
	s = strings.TrimSpace(s)

	var currency string
	// Digit at both ends (byte wraparound makes each a single compare) is the
	// overwhelmingly common case and skips every other check.
	if n := len(s); n > 0 && !strict && (s[0]-'0' > 9 || s[n-1]-'0' > 9) && !plainEdges(s) {
		s, currency = stripCurrency(s)
	}

	// Remove thousands separator
	if thousands != "" {
		s = strings.ReplaceAll(s, thousands, "")
	}

	// Normalize decimal separator
	if decimal != "." && decimal != "" {
		s = strings.ReplaceAll(s, decimal, ".")
	}

	// Handle parentheses for negative amounts: (1234.56) -> -1234.56
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = "-" + s[1:len(s)-1]
	}

	// Remove any spaces that might remain
	s = strings.TrimSpace(s)

	if s == "" {
		return 0, "", fmt.Errorf("not a number: %q", s)
	}

	negative := false
	switch s[0] {
	case '-':
		negative = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, "", fmt.Errorf("not a number: %q", s)
	}

	intPart, fracPart := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, fracPart = s[:i], s[i+1:]
		if strings.ContainsRune(fracPart, '.') {
			return 0, "", fmt.Errorf("not a number: %q", s)
		}
	}
	if intPart == "" {
		intPart = "0"
	}
	if len(fracPart) > 18 {
		return 0, "", fmt.Errorf("not a number: %q", s)
	}

	if multiplier <= 0 {
		return 0, "", fmt.Errorf("invalid multiplier: %d", multiplier)
	}

	intVal, err := strconv.ParseUint(intPart, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, "", fmt.Errorf("amount overflow: %q", s)
		}
		return 0, "", fmt.Errorf("not a number: %q", s)
	}

	var fracScaled uint64
	if fracPart != "" {
		fracVal, err := strconv.ParseUint(fracPart, 10, 64)
		if err != nil {
			return 0, "", fmt.Errorf("not a number: %q", s)
		}
		denom := uint64(1)
		for i := 0; i < len(fracPart); i++ {
			denom *= 10
		}
		// fracVal*multiplier can exceed int64 (e.g. 18 fractional digits with a
		// multiplier >= 100), so do the multiply/divide as a 128-bit operation via
		// math/bits rather than int64 arithmetic that would silently wrap. The true
		// quotient is always < multiplier (fracVal < denom by construction), so it
		// fits safely back into int64/uint64 once divided.
		hi, lo := bits.Mul64(fracVal, uint64(multiplier))
		q, r := bits.Div64(hi, lo, denom)
		if 2*r >= denom {
			q++
		}
		if q > uint64(math.MaxInt64) {
			return 0, "", fmt.Errorf("amount overflow: %q", s)
		}
		fracScaled = q
	}

	// Keep the magnitude unsigned until the final conversion. This allows the
	// negative side to represent exactly one more unit than the positive side
	// (math.MinInt64) without ever overflowing a signed intermediate.
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	hi, lo := bits.Mul64(intVal, uint64(multiplier))
	if hi != 0 || lo > limit-fracScaled {
		return 0, "", fmt.Errorf("amount overflow: %q", s)
	}
	magnitude := lo + fracScaled
	if negative {
		if magnitude == uint64(math.MaxInt64)+1 {
			return math.MinInt64, currency, nil
		}
		return -int64(magnitude), currency, nil // #nosec G115 -- magnitude is <= MaxInt64 after the MinInt64 case above.
	}
	return int64(magnitude), currency, nil // #nosec G115 -- magnitude is bounded by MaxInt64 above.
}

// ParseSplitAmount combines ledger-style debit and credit cell values into one
// signed amount in minor units. Each row must fill exactly one side: an empty
// or zero cell on the other side is allowed, two non-zero sides or two empty
// cells are errors. The result is debit - credit, or credit - debit when sign
// is config.AmountSignCreditPositive.
func ParseSplitAmount(debit, credit, sign, decimal, thousands string, multiplier int64) (int64, error) {
	v, _, _, err := ParseSplitAmountCurrency(debit, credit, sign, decimal, thousands, multiplier, false)
	return v, err
}

// ParseSplitAmountCurrency is ParseSplitAmount that also reports the currency
// token carried by the debit and credit cells ("" for a cell without one).
// strict disables currency stripping as in ParseAmountCurrency.
func ParseSplitAmountCurrency(debit, credit, sign, decimal, thousands string, multiplier int64, strict bool) (amount int64, debitCurrency, creditCurrency string, err error) {
	debit, credit = strings.TrimSpace(debit), strings.TrimSpace(credit)
	if debit == "" && credit == "" {
		return 0, "", "", errors.New("debit and credit are both empty")
	}
	var debitMinor, creditMinor int64
	if debit != "" {
		v, cur, err := parseAmountCurrency(debit, decimal, thousands, multiplier, strict)
		if err != nil {
			return 0, "", "", fmt.Errorf("debit %q: %w", debit, err)
		}
		debitMinor, debitCurrency = v, cur
	}
	if credit != "" {
		v, cur, err := parseAmountCurrency(credit, decimal, thousands, multiplier, strict)
		if err != nil {
			return 0, "", "", fmt.Errorf("credit %q: %w", credit, err)
		}
		creditMinor, creditCurrency = v, cur
	}
	if debitMinor != 0 && creditMinor != 0 {
		return 0, "", "", fmt.Errorf("debit %q and credit %q are both non-zero; expected one side per row", debit, credit)
	}
	if sign == config.AmountSignCreditPositive {
		debitMinor, creditMinor = creditMinor, debitMinor
	}
	if creditMinor == math.MinInt64 {
		return 0, "", "", errors.New("amount overflow: negating the subtracted side")
	}
	return debitMinor - creditMinor, debitCurrency, creditCurrency, nil
}
