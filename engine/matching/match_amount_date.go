//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package matching

import (
	"math"
	"sort"
	"time"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// MatchByAmountDate matches isolated pairs in the candidate graph. Every
// connected component with competing rows is reported once for manual review.
func MatchByAmountDate(result *Result, left, right []Transaction, tolerance int64, windowDays int) ([]Transaction, []Transaction) {
	if len(left) == 0 || len(right) == 0 || tolerance < 0 || windowDays < 0 {
		return left, right
	}
	leftBuckets, leftKeys := amountDateBuckets(left)
	rightBuckets, rightKeys := amountDateBuckets(right)
	sort.Slice(rightKeys, func(i, j int) bool {
		a, b := rightKeys[i], rightKeys[j]
		if a.day != b.day {
			return a.day < b.day
		}
		return a.amount < b.amount
	})

	// Within a day, search by amount. Each bucket represents rows with the
	// same candidate set, so repeated identical rows do not multiply the work.
	byDay := make(map[int64][]amountDateKey)
	var days []int64
	for _, k := range rightKeys {
		if _, ok := byDay[k.day]; !ok {
			days = append(days, k.day)
		}
		byDay[k.day] = append(byDay[k.day], k)
	}

	link := make(amountDateLinks, len(left)+len(right))
	for i := range link {
		link[i] = -1
	}
	for _, k := range leftKeys {
		day := sort.Search(len(days), func(i int) bool { return days[i] >= k.day || k.day-days[i] <= int64(windowDays) })
		low, high := amountDateBounds(k.amount, tolerance)
		for ; day < len(days) && days[day]-k.day <= int64(windowDays); day++ {
			candidates := byDay[days[day]]
			start := sort.Search(len(candidates), func(i int) bool { return candidates[i].amount >= low })
			for _, candidate := range candidates[start:] {
				if candidate.amount > high {
					break
				}
				if k.hasRef && candidate.hasRef {
					continue
				}
				l, r := leftBuckets[k], rightBuckets[candidate]
				for _, i := range l[1:] {
					link.join(l[0], i)
				}
				for _, i := range r[1:] {
					link.join(len(left)+r[0], len(left)+i)
				}
				link.join(l[0], len(left)+r[0])
				// Once a bucket has a match, only its representative is needed.
				leftBuckets[k], rightBuckets[candidate] = l[:1], r[:1]
			}
		}
	}
	return collectAmountDateGroups(result, left, right, link)
}

type amountDateKey struct {
	day, amount int64
	hasRef      bool
}

func amountDateBuckets(txs []Transaction) (map[amountDateKey][]int, []amountDateKey) {
	buckets := make(map[amountDateKey][]int)
	var keys []amountDateKey
	for i, tx := range txs {
		if tx.Date.IsZero() {
			continue
		}
		key := amountDateKey{day: calendarDay(tx.Date), amount: tx.Amount, hasRef: tx.Reference != ""}
		if _, ok := buckets[key]; !ok {
			keys = append(keys, key)
		}
		buckets[key] = append(buckets[key], i)
	}
	return buckets, keys
}

func calendarDay(t time.Time) int64 {
	year, month, day := t.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

func amountDateBounds(amount, tolerance int64) (low, high int64) {
	low, high = math.MinInt64, math.MaxInt64
	if amount >= math.MinInt64+tolerance {
		low = amount - tolerance
	}
	if amount <= math.MaxInt64-tolerance {
		high = amount + tolerance
	}
	return low, high
}

// Roots store the negative size of the component. Non-roots store a parent.
type amountDateLinks []int

func (l amountDateLinks) root(i int) int {
	for l[i] >= 0 {
		if parent := l[l[i]]; parent >= 0 {
			l[i] = parent
		}
		i = l[i]
	}
	return i
}

func (l amountDateLinks) join(a, b int) {
	a, b = l.root(a), l.root(b)
	if a == b {
		return
	}
	if l[a] > l[b] {
		a, b = b, a
	}
	l[a] += l[b]
	l[b] = a
}

func collectAmountDateGroups(result *Result, left, right []Transaction, link amountDateLinks) ([]Transaction, []Transaction) {
	byRoot := make(map[int]int)
	var groups []AmbiguousGroupPair
	var unmatchedLeft, unmatchedRight []Transaction
	for i, tx := range left {
		if link[i] == -1 {
			unmatchedLeft = append(unmatchedLeft, tx)
			continue
		}
		root := link.root(i)
		pos, ok := byRoot[root]
		if !ok {
			pos = len(groups)
			byRoot[root] = pos
			groups = append(groups, AmbiguousGroupPair{Reason: "multiple_amount_date_candidates"})
		}
		groups[pos].LeftRows = append(groups[pos].LeftRows, tx)
	}
	for i, tx := range right {
		i += len(left)
		if link[i] == -1 {
			unmatchedRight = append(unmatchedRight, tx)
			continue
		}
		group := &groups[byRoot[link.root(i)]]
		group.Rights = append(group.Rights, tx)
	}
	for _, group := range groups {
		if len(group.LeftRows) == 1 && len(group.Rights) == 1 {
			result.Matched = append(result.Matched, MatchedPair{Left: group.LeftRows[0], Right: group.Rights[0]})
		} else {
			result.AmbiguousGroups = append(result.AmbiguousGroups, group)
		}
	}
	return unmatchedLeft, unmatchedRight
}
