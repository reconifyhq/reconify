package threeway

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/reconifyhq/reconify/engine/parser"
)

// decimalPlaces bounds the places of formatted quantities and unit prices.
const decimalPlaces = 6

var ratHundred = big.NewRat(100, 1)

// parseDecimal reads a plain decimal cell: an optional sign or parentheses,
// digits, the decimal separator, and the thousands separator.
func parseDecimal(cell, decimal, thousands string) (*big.Rat, error) {
	s := strings.TrimSpace(cell)
	if thousands != "" {
		s = strings.ReplaceAll(s, thousands, "")
	}
	if decimal != "" && decimal != "." {
		s = strings.ReplaceAll(s, decimal, ".")
	}
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = "-" + strings.TrimSpace(s[1:len(s)-1])
	}
	s = strings.ReplaceAll(s, " ", "")
	body := strings.TrimLeft(s, "+-")
	if body == "" || len(s)-len(body) > 1 || strings.Count(body, ".") > 1 || strings.Trim(body, "0123456789.") != "" || body == "." {
		return nil, fmt.Errorf("not a number: %q", cell)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("not a number: %q", cell)
	}
	return r, nil
}

// parseMoney reads a unit price or amount cell in major units and returns it
// in minor units, with the currency its symbol or code names, if any.
func parseMoney(cell, decimal, thousands string, multiplier int64, strict bool) (*big.Rat, string, error) {
	rest, currency := strings.TrimSpace(cell), ""
	if !strict {
		rest, _, currency = parser.SplitCurrency(cell)
	}
	r, err := parseDecimal(rest, decimal, thousands)
	if err != nil {
		return nil, "", fmt.Errorf("not an amount: %q", cell)
	}
	return r.Mul(r, new(big.Rat).SetInt64(multiplier)), currency, nil
}

// ratFromFloat converts a configured tolerance exactly as written.
func ratFromFloat(v float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'f', -1, 64))
	if !ok {
		return new(big.Rat)
	}
	return r
}

// formatRat writes r with at most places decimals, rounded half away from
// zero, without trailing zeros.
func formatRat(r *big.Rat, places int) string {
	if r == nil {
		return ""
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
	scaled := roundRat(new(big.Rat).Mul(r, new(big.Rat).SetInt(scale)))
	neg := scaled.Sign() < 0
	digits := new(big.Int).Abs(scaled).String()
	if len(digits) <= places {
		digits = strings.Repeat("0", places-len(digits)+1) + digits
	}
	intPart, frac := digits[:len(digits)-places], strings.TrimRight(digits[len(digits)-places:], "0")
	out := intPart
	if frac != "" {
		out += "." + frac
	}
	if neg && out != "0" {
		out = "-" + out
	}
	return out
}

func formatDecimal(r *big.Rat) string { return formatRat(r, decimalPlaces) }

// roundRat rounds r to the nearest integer, half away from zero.
func roundRat(r *big.Rat) *big.Int {
	num, den := new(big.Int).Set(r.Num()), r.Denom()
	neg := num.Sign() < 0
	num.Abs(num)
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Lsh(m, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q
}

var errMinorOverflow = errors.New("amount does not fit in 64-bit minor units")

// minorUnits rounds r to whole minor units.
func minorUnits(r *big.Rat) (int64, error) {
	q := roundRat(r)
	if !q.IsInt64() {
		return 0, errMinorOverflow
	}
	return q.Int64(), nil
}

func mul(a, b *big.Rat) *big.Rat { return new(big.Rat).Mul(a, b) }
func sub(a, b *big.Rat) *big.Rat { return new(big.Rat).Sub(a, b) }

// percentOf returns pct% of base.
func percentOf(base, pct *big.Rat) *big.Rat {
	return new(big.Rat).Quo(mul(new(big.Rat).Abs(base), pct), ratHundred)
}

func maxRat(a, b *big.Rat) *big.Rat {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

func addInt64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errMinorOverflow
	}
	return a + b, nil
}
