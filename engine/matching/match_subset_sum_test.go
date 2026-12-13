package matching_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/matching"
)

func subsetSumPass(opts ...func(*config.PassConfig)) config.PassConfig {
	p := config.PassConfig{Type: config.PassTypeSubsetSum}
	for _, o := range opts {
		o(&p)
	}
	return p
}

func withMaxCandidates(n int) func(*config.PassConfig) {
	return func(p *config.PassConfig) { p.MaxCandidates = n }
}

func withMaxSubsetSize(n int) func(*config.PassConfig) {
	return func(p *config.PassConfig) { p.MaxSubsetSize = n }
}

func withMaxAlternatives(n int) func(*config.PassConfig) {
	return func(p *config.PassConfig) { p.MaxAlternatives = n }
}

var baseDate = time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)

func mkTx(id string, amount int64) Transaction {
	return Transaction{
		ID:        id,
		Date:      baseDate,
		Amount:    amount,
		Currency:  "USD",
		Reference: id,
	}
}

func mkTxDate(id string, amount int64, daysOffset int) Transaction {
	tx := mkTx(id, amount)
	tx.Date = baseDate.AddDate(0, 0, daysOffset)
	return tx
}

func TestMatchBySubsetSum_ExactSubset(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40), mkTx("R3", 200)}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("expected 1 subset_sum_matched, got %d", len(result.SubsetSumMatched))
	}
	m := result.SubsetSumMatched[0]
	if m.Left.ID != "L1" {
		t.Errorf("expected Left=L1, got %s", m.Left.ID)
	}
	if len(m.Rights) != 2 {
		t.Errorf("expected 2 rights, got %d", len(m.Rights))
	}
	// L1 is matched, R3 is unmatched
	if len(unmL) != 0 {
		t.Errorf("expected 0 unmatched left, got %d", len(unmL))
	}
	if len(unmR) != 1 || unmR[0].ID != "R3" {
		t.Errorf("expected R3 as only unmatched right, got %v", unmR)
	}
	if len(result.SubsetSumSkipped) != 0 {
		t.Errorf("expected no skipped, got %d", len(result.SubsetSumSkipped))
	}
}

func TestMatchBySubsetSum_ToleranceMatch(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 61), mkTx("R2", 40)}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 2, 0, subsetSumPass())

	// 61+40=101, diff=1, within tolerance=2 → matched
	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("expected 1 subset_sum_matched (within tolerance), got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 0 || len(unmR) != 0 {
		t.Errorf("expected no unmatched rows, got left=%d right=%d", len(unmL), len(unmR))
	}
}

func TestMatchBySubsetSum_NoMatch(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 30), mkTx("R2", 25)}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 0 {
		t.Errorf("expected no matches, got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 1 {
		t.Errorf("expected 1 unmatched left, got %d", len(unmL))
	}
	if len(unmR) != 2 {
		t.Errorf("expected 2 unmatched right (not consumed), got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_AmbiguousMultipleSubsets(t *testing.T) {
	// L1=100; R1=60, R2=40, R3=70, R4=30 → two valid subsets: {R1,R2} and {R3,R4}
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40), mkTx("R3", 70), mkTx("R4", 30)}

	result := &Result{}
	unmL, _ := matching.MatchBySubsetSum(result, left, right, 0, 0,
		subsetSumPass(withMaxAlternatives(3)))

	if len(result.SubsetSumAmbiguous) != 1 {
		t.Fatalf("expected 1 ambiguous event, got %d (matched=%d)", len(result.SubsetSumAmbiguous), len(result.SubsetSumMatched))
	}
	if len(result.SubsetSumAmbiguous[0].Alternatives) < 2 {
		t.Errorf("expected ≥2 alternatives, got %d", len(result.SubsetSumAmbiguous[0].Alternatives))
	}
	// Left row goes back to unmatched
	if len(unmL) != 1 || unmL[0].ID != "L1" {
		t.Errorf("expected L1 in unmatched left for ambiguous case, got %v", unmL)
	}
}

