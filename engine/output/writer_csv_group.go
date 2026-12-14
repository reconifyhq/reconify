//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"strings"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// ---------------------------------------------------------------------------
// CSV representation of grouped, many-to-many, and subset_sum events.
//
// One row per event; the type column reuses the ndjson event names
// (grouped_match, grouped_amount_diff, grouped_timing_diff, ambiguous_group,
// many_to_many_match, many_to_many_amount_diff, many_to_many_timing_diff,
// subset_sum_match, subset_sum_ambiguous, subset_sum_skipped).
//
// Existing columns keep their meaning: left_* describes a single left row and
// is filled only when the event has exactly one (grouped and subset_sum
// events); the right_* single-row columns are always empty for group events,
// because a group has several right rows. diff_minor and days_diff carry the
// event's difference exactly as for one-to-one diffs.
//
// The trailing group columns identify the whole group:
//
//	group_key          value of the pass's grouping key (empty when the pass has none)
//	left_count         number of left rows
//	right_count        number of right rows (distinct rows across alternatives)
//	left_ids           left transaction IDs joined with ";" in engine order
//	right_ids          right transaction IDs joined with ";"; for
//	                   subset_sum_ambiguous, alternatives are separated by "|"
//	left_total_minor   sum of left amounts
//	right_total_minor  sum of right amounts (empty for subset_sum_ambiguous)
//	group_reason       amount/date ambiguity or subset_sum reason (multiple_subsets, candidate_limit_exceeded,
//	                   timeout; ",alternatives_truncated" is appended when cut off)
//	alternative_count  number of alternative subsets (subset_sum_ambiguous only)
// ---------------------------------------------------------------------------

const (
	csvIDSeparator          = ";"
	csvAlternativeSeparator = "|"
)

func sumAmounts(txns []Transaction) int64 {
	var total int64
	for _, tx := range txns {
		total += tx.Amount
	}
	return total
}

func joinIDs(txns []Transaction) string {
	ids := make([]string, len(txns))
	for i, tx := range txns {
		ids[i] = tx.ID
	}
	return strings.Join(ids, csvIDSeparator)
}

// groupKeyValue resolves the value of the pass's grouping key for a group. The
// first entry of Match.Keys names the selector (reference, name, group_key,
// settlement_key, or date); passes that agree only on amount and date have no
// grouping key and yield "".
func groupKeyValue(left Transaction, match *MatchInfo) string {
	if match == nil || len(match.Keys) == 0 {
		return ""
	}
	switch sel := match.Keys[0]; sel {
	case "reference", "name", "group_key", "settlement_key", "date":
		return left.KeyFor(sel)
	}
	return ""
}

// groupRow starts a group event row with the sanitised counts, IDs, and totals.
func groupRow(typ, key string, lefts, rights []Transaction) []string {
	row := emptyRow(typ)
	row[csvGroup] = SanitizeCSVField(key)
	row[csvGroup+1] = fmtInt(len(lefts))
	row[csvGroup+2] = fmtInt(len(rights))
	row[csvGroup+3] = SanitizeCSVField(joinIDs(lefts))
	row[csvGroup+4] = SanitizeCSVField(joinIDs(rights))
	row[csvGroup+5] = fmtI64(sumAmounts(lefts))
	row[csvGroup+6] = fmtI64(sumAmounts(rights))
	return row
}

func (c *csvWriter) writeGroupRow(row []string) error {
	if err := c.writeHeader(); err != nil {
		return err
	}
	return c.w.Write(row)
}

func oneLeft(left Transaction) []Transaction { return []Transaction{left} }

func (c *csvWriter) groupedRow(typ string, left Transaction, rights []Transaction, match *MatchInfo) []string {
	row := groupRow(typ, groupKeyValue(left, match), oneLeft(left), rights)
	txLeft(row, left)
	return row
}

func (c *csvWriter) manyToManyRow(typ string, lefts, rights []Transaction, match *MatchInfo) []string {
	key := ""
	if len(lefts) > 0 {
		key = groupKeyValue(lefts[0], match)
	}
	return groupRow(typ, key, lefts, rights)
}

