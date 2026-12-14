//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package matching

import (
	"sort"
	"time"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// SubsetSumSkipReasonCandidateLimit is emitted when the candidate pool exceeds max_candidates.
const SubsetSumSkipReasonCandidateLimit = "candidate_limit_exceeded"

// SubsetSumSkipReasonTimeout is emitted when the per-row search deadline is exceeded.
const SubsetSumSkipReasonTimeout = "timeout"

// SubsetSumAmbiguousReasonMultipleSubsets explains a subset_sum_ambiguous event.
const SubsetSumAmbiguousReasonMultipleSubsets = "multiple_subsets"

// MatchBySubsetSum runs the bounded subset-sum pass. For each unmatched left row
// it builds a constrained candidate pool from right, searches subsets of right rows
// whose sum is within amount_tolerance_minor of the left amount, and classifies the
// result as matched, ambiguous, or skipped. Consumed right rows are removed from the
// returned unmatchedRight slice; unconsumed rows remain available to later passes.
//
// When the pass sets group_by, a left row only draws candidates from right rows
// with the same non-empty key, so each settlement unit is searched on its own.
func MatchBySubsetSum(
	result *Result,
	left, right []Transaction,
	tolerance int64,
	windowDays int,
	pass config.PassConfig,
) (unmatchedLeft, unmatchedRight []Transaction) {
	maxSubsetSize := pass.ResolvedMaxSubsetSize()
	maxAlts := pass.ResolvedMaxAlternatives()
	timeoutMS := pass.ResolvedTimeoutMS()

	pool := newCandidatePool(right, pass, windowDays)

	for _, ltx := range left {
		candidates, exceeded := pool.candidates(ltx)

		if exceeded {
			result.SubsetSumSkipped = append(result.SubsetSumSkipped, SubsetSumSkippedPair{
				Left:   ltx,
				Reason: SubsetSumSkipReasonCandidateLimit,
			})
			unmatchedLeft = append(unmatchedLeft, ltx)
			continue
		}

		if len(candidates) == 0 {
			unmatchedLeft = append(unmatchedLeft, ltx)
			continue
		}

		deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
		alts, timedOut := searchSubsets(candidates, ltx.Amount, tolerance, maxSubsetSize, maxAlts, deadline)

		if timedOut {
			result.SubsetSumSkipped = append(result.SubsetSumSkipped, SubsetSumSkippedPair{
				Left:   ltx,
				Reason: SubsetSumSkipReasonTimeout,
			})
			unmatchedLeft = append(unmatchedLeft, ltx)
			continue
		}

		switch len(alts) {
		case 0:
			unmatchedLeft = append(unmatchedLeft, ltx)
		case 1:
			subset := alts[0]
			for _, r := range subset {
				pool.consume(r)
			}
			result.SubsetSumMatched = append(result.SubsetSumMatched, SubsetSumMatchedPair{
				Left:   ltx,
				Rights: subset,
			})
		default:
			// searchSubsets stops one past maxAlts so the overflow is known;
			// report at most maxAlts and say whether more exist.
			truncated := len(alts) > maxAlts
			if truncated {
				alts = alts[:maxAlts]
			}
			// Consume every right row of the reported alternatives so later
			// passes cannot use rows that are ambiguously claimed. Summaries
			// derive the ambiguous right amount from these same alternatives.
			for _, alt := range alts {
				for _, r := range alt {
					pool.consume(r)
				}
			}
			result.SubsetSumAmbiguous = append(result.SubsetSumAmbiguous, SubsetSumAmbiguousPair{
				Left:                  ltx,
				Alternatives:          alts,
				Reason:                SubsetSumAmbiguousReasonMultipleSubsets,
				AlternativesTruncated: truncated,
			})
			unmatchedLeft = append(unmatchedLeft, ltx)
		}
	}

	return unmatchedLeft, pool.remaining()
}

// candidatePool indexes the right rows of one subset_sum pass so each left
// row's candidates come from a narrow slice instead of a scan of every right
// row. Rows are bucketed by the group_by key (one bucket when the pass has no
// key) and, inside a bucket, sorted by date when the date-window filter is on.
type candidatePool struct {
	right         []Transaction
	consumed      []bool
	ids           map[string][]int
	buckets       map[string][]int // key -> indexes into right, date-ordered when byDate
	groupBy       string
	byDate        bool
	windowDays    int
	filters       config.SubsetSumFilters
	maxCandidates int
}

func newCandidatePool(right []Transaction, pass config.PassConfig, windowDays int) *candidatePool {
	filters := pass.ResolvedCandidateFilters()
	p := &candidatePool{
		right:         right,
		consumed:      make([]bool, len(right)),
		ids:           make(map[string][]int, len(right)),
		buckets:       make(map[string][]int),
		groupBy:       pass.GroupBy,
		byDate:        filters.DateWindow && windowDays > 0,
		windowDays:    windowDays,
		filters:       filters,
		maxCandidates: pass.ResolvedMaxCandidates(),
	}
	for i, tx := range right {
		p.ids[tx.ID] = append(p.ids[tx.ID], i)
		key := ""
		if p.groupBy != "" {
			key = tx.KeyFor(p.groupBy)
			if key == "" {
				continue // keyless rows never join a settlement unit
			}
		}
		p.buckets[key] = append(p.buckets[key], i)
	}
	if p.byDate {
		for _, idx := range p.buckets {
			sort.SliceStable(idx, func(a, b int) bool { return right[idx[a]].Date.Before(right[idx[b]].Date) })
		}
	}
	return p
}

// candidates returns the eligible, unconsumed right rows for ltx in input
// order. exceeded=true means more than max_candidates rows qualified; the
// count, and so the decision, does not depend on scan order.
func (p *candidatePool) candidates(ltx Transaction) (candidates []Transaction, exceeded bool) {
	key := ""
	if p.groupBy != "" {
		key = ltx.KeyFor(p.groupBy)
		if key == "" {
			return nil, false
		}
	}
	bucket := p.buckets[key]
	lo, hi := 0, len(bucket)
	if p.byDate {
		// daysBetween truncates, so it stays within the window while the
		// absolute difference is under windowDays+1 whole days.
		span := time.Duration(p.windowDays+1) * 24 * time.Hour
		from, to := ltx.Date.Add(-span), ltx.Date.Add(span)
		lo = sort.Search(len(bucket), func(i int) bool { return p.right[bucket[i]].Date.After(from) })
		hi = sort.Search(len(bucket), func(i int) bool { return !p.right[bucket[i]].Date.Before(to) })
	}
	var picked []int
	for _, i := range bucket[lo:max(lo, hi)] {
		if p.consumed[i] || !p.eligible(ltx, p.right[i]) {
			continue
		}
		picked = append(picked, i)
		if len(picked) > p.maxCandidates {
			return nil, true
		}
	}
	if p.byDate {
		sort.Ints(picked) // back to input order for deterministic search
	}
	candidates = make([]Transaction, len(picked))
	for j, i := range picked {
		candidates[j] = p.right[i]
	}
	return candidates, false
}

func (p *candidatePool) eligible(ltx, rtx Transaction) bool {
	if p.filters.Currency && ltx.Currency != "" && rtx.Currency != "" && ltx.Currency != rtx.Currency {
		return false
	}
	if p.filters.SameSign && !sameSign(ltx.Amount, rtx.Amount) {
		return false
	}
	if p.filters.DateWindow && p.windowDays > 0 && daysBetween(ltx.Date, rtx.Date) > p.windowDays {
		return false
	}
	return true
}

// consume marks a right row as used. Rows are identified by ID, matching how
// earlier passes and the summaries track them.
func (p *candidatePool) consume(tx Transaction) {
	for _, i := range p.ids[tx.ID] {
		p.consumed[i] = true
	}
}

// remaining returns the unconsumed right rows in input order.
func (p *candidatePool) remaining() []Transaction {
	var out []Transaction
	for i, tx := range p.right {
		if !p.consumed[i] {
			out = append(out, tx)
		}
	}
	return out
}

// sameSign returns true when a and b are both non-negative or both negative.
// Zero is considered non-negative.
func sameSign(a, b int64) bool {
	return (a >= 0) == (b >= 0)
}

// searchSubsets uses branch-and-bound to find subsets of candidates summing to
// target (within tolerance). It stops after collecting maxAlts+1 alternatives so
// callers can distinguish "exactly one" from "ambiguous". Returns timedOut=true
// when the deadline is exceeded before the search completes.
func searchSubsets(
	candidates []Transaction,
	target int64,
	tolerance int64,
	maxSubsetSize int,
	maxAlts int,
	deadline time.Time,
) (alts [][]Transaction, timedOut bool) {
	// Sort ascending by absolute amount for bound pruning.
	sorted := make([]Transaction, len(candidates))
	copy(sorted, candidates)
	// Stable so equal magnitudes keep input order and results are reproducible.
	sort.SliceStable(sorted, func(i, j int) bool {
		ai := sorted[i].Amount
		if ai < 0 {
			ai = -ai
		}
		aj := sorted[j].Amount
		if aj < 0 {
			aj = -aj
		}
		return ai < aj
	})

	// Precompute suffix positive/negative sums so the achievable-range prune
	// works correctly even when candidates have mixed signs (same_sign: false).
	// For any remaining index range, the achievable additional sum from an
	// arbitrary subset lies between "sum of remaining negatives" (include all
	// negatives, no positives) and "sum of remaining positives" (include all
	// positives, no negatives).
	suffixPosSum := make([]int64, len(sorted)+1)
	suffixNegSum := make([]int64, len(sorted)+1)
	for i := len(sorted) - 1; i >= 0; i-- {
		v := sorted[i].Amount
		suffixPosSum[i] = suffixPosSum[i+1]
		suffixNegSum[i] = suffixNegSum[i+1]
		if v > 0 {
			suffixPosSum[i] += v
		} else {
			suffixNegSum[i] += v
		}
	}

	var current []Transaction
	checkCount := 0

	var dfs func(idx int, runningSum int64) bool
	dfs = func(idx int, runningSum int64) bool {
		checkCount++
		if checkCount%512 == 0 && time.Now().After(deadline) {
			timedOut = true
			return true // signal stop
		}

		if len(current) > 0 {
			diff := target - runningSum
			if diff < 0 {
				diff = -diff
			}
			if diff <= tolerance {
				cp := make([]Transaction, len(current))
				copy(cp, current)
				alts = append(alts, cp)
				if len(alts) > maxAlts {
					return true // collected enough, stop
				}
			}
		}

		if idx >= len(sorted) || len(current) >= maxSubsetSize {
			return false
		}

		// Prune: even the best achievable additional sum from the remaining
		// candidates can't bring the total within tolerance of target.
		low := runningSum + suffixNegSum[idx]
		high := runningSum + suffixPosSum[idx]
		targetLow := target - tolerance
		targetHigh := target + tolerance
		if high < targetLow || low > targetHigh {
			return false
		}

		for i := idx; i < len(sorted); i++ {
			current = append(current, sorted[i])
			if stop := dfs(i+1, runningSum+sorted[i].Amount); stop {
				current = current[:len(current)-1]
				return true
			}
			current = current[:len(current)-1]
		}
		return false
	}

	dfs(0, 0)
	if timedOut {
		return nil, true
	}
	return alts, false
}