func TestMatchBySubsetSum_CandidateLimitExceeded(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	// 5 candidates, limit set to 3
	right := []Transaction{
		mkTx("R1", 20), mkTx("R2", 30), mkTx("R3", 50),
		mkTx("R4", 10), mkTx("R5", 90),
	}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0,
		subsetSumPass(withMaxCandidates(3)))

	if len(result.SubsetSumSkipped) != 1 {
		t.Fatalf("expected 1 skipped (candidate limit), got %d", len(result.SubsetSumSkipped))
	}
	if result.SubsetSumSkipped[0].Reason != matching.SubsetSumSkipReasonCandidateLimit {
		t.Errorf("expected reason %q, got %q", matching.SubsetSumSkipReasonCandidateLimit, result.SubsetSumSkipped[0].Reason)
	}
	// L1 stays unmatched, all right rows stay unconsumed
	if len(unmL) != 1 {
		t.Errorf("expected 1 unmatched left, got %d", len(unmL))
	}
	if len(unmR) != 5 {
		t.Errorf("expected 5 unconsumed right rows, got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_DateWindowFilter(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	// R1 is within window, R2 is outside → only R1 is a candidate
	right := []Transaction{
		mkTxDate("R1", 60, 1),  // 1 day offset — within window=3
		mkTxDate("R2", 40, 10), // 10 days offset — outside window=3
	}

	result := &Result{}
	unmL, _ := matching.MatchBySubsetSum(result, left, right, 0, 3,
		subsetSumPass())

	// Only R1 is a candidate; 60 ≠ 100 → no match
	if len(result.SubsetSumMatched) != 0 {
		t.Errorf("expected no match (R2 filtered by date), got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 1 {
		t.Errorf("expected L1 still unmatched, got %d unmatched left", len(unmL))
	}
}

func TestMatchBySubsetSum_InteractionWithPriorPass(t *testing.T) {
	// Simulate subset_sum only seeing rows unmatched by a prior pass.
	// L1 was matched by reference pass → not in left slice passed to subset_sum.
	// L2 still needs matching.
	left := []Transaction{mkTx("L2", 70)}
	right := []Transaction{mkTx("R1", 30), mkTx("R2", 40), mkTx("R3", 99)}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("expected 1 match for L2, got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 0 {
		t.Errorf("expected L2 matched, got %d unmatched left", len(unmL))
	}
	if len(unmR) != 1 || unmR[0].ID != "R3" {
		t.Errorf("expected R3 unconsumed, got %v", unmR)
	}
}

func TestMatchBySubsetSum_MaxSubsetSizeRespected(t *testing.T) {
	// L1=100; need 3 rows to sum to 100, but max_subset_size=2
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 20), mkTx("R2", 30), mkTx("R3", 50)}

	result := &Result{}
	// With max_subset_size=2: {R1,R2}=50, {R1,R3}=70, {R2,R3}=80 — none equal 100
	// Only {R1,R2,R3}=100 works but that's size 3 → should not match
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0,
		subsetSumPass(withMaxSubsetSize(2)))

	if len(result.SubsetSumMatched) != 0 {
		t.Errorf("expected no match with max_subset_size=2, got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 1 {
		t.Errorf("expected L1 unmatched, got %d", len(unmL))
	}
	if len(unmR) != 3 {
		t.Errorf("expected all 3 rights unconsumed, got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_SameSignFilter(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	// R1 is negative — same_sign=true (default) should exclude it
	right := []Transaction{mkTx("R1", -60), mkTx("R2", 100)}

	result := &Result{}
	unmL, _ := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("expected 1 match (R2=100), got %d", len(result.SubsetSumMatched))
	}
	if result.SubsetSumMatched[0].Rights[0].ID != "R2" {
		t.Errorf("expected R2 matched, got %s", result.SubsetSumMatched[0].Rights[0].ID)
	}
	if len(unmL) != 0 {
		t.Errorf("expected no unmatched left, got %d", len(unmL))
	}
}

func TestMatchBySubsetSum_CurrencyFilter(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	left[0].Currency = "USD"

	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40)}
	right[0].Currency = "EUR" // different currency — excluded by filter
	right[1].Currency = "USD"

	result := &Result{}
	// R1 (EUR) excluded; R2 (USD)=40 ≠ 100 → no match
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 0 {
		t.Errorf("expected no match (R1 filtered by currency), got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 1 {
		t.Errorf("expected L1 unmatched, got %d", len(unmL))
	}
	// R1 should still be unconsumed (filtered, not used)
	if len(unmR) != 2 {
		t.Errorf("expected both rights unconsumed, got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_ZeroCandidatesIsNotCandidateLimitExceeded(t *testing.T) {
	// All right rows filtered out by currency — zero candidates, well under
	// max_candidates. This must NOT be reported as candidate_limit_exceeded.
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40)}
	right[0].Currency = "EUR"
	right[1].Currency = "EUR"

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass())

	if len(result.SubsetSumSkipped) != 0 {
		t.Fatalf("expected no skipped events for zero candidates, got %d (reason=%v)",
			len(result.SubsetSumSkipped), result.SubsetSumSkipped)
	}
	if len(unmL) != 1 {
		t.Errorf("expected L1 unmatched, got %d", len(unmL))
	}
	if len(unmR) != 2 {
		t.Errorf("expected both rights unconsumed, got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_EmptySubsetNotAccepted(t *testing.T) {
	// Left amount is 0, tolerance is large enough that an empty subset would
	// trivially satisfy |target - 0| <= tolerance. It must not be reported
	// as a match with zero rights.
	left := []Transaction{mkTx("L1", 0)}
	right := []Transaction{mkTx("R1", 50)}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 10, 0, subsetSumPass())

	if len(result.SubsetSumMatched) != 0 {
		t.Fatalf("expected no match (empty subset must not be accepted), got %d", len(result.SubsetSumMatched))
	}
	if len(unmL) != 1 {
		t.Errorf("expected L1 unmatched, got %d", len(unmL))
	}
	if len(unmR) != 1 {
		t.Errorf("expected R1 unconsumed, got %d", len(unmR))
	}
}

