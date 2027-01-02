package explain

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/schemas"
)

type exception struct {
	typ   string
	data  any
	match *domain.MatchInfo
}

func buildExplanation(result domain.Result, topN int) (schemas.Explanation, error) {
	findings := []schemas.Finding{
		{Category: "matched", Count: result.Summary.MatchedCount},
		{Category: "unmatched_left", Count: result.Summary.UnmatchedLeft},
		{Category: "unmatched_right", Count: result.Summary.UnmatchedRight},
		{Category: "amount_diff", Count: result.Summary.AmountDiffCount},
		{Category: "timing_diff", Count: result.Summary.TimingDiffCount},
		{Category: "duplicates", Count: result.Summary.DuplicateCount},
		{Category: "grouped_matched", Count: result.Summary.GroupedMatchedCount},
		{Category: "grouped_amount_diff", Count: result.Summary.GroupedAmountDiffCount},
		{Category: "grouped_timing_diff", Count: result.Summary.GroupedTimingDiffCount},
		{Category: "many_to_many_matched", Count: result.Summary.ManyToManyMatchedCount},
		{Category: "many_to_many_amount_diff", Count: result.Summary.ManyToManyAmountDiffCount},
		{Category: "many_to_many_timing_diff", Count: result.Summary.ManyToManyTimingDiffCount},
		{Category: "ambiguous_group", Count: result.Summary.AmbiguousGroupCount},
	}

	exceptions := collectExceptions(result)
	if result.Summary.FinancialEffectMatchCount != 0 {
		findings = append(findings, schemas.Finding{Category: "financial_effect_match", Count: result.Summary.FinancialEffectMatchCount})
	}
	if result.Summary.FinancialEffectDiffCount != 0 {
		findings = append(findings, schemas.Finding{Category: "financial_effect_diff", Count: result.Summary.FinancialEffectDiffCount})
	}
	if result.Summary.FinancialUncheckedCount != 0 {
		findings = append(findings, schemas.Finding{Category: "financial_unchecked", Count: result.Summary.FinancialUncheckedCount})
	}
	if result.Summary.SettlementMatchCount != 0 {
		findings = append(findings, schemas.Finding{Category: "settlement_match", Count: result.Summary.SettlementMatchCount})
	}
	if result.Summary.SettlementDiffCount != 0 {
		findings = append(findings, schemas.Finding{Category: "settlement_diff", Count: result.Summary.SettlementDiffCount})
	}
	// Rows skipped under parser.on_row_error: skip never reached matching, so
	// a clean-looking result must still say data was left out. The rows
	// themselves are listed in summary.inputs[].skipped_rows.
	skipped, rounded, emptyCurrency := inputRowCounts(result.Summary)
	if skipped != 0 {
		findings = append(findings, schemas.Finding{Category: "skipped_rows", Count: skipped})
	}
	// Rounded amounts can match amounts they differ from, and a row without
	// a currency matches any currency, so a clean-looking result must say so.
	// The cells and counts are in summary.inputs.
	if rounded != 0 {
		findings = append(findings, schemas.Finding{Category: "rounded_rows", Count: rounded})
	}
	if emptyCurrency != 0 {
		findings = append(findings, schemas.Finding{Category: "empty_currency", Count: emptyCurrency})
	}
	// A stated balance that was rounded can hide or cause a small mismatch.
	if count := roundedBalanceCount(result.Summary); count != 0 {
		findings = append(findings, schemas.Finding{Category: "rounded_balance", Count: count})
	}
	// A source whose closing balance disagrees with opening + movement often
	// lost rows before matching ever saw them; the figures are in
	// summary.balances.
	if mismatched := balanceMismatchCount(result.Summary); mismatched != 0 {
		findings = append(findings, schemas.Finding{Category: "balance_mismatch", Count: mismatched})
	}
	total := exceptionCount(result, exceptions)
	if topN > len(exceptions) {
		topN = len(exceptions)
	}
	top := make([]schemas.Exception, 0, topN)
	for _, item := range exceptions[:topN] {
		data, err := objectData(item.data)
		if err != nil {
			return schemas.Explanation{}, err
		}
		top = append(top, schemas.Exception{Type: item.typ, Reason: matchReason(item.match), Data: data})
	}
	return schemas.Explanation{
		Schema:          schemas.ExplanationSchemaV1,
		Summary:         result.Summary,
		BySource:        result.BySource,
		Findings:        findings,
		Passes:          passFindings(result),
		TopExceptions:   top,
		ExceptionsTotal: total,
		Truncated:       total > len(top),
	}, nil
}