// GroupedEventWriter implementation.

func (c *csvWriter) WriteGroupedMatch(p GroupedMatchedPair) error {
	return c.writeGroupRow(c.groupedRow(eventGroupedMatch, p.Left, p.Rights, p.Match))
}

func (c *csvWriter) WriteGroupedAmountDiff(p GroupedAmountDiffPair) error {
	row := c.groupedRow(keyGroupedAmountDiff, p.Left, p.Rights, p.Match)
	row[13] = fmtI64(p.DiffMinor)
	return c.writeGroupRow(row)
}

func (c *csvWriter) WriteGroupedTimingDiff(p GroupedTimingDiffPair) error {
	row := c.groupedRow(keyGroupedTimingDiff, p.Left, p.Rights, p.Match)
	row[14] = fmtInt(p.DaysDiff)
	return c.writeGroupRow(row)
}

func (c *csvWriter) WriteAmbiguousGroup(p AmbiguousGroupPair) error {
	row := groupRow(eventAmbiguousGroup, p.Reference, p.LeftRows, p.Rights)
	row[csvGroup+7] = SanitizeCSVField(p.Reason)
	return c.writeGroupRow(row)
}

// ManyToManyEventWriter implementation.

func (c *csvWriter) WriteManyToManyMatch(p ManyToManyMatchedPair) error {
	return c.writeGroupRow(c.manyToManyRow(eventManyToManyMatch, p.Lefts, p.Rights, p.Match))
}

func (c *csvWriter) WriteManyToManyAmountDiff(p ManyToManyAmountDiffPair) error {
	row := c.manyToManyRow(keyManyToManyAmountDiff, p.Lefts, p.Rights, p.Match)
	row[13] = fmtI64(p.DiffMinor)
	return c.writeGroupRow(row)
}

func (c *csvWriter) WriteManyToManyTimingDiff(p ManyToManyTimingDiffPair) error {
	row := c.manyToManyRow(keyManyToManyTimingDiff, p.Lefts, p.Rights, p.Match)
	row[14] = fmtInt(p.DaysDiff)
	return c.writeGroupRow(row)
}

// SubsetSumEventWriter implementation.

func (c *csvWriter) WriteSubsetSumMatch(p SubsetSumMatchedPair) error {
	return c.writeGroupRow(c.groupedRow(eventSubsetSumMatch, p.Left, p.Rights, p.Match))
}

func (c *csvWriter) WriteSubsetSumAmbiguous(p SubsetSumAmbiguousPair) error {
	row := groupRow(eventSubsetSumAmbiguous, "", oneLeft(p.Left), nil)
	row[csvGroup+2] = fmtInt(distinctTransactions(p.Alternatives))
	row[csvGroup+4] = SanitizeCSVField(joinAlternatives(p.Alternatives))
	row[csvGroup+6] = ""
	row[csvGroup+7] = p.Reason
	if p.AlternativesTruncated {
		row[csvGroup+7] += ",alternatives_truncated"
	}
	row[csvGroup+8] = fmtInt(len(p.Alternatives))
	txLeft(row, p.Left)
	return c.writeGroupRow(row)
}

func (c *csvWriter) WriteSubsetSumSkipped(p SubsetSumSkippedPair) error {
	row := groupRow(eventSubsetSumSkipped, "", oneLeft(p.Left), nil)
	row[csvGroup+2] = "0"
	row[csvGroup+6] = ""
	row[csvGroup+7] = p.Reason
	txLeft(row, p.Left)
	return c.writeGroupRow(row)
}

func joinAlternatives(alternatives [][]Transaction) string {
	parts := make([]string, len(alternatives))
	for i, alt := range alternatives {
		parts[i] = joinIDs(alt)
	}
	return strings.Join(parts, csvAlternativeSeparator)
}

// distinctTransactions counts rows across alternatives by ID.
func distinctTransactions(alternatives [][]Transaction) int {
	seen := map[string]struct{}{}
	for _, alt := range alternatives {
		for _, tx := range alt {
			seen[tx.ID] = struct{}{}
		}
	}
	return len(seen)
}