func TestMatchBySubsetSum_MixedSignPruningFindsMatch(t *testing.T) {
	// same_sign disabled; candidates include a large offsetting negative value.
	// The branch-and-bound prune must not incorrectly discard this subset.
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 110), mkTx("R2", 490), mkTx("R3", -500)}

	result := &Result{}
	filters := config.SubsetSumFilters{Currency: true, DateWindow: true, SameSign: false}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0,
		subsetSumPass(func(p *config.PassConfig) { p.CandidateFilters = &filters }))

	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("expected 1 match (110+490-500=100), got %d matched, %d ambiguous, %d skipped",
			len(result.SubsetSumMatched), len(result.SubsetSumAmbiguous), len(result.SubsetSumSkipped))
	}
	if len(unmL) != 0 {
		t.Errorf("expected L1 matched, got %d unmatched left", len(unmL))
	}
	if len(unmR) != 0 {
		t.Errorf("expected all rights consumed, got %d unmatched right", len(unmR))
	}
}

func TestMatchBySubsetSum_EmptyInputs(t *testing.T) {
	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, nil, nil, 0, 0, subsetSumPass())

	if len(unmL) != 0 || len(unmR) != 0 {
		t.Errorf("expected empty outputs for empty inputs")
	}
	if len(result.SubsetSumMatched)+len(result.SubsetSumAmbiguous)+len(result.SubsetSumSkipped) != 0 {
		t.Errorf("expected no events for empty inputs")
	}
}

func withGroupBy(key string) func(*config.PassConfig) {
	return func(p *config.PassConfig) { p.GroupBy = key }
}

func ids(txs []Transaction) []string {
	out := make([]string, len(txs))
	for i, tx := range txs {
		out[i] = tx.ID
	}
	return out
}

func TestMatchBySubsetSum_AlternativesCappedAtMaxAlternatives(t *testing.T) {
	// Every pair of the four 50s sums to 100: six valid subsets.
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 50), mkTx("R2", 50), mkTx("R3", 50), mkTx("R4", 50)}

	result := &Result{}
	_, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass(withMaxAlternatives(2)))

	if len(result.SubsetSumAmbiguous) != 1 {
		t.Fatalf("expected 1 ambiguous event, got %d", len(result.SubsetSumAmbiguous))
	}
	amb := result.SubsetSumAmbiguous[0]
	if len(amb.Alternatives) != 2 {
		t.Fatalf("alternatives=%d, want max_alternatives=2", len(amb.Alternatives))
	}
	if !amb.AlternativesTruncated {
		t.Error("AlternativesTruncated=false, want true: more than 2 subsets exist")
	}
	if amb.Reason != matching.SubsetSumAmbiguousReasonMultipleSubsets {
		t.Errorf("reason=%q, want %q", amb.Reason, matching.SubsetSumAmbiguousReasonMultipleSubsets)
	}
	// Only rows named by the reported alternatives are consumed, so the
	// summary's ambiguous amount (derived from Alternatives) accounts for
	// exactly the rows missing from unmatchedRight.
	reported := map[string]bool{}
	for _, alt := range amb.Alternatives {
		for _, r := range alt {
			reported[r.ID] = true
		}
	}
	if len(reported)+len(unmR) != len(right) {
		t.Fatalf("reported=%d + unmatched=%d != right=%d", len(reported), len(unmR), len(right))
	}
	for _, r := range unmR {
		if reported[r.ID] {
			t.Errorf("%s is both reported as ambiguous and returned unmatched", r.ID)
		}
	}
}