// inputRowCounts totals, over every input, the rows skipped because they
// failed to parse, the rows with a rounded amount, and the rows without a
// currency.
func inputRowCounts(summary domain.Summary) (skipped, rounded, emptyCurrency int) {
	for _, input := range summary.Inputs {
		skipped += input.RowsSkipped
		rounded += input.RowsRounded
		emptyCurrency += input.RowsWithoutCurrency
	}
	return skipped, rounded, emptyCurrency
}

// roundedBalanceCount counts the sources with a stated balance that was
// rounded to minor units.
func roundedBalanceCount(summary domain.Summary) int {
	total := 0
	for _, balance := range summary.Balances {
		if balance.OpeningRoundedFrom != "" || balance.ClosingRoundedFrom != "" {
			total++
		}
	}
	return total
}

// balanceMismatchCount counts the sources whose balance check failed.
func balanceMismatchCount(summary domain.Summary) int {
	total := 0
	for _, balance := range summary.Balances {
		if balance.Status == domain.BalanceDiff {
			total++
		}
	}
	return total
}

func collectExceptions(result domain.Result) []exception {
	items := make([]exception, 0)
	for _, value := range result.UnmatchedLeft {
		items = append(items, exception{"unmatched_left", value, nil})
	}
	for _, value := range result.UnmatchedRight {
		items = append(items, exception{"unmatched_right", value, nil})
	}
	for _, value := range result.AmountDiff {
		items = append(items, exception{"amount_diff", value, value.Match})
	}
	for _, value := range result.TimingDiff {
		items = append(items, exception{"timing_diff", value, value.Match})
	}
	for _, value := range result.Duplicates {
		items = append(items, exception{"duplicate", value, nil})
	}
	for _, value := range result.GroupedAmountDiff {
		items = append(items, exception{"grouped_amount_diff", value, value.Match})
	}
	for _, value := range result.GroupedTimingDiff {
		items = append(items, exception{"grouped_timing_diff", value, value.Match})
	}
	for _, value := range result.ManyToManyAmountDiff {
		items = append(items, exception{"many_to_many_amount_diff", value, value.Match})
	}
	for _, value := range result.ManyToManyTimingDiff {
		items = append(items, exception{"many_to_many_timing_diff", value, value.Match})
	}
	for _, value := range result.AmbiguousGroups {
		items = append(items, exception{"ambiguous_group", value, nil})
	}
	for _, value := range result.FinancialEffectDiffs {
		items = append(items, exception{"financial_effect_diff", value, nil})
	}
	for _, value := range result.SettlementDiffs {
		items = append(items, exception{"settlement_diff", value, nil})
	}
	return items
}

func exceptionCount(result domain.Result, events []exception) int {
	// Summary counts remain authoritative when result_mode suppressed event
	// payloads. For categories whose summary count is a row count (rather than
	// an event count), use the payload count when it is present.
	total := max(result.Summary.UnmatchedLeft, countType(events, "unmatched_left"))
	total += max(result.Summary.UnmatchedRight, countType(events, "unmatched_right"))
	total += max(result.Summary.AmountDiffCount, countType(events, "amount_diff"))
	total += max(result.Summary.TimingDiffCount, countType(events, "timing_diff"))
	total += max(result.Summary.GroupedAmountDiffCount, countType(events, "grouped_amount_diff"))
	total += max(result.Summary.GroupedTimingDiffCount, countType(events, "grouped_timing_diff"))
	total += max(result.Summary.ManyToManyAmountDiffCount, countType(events, "many_to_many_amount_diff"))
	total += max(result.Summary.ManyToManyTimingDiffCount, countType(events, "many_to_many_timing_diff"))
	duplicateEvents := countType(events, "duplicate")
	if duplicateEvents > 0 {
		total += duplicateEvents
	} else {
		total += boolCount(result.Summary.DuplicateCount)
	}
	total += max(result.Summary.AmbiguousGroupCount, countType(events, "ambiguous_group"))
	total += max(result.Summary.FinancialEffectDiffCount, countType(events, "financial_effect_diff"))
	total += max(result.Summary.SettlementDiffCount, countType(events, "settlement_diff"))
	if total == 0 {
		return len(events)
	}
	return total
}

