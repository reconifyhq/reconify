//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package output

import (
	"fmt"
	"strings"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// ---------------------------------------------------------------------------
// Table representation of grouped, many-to-many, and subset_sum events: one
// summary row per event. The type column reuses the ndjson event names. A side
// with several rows shows "N rights" / "N lefts" in its ID column and the
// summed amount in its amount column; the NOTE lists every right transaction
// ID so the group stays auditable, plus the diff when the event has one.
// ---------------------------------------------------------------------------

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (t *tableWriter) addGroupRow(typ string, lefts, rights []Transaction, note string) {
	row := tableRow{typ: typ, note: note}
	if len(lefts) == 1 {
		row.leftID = lefts[0].ID
		row.leftDt = lefts[0].Date.Format("2006-01-02")
		row.leftRef = lefts[0].Reference
	} else if len(lefts) > 1 {
		row.leftID = plural(len(lefts), "left")
		row.leftRef = lefts[0].Reference
	}
	if len(lefts) > 0 {
		row.leftAmt = fmtI64(sumAmounts(lefts))
	}
	if len(rights) > 0 {
		row.rightID = plural(len(rights), "right")
		row.rightAmt = fmtI64(sumAmounts(rights))
	}
	t.rows = append(t.rows, row)
	t.maybeWarn()
}

func groupNote(rights []Transaction, extra ...string) string {
	parts := make([]string, 0, len(extra)+1)
	if len(rights) > 0 {
		parts = append(parts, "rights="+joinIDs(rights))
	}
	return strings.Join(append(parts, extra...), " ")
}

// GroupedEventWriter implementation.

func (t *tableWriter) WriteGroupedMatch(p GroupedMatchedPair) error {
	t.addGroupRow(eventGroupedMatch, oneLeft(p.Left), p.Rights, groupNote(p.Rights))
	return nil
}

func (t *tableWriter) WriteGroupedAmountDiff(p GroupedAmountDiffPair) error {
	t.addGroupRow(keyGroupedAmountDiff, oneLeft(p.Left), p.Rights, groupNote(p.Rights, "diff="+fmtI64(p.DiffMinor)))
	return nil
}

func (t *tableWriter) WriteGroupedTimingDiff(p GroupedTimingDiffPair) error {
	t.addGroupRow(keyGroupedTimingDiff, oneLeft(p.Left), p.Rights, groupNote(p.Rights, "days="+fmtInt(p.DaysDiff)))
	return nil
}

func (t *tableWriter) WriteAmbiguousGroup(p AmbiguousGroupPair) error {
	note := groupNote(p.Rights, "lefts="+joinIDs(p.LeftRows))
	if p.Reason != "" {
		note += " reason=" + p.Reason
	}
	t.addGroupRow(eventAmbiguousGroup, p.LeftRows, p.Rights, note)
	return nil
}

// ManyToManyEventWriter implementation.

func (t *tableWriter) WriteManyToManyMatch(p ManyToManyMatchedPair) error {
	t.addGroupRow(eventManyToManyMatch, p.Lefts, p.Rights, groupNote(p.Rights, "lefts="+joinIDs(p.Lefts)))
	return nil
}

func (t *tableWriter) WriteManyToManyAmountDiff(p ManyToManyAmountDiffPair) error {
	t.addGroupRow(keyManyToManyAmountDiff, p.Lefts, p.Rights, groupNote(p.Rights, "lefts="+joinIDs(p.Lefts), "diff="+fmtI64(p.DiffMinor)))
	return nil
}

func (t *tableWriter) WriteManyToManyTimingDiff(p ManyToManyTimingDiffPair) error {
	t.addGroupRow(keyManyToManyTimingDiff, p.Lefts, p.Rights, groupNote(p.Rights, "lefts="+joinIDs(p.Lefts), "days="+fmtInt(p.DaysDiff)))
	return nil
}

// SubsetSumEventWriter implementation.

func (t *tableWriter) WriteSubsetSumMatch(p SubsetSumMatchedPair) error {
	t.addGroupRow(eventSubsetSumMatch, oneLeft(p.Left), p.Rights, groupNote(p.Rights))
	return nil
}

func (t *tableWriter) WriteSubsetSumAmbiguous(p SubsetSumAmbiguousPair) error {
	t.addGroupRow(eventSubsetSumAmbiguous, oneLeft(p.Left), nil, "")
	row := &t.rows[len(t.rows)-1]
	row.rightID = plural(len(p.Alternatives), "alternative")
	reason := p.Reason
	if p.AlternativesTruncated {
		reason += ",alternatives_truncated"
	}
	row.note = "alternatives=" + joinAlternatives(p.Alternatives) + " reason=" + reason
	return nil
}

func (t *tableWriter) WriteSubsetSumSkipped(p SubsetSumSkippedPair) error {
	t.addGroupRow(eventSubsetSumSkipped, oneLeft(p.Left), nil, "reason="+p.Reason)
	return nil
}