func TestMatchBySubsetSum_AmbiguousNotTruncatedWhenAllReported(t *testing.T) {
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40), mkTx("R3", 70), mkTx("R4", 30)}

	result := &Result{}
	matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass(withMaxAlternatives(3)))

	if len(result.SubsetSumAmbiguous) != 1 {
		t.Fatalf("expected 1 ambiguous event, got %d", len(result.SubsetSumAmbiguous))
	}
	amb := result.SubsetSumAmbiguous[0]
	if len(amb.Alternatives) != 2 || amb.AlternativesTruncated {
		t.Fatalf("alternatives=%d truncated=%v, want 2 and false", len(amb.Alternatives), amb.AlternativesTruncated)
	}
}

func TestMatchBySubsetSum_EqualAmountsKeepInputOrder(t *testing.T) {
	// More candidates than the sort package's insertion-sort cutoff with tied
	// magnitudes: an unstable sort reorders the 30s, which changes which
	// subsets are reported first. Ties must keep input order.
	left := []Transaction{mkTx("L1", 60)}
	var right []Transaction
	for i := 0; i < 13; i++ {
		amount := int64(50)
		if i%3 == 0 {
			amount = 30
		}
		right = append(right, mkTx(fmt.Sprintf("R%02d", i), amount))
	}
	result := &Result{}
	matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass(withMaxAlternatives(1)))
	if len(result.SubsetSumAmbiguous) != 1 {
		t.Fatalf("expected 1 ambiguous event, got %d", len(result.SubsetSumAmbiguous))
	}
	if got := fmt.Sprint(ids(result.SubsetSumAmbiguous[0].Alternatives[0])); got != "[R00 R03]" {
		t.Fatalf("first alternative=%s, want input order [R00 R03]", got)
	}
}

func TestMatchBySubsetSum_GroupByScopesCandidatesToSettlementUnit(t *testing.T) {
	// Without scoping L1 is ambiguous: {R1,R2} and {R3,R4} both sum to 100.
	// Each batch alone has exactly one answer.
	withBatch := func(tx Transaction, batch string) Transaction {
		tx.SettlementKey = batch
		return tx
	}
	left := []Transaction{withBatch(mkTx("L1", 100), "B1"), withBatch(mkTx("L2", 100), "B2")}
	right := []Transaction{
		withBatch(mkTx("R1", 60), "B1"),
		withBatch(mkTx("R2", 40), "B1"),
		withBatch(mkTx("R3", 70), "B2"),
		withBatch(mkTx("R4", 30), "B2"),
	}

	unscoped := &Result{}
	matching.MatchBySubsetSum(unscoped, left, right, 0, 0, subsetSumPass())
	if len(unscoped.SubsetSumAmbiguous) == 0 {
		t.Fatal("precondition: without group_by the left rows should be ambiguous")
	}

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, left, right, 0, 0, subsetSumPass(withGroupBy(config.GroupBySettlementKey)))
	if len(result.SubsetSumMatched) != 2 || len(result.SubsetSumAmbiguous) != 0 {
		t.Fatalf("matched=%d ambiguous=%d, want 2 and 0", len(result.SubsetSumMatched), len(result.SubsetSumAmbiguous))
	}
	got := map[string]string{}
	for _, m := range result.SubsetSumMatched {
		got[m.Left.ID] = fmt.Sprint(ids(m.Rights))
	}
	if got["L1"] != "[R2 R1]" && got["L1"] != "[R1 R2]" {
		t.Errorf("L1 rights=%s, want R1 and R2 from batch B1", got["L1"])
	}
	if got["L2"] != "[R4 R3]" && got["L2"] != "[R3 R4]" {
		t.Errorf("L2 rights=%s, want R3 and R4 from batch B2", got["L2"])
	}
	if len(unmL) != 0 || len(unmR) != 0 {
		t.Errorf("unmatched left=%d right=%d, want 0/0", len(unmL), len(unmR))
	}
}