func countType(events []exception, typ string) int {
	count := 0
	for _, event := range events {
		if event.typ == typ {
			count++
		}
	}
	return count
}

func max(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func boolCount(value int) int {
	if value > 0 {
		return 1
	}
	return 0
}

func objectData(value any) (map[string]interface{}, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var data map[string]interface{}
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// matchReason describes how a pass paired rows, for example
// "reference_one_to_one (pass 0) paired on reference, date; amount delta 250 minor units".
func matchReason(info *domain.MatchInfo) string {
	if info == nil {
		return ""
	}
	keys := "no shared key"
	if len(info.Keys) > 0 {
		keys = strings.Join(info.Keys, ", ")
	}
	reason := fmt.Sprintf("%s (pass %d) paired on %s", info.Pass, info.PassIndex, keys)
	var deltas []string
	if info.AmountDeltaMinor != 0 {
		deltas = append(deltas, fmt.Sprintf("amount delta %d minor units", info.AmountDeltaMinor))
	}
	if info.DateDeltaDays != 0 {
		deltas = append(deltas, fmt.Sprintf("date delta %d days", info.DateDeltaDays))
	}
	if info.Score != nil {
		deltas = append(deltas, fmt.Sprintf("name score %.2f", *info.Score))
	}
	if len(deltas) > 0 {
		reason += "; " + strings.Join(deltas, ", ")
	}
	return reason
}

// passFindings counts match and difference events per pass, ordered by
// pass index.
func passFindings(result domain.Result) []schemas.PassFinding {
	byIndex := map[int]*schemas.PassFinding{}
	add := func(info *domain.MatchInfo, kind string) {
		if info == nil {
			return
		}
		f := byIndex[info.PassIndex]
		if f == nil {
			f = &schemas.PassFinding{Pass: info.Pass, PassIndex: info.PassIndex}
			byIndex[info.PassIndex] = f
		}
		switch kind {
		case "matched":
			f.Matched++
		case "amount_diff":
			f.AmountDiff++
		case "timing_diff":
			f.TimingDiff++
		}
	}
	for _, v := range result.Matched {
		add(v.Match, "matched")
	}
	for _, v := range result.GroupedMatched {
		add(v.Match, "matched")
	}
	for _, v := range result.ManyToManyMatched {
		add(v.Match, "matched")
	}
	for _, v := range result.SubsetSumMatched {
		add(v.Match, "matched")
	}
	for _, v := range result.AmountDiff {
		add(v.Match, "amount_diff")
	}
	for _, v := range result.GroupedAmountDiff {
		add(v.Match, "amount_diff")
	}
	for _, v := range result.ManyToManyAmountDiff {
		add(v.Match, "amount_diff")
	}
	for _, v := range result.TimingDiff {
		add(v.Match, "timing_diff")
	}
	for _, v := range result.GroupedTimingDiff {
		add(v.Match, "timing_diff")
	}
	for _, v := range result.ManyToManyTimingDiff {
		add(v.Match, "timing_diff")
	}
	if len(byIndex) == 0 {
		return nil
	}
	findings := make([]schemas.PassFinding, 0, len(byIndex))
	for _, f := range byIndex {
		findings = append(findings, *f)
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].PassIndex < findings[j].PassIndex })
	return findings
}
