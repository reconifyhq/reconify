package profile

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

const (
	typeDate    = "date"
	typeAmount  = "amount"
	typeInteger = "integer"
	typeBoolean = "boolean"
	typeText    = "text"
	typeEmpty   = "empty"
)

// ambiguityThreshold mirrors the AP-6 confidence-lead language ("a >= 0.10
// confidence lead over the next-best candidate"), reused here only as a
// descriptive flag: AP-5 profiles facts, it never gates or decides a mapping.
const ambiguityThreshold = 0.10

// dateLayouts are tried in priority order; ties in match rate keep this order
// for date_layout, but a tie is reported as date_layout_candidates and makes
// the column ambiguous, because two layouts that read every value give two
// different dates for most of them (01/02/2006 against 02/01/2006).
var dateLayouts = []string{
	"2006-01-02",
	time.RFC3339,
	"2006-01-02 15:04:05",
	"01/02/2006",
	"02/01/2006",
	"01/02/2006 15:04:05",
	"Jan 2, 2006",
	"02-Jan-2006",
	"20060102",
}

type amountFormatCombo struct {
	decimal   string
	thousands string
}

// amountCombos are tried in priority order; ties in match rate keep this order.
var amountCombos = []amountFormatCombo{
	{decimal: ".", thousands: ","},
	{decimal: ",", thousands: "."},
	{decimal: ",", thousands: " "},
	{decimal: ".", thousands: ""},
	{decimal: ",", thousands: ""},
}

var booleanTokens = map[string]struct{}{
	"true": {}, "false": {}, "yes": {}, "no": {}, "0": {}, "1": {},
}

type classification struct {
	inferredType   string
	ambiguous      bool
	candidates     []schemas.TypeCandidate
	dateLayout     string
	dateCandidates []schemas.DateLayoutCandidate
	amountFormat   *schemas.AmountFormat
}

// observeValue applies every type-candidate probe to one non-empty value and
// updates the running counters. It is called once per value as rows stream
// past, so classify never needs to retain or re-scan raw values.
func (s *columnStats) observeValue(v string) {
	trimmed := strings.TrimSpace(v)

	for i, layout := range dateLayouts {
		if _, err := time.Parse(layout, trimmed); err == nil {
			s.dateMatches[i]++
		}
	}

	stripped, rawCurrency, currency := parser.SplitCurrency(trimmed)
	for i, combo := range amountCombos {
		if !plausibleGrouping(stripped, combo) {
			continue
		}
		if _, err := parser.ParseAmount(stripped, combo.decimal, combo.thousands, 1); err == nil {
			s.amountMatches[i]++
		}
	}

	if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		s.intMatches++
	}

	if _, ok := booleanTokens[strings.ToLower(trimmed)]; ok {
		s.boolMatches++
	}

	if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") {
		s.sawParenNegative = true
	}

	if currency != "" {
		s.currencyRows++
		switch {
		case s.currency == "":
			s.currency, s.currencySymbol = currency, rawCurrency
		case s.currency != currency:
			s.mixedCurrency = true
		}
	}
}