func TestMatchBySubsetSum_GroupByIgnoresKeylessRows(t *testing.T) {
	keyless := mkTx("L1", 100)
	keyed := mkTx("L2", 100)
	keyed.SettlementKey = "B1"
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40)} // no settlement key

	result := &Result{}
	unmL, unmR := matching.MatchBySubsetSum(result, []Transaction{keyless, keyed}, right, 0, 0,
		subsetSumPass(withGroupBy(config.GroupBySettlementKey)))
	if len(result.SubsetSumMatched) != 0 {
		t.Fatalf("matched=%d, want 0: keyless rows never form a settlement unit", len(result.SubsetSumMatched))
	}
	if len(unmL) != 2 || len(unmR) != 2 {
		t.Fatalf("unmatched left=%d right=%d, want 2/2", len(unmL), len(unmR))
	}
}

func TestMatchBySubsetSum_GroupByDate(t *testing.T) {
	left := []Transaction{mkTxDate("L1", 100, 0), mkTxDate("L2", 100, 1)}
	right := []Transaction{
		mkTxDate("R1", 60, 0), mkTxDate("R2", 40, 0),
		mkTxDate("R3", 70, 1), mkTxDate("R4", 30, 1),
	}
	result := &Result{}
	matching.MatchBySubsetSum(result, left, right, 0, 5, subsetSumPass(withGroupBy(config.GroupByDate)))
	if len(result.SubsetSumMatched) != 2 {
		t.Fatalf("matched=%d ambiguous=%d, want 2 matches scoped by value date",
			len(result.SubsetSumMatched), len(result.SubsetSumAmbiguous))
	}
}

func TestMatchBySubsetSum_DateWindowBoundaries(t *testing.T) {
	// daysBetween truncates whole days, so +2d23h is inside a 2-day window
	// and +3d is outside. The indexed lookup must agree with that filter.
	left := []Transaction{mkTx("L1", 100)}
	inside := mkTxDate("R1", 60, 2)
	inside.Date = inside.Date.Add(23 * time.Hour)
	right := []Transaction{
		mkTxDate("R0", 40, -2),
		inside,
		mkTxDate("R2", 60, 3),
		mkTxDate("R3", 40, -3),
	}
	result := &Result{}
	_, unmR := matching.MatchBySubsetSum(result, left, right, 0, 2, subsetSumPass())
	if len(result.SubsetSumMatched) != 1 {
		t.Fatalf("matched=%d ambiguous=%d, want 1", len(result.SubsetSumMatched), len(result.SubsetSumAmbiguous))
	}
	if got := fmt.Sprint(ids(result.SubsetSumMatched[0].Rights)); got != "[R0 R1]" {
		t.Fatalf("rights=%s, want [R0 R1]", got)
	}
	if fmt.Sprint(ids(unmR)) != "[R2 R3]" {
		t.Fatalf("unmatched right=%v, want [R2 R3] in input order", ids(unmR))
	}
}

func TestMatchBySubsetSum_CandidateLimitCountsOnlyWindowRows(t *testing.T) {
	// 30 rows far outside the window must not count toward max_candidates.
	left := []Transaction{mkTx("L1", 100)}
	right := []Transaction{mkTx("R1", 60), mkTx("R2", 40)}
	for i := 0; i < 30; i++ {
		right = append(right, mkTxDate(fmt.Sprintf("F%02d", i), 1, 30+i))
	}
	result := &Result{}
	matching.MatchBySubsetSum(result, left, right, 0, 1, subsetSumPass(withMaxCandidates(5)))
	if len(result.SubsetSumSkipped) != 0 || len(result.SubsetSumMatched) != 1 {
		t.Fatalf("skipped=%d matched=%d, want 0 and 1", len(result.SubsetSumSkipped), len(result.SubsetSumMatched))
	}
}
