//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package matching

import (
	"math"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// EffectivePasses returns the pass pipeline a pair runs: its configured
// passes, or the implicit reference pass followed by the name-token pass
// when name_mode is tokens.
func EffectivePasses(pair config.Pair) []config.PassConfig {
	if len(pair.Passes) > 0 {
		return pair.Passes
	}
	passes := []config.PassConfig{{Type: config.PassTypeReferenceOneToOne}}
	if pair.NameMode == "tokens" {
		passes = append(passes, config.PassConfig{Type: config.PassTypeNameTokensOneToOne})
	}
	return passes
}

// PassContext describes one pass of a pipeline so its pairs can be explained.
type PassContext struct {
	Type       string
	Index      int
	GroupBy    string
	Tolerance  int64
	WindowDays int
}

// NewPassContext describes pass index of pair's effective pipeline.
func NewPassContext(pair config.Pair, index int, tolerance int64, windowDays int) PassContext {
	pass := EffectivePasses(pair)[index]
	pc := PassContext{Type: pass.Type, Index: index, Tolerance: tolerance, WindowDays: windowDays}
	switch pass.Type {
	case config.PassTypeOneToMany, config.PassTypeManyToMany:
		pc.GroupBy = pass.ResolvedGroupBy()
	case config.PassTypeSubsetSum:
		pc.GroupBy = pass.GroupBy // optional scoping key; empty means none
	}
	return pc
}

// PassContextFor describes the first pass of passType in pair's pipeline.
// Streaming backends run each one-to-one pass type at most once.
func PassContextFor(pair config.Pair, passType string, tolerance int64, windowDays int) PassContext {
	for i, pass := range EffectivePasses(pair) {
		if pass.Type == passType {
			return NewPassContext(pair, i, tolerance, windowDays)
		}
	}
	return PassContext{Type: passType, Index: -1, Tolerance: tolerance, WindowDays: windowDays}
}

// OneToOne explains a one-to-one pair.
func (pc PassContext) OneToOne(left, right Transaction) *MatchInfo {
	return pc.describe([]Transaction{left}, []Transaction{right})
}

// Group explains a grouped (1:N, N:M, or subset-sum) pair.
func (pc PassContext) Group(lefts, rights []Transaction) *MatchInfo {
	return pc.describe(lefts, rights)
}

func (pc PassContext) describe(lefts, rights []Transaction) *MatchInfo {
	info := &MatchInfo{Pass: pc.Type, PassIndex: pc.Index, Keys: []string{}}
	switch pc.Type {
	case config.PassTypeReferenceOneToOne:
		info.Keys = append(info.Keys, config.GroupByReference)
	case config.PassTypeNameTokensOneToOne:
		info.Keys = append(info.Keys, config.GroupByName)
		if len(lefts) == 1 && len(rights) == 1 {
			score := roundScore(TokenOverlap(Tokenize(lefts[0].Name), Tokenize(rights[0].Name)))
			info.Score = &score
		}
	case config.PassTypeOneToMany, config.PassTypeManyToMany:
		info.Keys = append(info.Keys, pc.GroupBy)
	case config.PassTypeSubsetSum:
		if pc.GroupBy != "" {
			info.Keys = append(info.Keys, pc.GroupBy)
		}
	}
	info.AmountDeltaMinor = sumTransactions(lefts) - sumTransactions(rights)
	info.DateDeltaDays = maxCrossSideDaysDiff(lefts, rights)
	if pc.Type == config.PassTypeAmountDateOneToOne {
		delta := calendarDay(lefts[0].Date) - calendarDay(rights[0].Date)
		info.DateDeltaDays = int(abs64(delta))
	}
	if abs64(info.AmountDeltaMinor) <= pc.Tolerance {
		info.Keys = append(info.Keys, "amount")
	}
	if info.DateDeltaDays == 0 || (pc.WindowDays > 0 && info.DateDeltaDays <= pc.WindowDays) {
		info.Keys = append(info.Keys, "date")
	}
	if sharedCurrency(lefts, rights) {
		info.Keys = append(info.Keys, "currency")
	}
	return info
}

// roundScore keeps four decimals so scores serialize identically everywhere.
func roundScore(v float64) float64 { return math.Round(v*10000) / 10000 }

func sharedCurrency(lefts, rights []Transaction) bool {
	currency := ""
	for _, group := range [][]Transaction{lefts, rights} {
		for _, tx := range group {
			if tx.Currency == "" || (currency != "" && tx.Currency != currency) {
				return false
			}
			currency = tx.Currency
		}
	}
	return currency != ""
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// ResultMark records how many pairs of each kind a Result held, so the pairs
// a pass appends can be annotated afterwards.
type ResultMark struct {
	matched, amountDiff, timingDiff                int
	grouped, groupedAmountDiff, groupedTimingDiff  int
	manyToMany, manyToManyAmount, manyToManyTiming int
	subsetSum, subsetSumAmbiguous                  int
}

// MarkResult snapshots the pair counts of result.
func MarkResult(result *Result) ResultMark {
	return ResultMark{
		matched: len(result.Matched), amountDiff: len(result.AmountDiff), timingDiff: len(result.TimingDiff),
		grouped: len(result.GroupedMatched), groupedAmountDiff: len(result.GroupedAmountDiff), groupedTimingDiff: len(result.GroupedTimingDiff),
		manyToMany: len(result.ManyToManyMatched), manyToManyAmount: len(result.ManyToManyAmountDiff), manyToManyTiming: len(result.ManyToManyTimingDiff),
		subsetSum: len(result.SubsetSumMatched), subsetSumAmbiguous: len(result.SubsetSumAmbiguous),
	}
}

// AnnotateSince attaches pc's MatchInfo to every pair appended to result
// after mark was taken.
func (pc PassContext) AnnotateSince(result *Result, mark ResultMark) {
	for i := mark.matched; i < len(result.Matched); i++ {
		result.Matched[i].Match = pc.OneToOne(result.Matched[i].Left, result.Matched[i].Right)
	}
	for i := mark.amountDiff; i < len(result.AmountDiff); i++ {
		result.AmountDiff[i].Match = pc.OneToOne(result.AmountDiff[i].Left, result.AmountDiff[i].Right)
	}
	for i := mark.timingDiff; i < len(result.TimingDiff); i++ {
		result.TimingDiff[i].Match = pc.OneToOne(result.TimingDiff[i].Left, result.TimingDiff[i].Right)
	}
	for i := mark.grouped; i < len(result.GroupedMatched); i++ {
		p := &result.GroupedMatched[i]
		p.Match = pc.Group([]Transaction{p.Left}, p.Rights)
	}
	for i := mark.groupedAmountDiff; i < len(result.GroupedAmountDiff); i++ {
		p := &result.GroupedAmountDiff[i]
		p.Match = pc.Group([]Transaction{p.Left}, p.Rights)
	}
	for i := mark.groupedTimingDiff; i < len(result.GroupedTimingDiff); i++ {
		p := &result.GroupedTimingDiff[i]
		p.Match = pc.Group([]Transaction{p.Left}, p.Rights)
	}
	for i := mark.manyToMany; i < len(result.ManyToManyMatched); i++ {
		p := &result.ManyToManyMatched[i]
		p.Match = pc.Group(p.Lefts, p.Rights)
	}
	for i := mark.manyToManyAmount; i < len(result.ManyToManyAmountDiff); i++ {
		p := &result.ManyToManyAmountDiff[i]
		p.Match = pc.Group(p.Lefts, p.Rights)
	}
	for i := mark.manyToManyTiming; i < len(result.ManyToManyTimingDiff); i++ {
		p := &result.ManyToManyTimingDiff[i]
		p.Match = pc.Group(p.Lefts, p.Rights)
	}
	for i := mark.subsetSum; i < len(result.SubsetSumMatched); i++ {
		p := &result.SubsetSumMatched[i]
		p.Match = pc.Group([]Transaction{p.Left}, p.Rights)
	}
	for i := mark.subsetSumAmbiguous; i < len(result.SubsetSumAmbiguous); i++ {
		p := &result.SubsetSumAmbiguous[i]
		p.AlternativeMatches = make([]*MatchInfo, len(p.Alternatives))
		for j, alt := range p.Alternatives {
			p.AlternativeMatches[j] = pc.Group([]Transaction{p.Left}, alt)
		}
	}
}