// classify ranks type candidates for a column from its accumulated match
// counters. s.nonEmpty must be > 0 (callers report the all-empty case as
// "empty" before calling classify).
func classify(s *columnStats) classification {
	dateConf, dateLayout, dateCandidates := bestDateLayout(s.dateMatches, s.nonEmpty)
	amountConf, amountFmt := bestAmountFormat(s)
	intConf := float64(s.intMatches) / float64(s.nonEmpty)
	boolConf := float64(s.boolMatches) / float64(s.nonEmpty)

	best := dateConf
	for _, c := range []float64{amountConf, intConf, boolConf} {
		if c > best {
			best = c
		}
	}
	textConf := 1 - best
	if textConf < 0 {
		textConf = 0
	}

	candidates := []schemas.TypeCandidate{
		{Type: typeDate, Confidence: round2(dateConf)},
		{Type: typeAmount, Confidence: round2(amountConf)},
		{Type: typeInteger, Confidence: round2(intConf)},
		{Type: typeBoolean, Confidence: round2(boolConf)},
		{Type: typeText, Confidence: round2(textConf)},
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Confidence > candidates[j].Confidence
	})

	ambiguous := len(candidates) > 1 && candidates[0].Confidence-candidates[1].Confidence < ambiguityThreshold

	result := classification{
		inferredType: candidates[0].Type,
		ambiguous:    ambiguous,
		candidates:   candidates,
	}
	if result.inferredType == typeDate {
		result.dateLayout = dateLayout
		if len(dateCandidates) > 1 {
			result.ambiguous = true
			result.dateCandidates = dateCandidates
		}
	}
	if result.inferredType == typeAmount {
		result.amountFormat = amountFmt
	}
	return result
}

// bestDateLayout returns the highest layout match rate, the first layout in
// priority order that reaches it, and every layout that does. Only an exact
// tie in matched values counts: one value with a day above 12 parses under
// 02/01/2006 alone, which settles the reading.
func bestDateLayout(matches []int, nonEmpty int) (float64, string, []schemas.DateLayoutCandidate) {
	best := 0
	for _, n := range matches {
		best = max(best, n)
	}
	if best == 0 {
		return 0, "", nil
	}
	conf := float64(best) / float64(nonEmpty)
	var tied []schemas.DateLayoutCandidate
	for i, layout := range dateLayouts {
		if matches[i] == best {
			tied = append(tied, schemas.DateLayoutCandidate{Layout: layout, Confidence: round2(conf)})
		}
	}
	return conf, tied[0].Layout, tied
}

func bestAmountFormat(s *columnStats) (float64, *schemas.AmountFormat) {
	bestConf := 0.0
	var bestCombo amountFormatCombo
	for i, combo := range amountCombos {
		conf := float64(s.amountMatches[i]) / float64(s.nonEmpty)
		if conf > bestConf {
			bestConf = conf
			bestCombo = combo
		}
	}
	if bestConf == 0 {
		return 0, nil
	}
	format := &schemas.AmountFormat{
		Decimal:               bestCombo.decimal,
		Thousands:             bestCombo.thousands,
		CurrencySymbol:        s.currencySymbol,
		ParenthesizedNegative: s.sawParenNegative,
		MixedCurrency:         s.mixedCurrency,
	}
	// The source currency is only reported when every non-empty value carries
	// the same symbol or code; a partial or mixed column proves nothing.
	if !s.mixedCurrency && s.currencyRows == s.nonEmpty {
		format.Currency = s.currency
	}
	return bestConf, format
}

// plausibleGrouping reports whether v uses combo's thousands separator the
// way a formatted number does: only in the integer part, splitting it into a
// leading group of 1-3 digits followed by groups of exactly 3. ParseAmount
// itself strips the separator wherever it appears, so without this check the
// French "1234,56" would also match {decimal ".", thousands ","} and be read
// as 123456.
func plausibleGrouping(v string, combo amountFormatCombo) bool {
	if combo.thousands == "" {
		return true
	}
	v = strings.TrimSuffix(strings.TrimLeft(v, "-+("), ")")
	intPart, fracPart := v, ""
	if i := strings.Index(v, combo.decimal); i >= 0 {
		intPart, fracPart = v[:i], v[i+len(combo.decimal):]
	}
	if strings.Contains(fracPart, combo.thousands) {
		return false
	}
	groups := strings.Split(intPart, combo.thousands)
	if len(groups) == 1 {
		return true
	}
	if len(groups[0]) < 1 || len(groups[0]) > 3 {
		return false
	}
	for _, group := range groups[1:] {
		if len(group) != 3 {
			return false
		}
	}
	return true
}

func round2(f float64) float64 {
	return math.Round(f*100) / 100
}
