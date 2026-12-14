package matching

import (
	"math"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/engine/domain"
)

func TestMatchByAmountDateCompetingClaims(t *testing.T) {
	at := func(id string, amount int64, day int, ref string) domain.Transaction {
		return domain.Transaction{ID: id, Amount: amount, Reference: ref, Date: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)}
	}
	left := []domain.Transaction{
		at("first", 100, 1, ""),
		at("second", 100, 3, ""),
		at("same amount and later date", 100, 10, ""),
		at("conflicting ref left", 200, 4, "l-ref"),
		at("negative extreme", math.MinInt64, 4, ""),
	}
	right := []domain.Transaction{
		at("both can claim", 100, 2, ""),
		at("second can also claim", 101, 4, ""),
		at("unique", 100, 10, "reference"),
		at("conflicting ref right", 200, 4, "r-ref"),
		at("positive extreme", math.MaxInt64, 4, ""),
	}
	var result domain.Result
	l, r := MatchByAmountDate(&result, left, right, 1, 1)
	if len(result.Matched) != 1 || result.Matched[0].Right.ID != "unique" {
		t.Fatalf("matches = %+v", result.Matched)
	}
	if len(result.AmbiguousGroups) != 1 || len(result.AmbiguousGroups[0].LeftRows) != 2 || len(result.AmbiguousGroups[0].Rights) != 2 {
		t.Fatalf("ambiguous groups = %+v", result.AmbiguousGroups)
	}
	if len(l) != 2 || l[1].ID != "negative extreme" || len(r) != 2 || r[1].ID != "positive extreme" {
		t.Fatalf("unmatched left = %+v, right = %+v", l, r)
	}
}

func TestMatchByAmountDateZeroWindowAndRepeatedRows(t *testing.T) {
	date := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	left := []domain.Transaction{{ID: "l1", Date: date}, {ID: "l2", Date: date}}
	right := []domain.Transaction{
		{ID: "r1", Date: date},
		{ID: "r2", Date: date},
		{ID: "r3", Date: date.Add(24 * time.Hour)},
	}
	var result domain.Result
	l, r := MatchByAmountDate(&result, left, right, 0, 0)
	if len(result.Matched) != 0 || len(l) != 0 || len(r) != 1 || r[0].ID != "r3" {
		t.Fatalf("matches = %+v, unmatched left = %+v, right = %+v", result.Matched, l, r)
	}
	if len(result.AmbiguousGroups) != 1 || len(result.AmbiguousGroups[0].LeftRows) != 2 || len(result.AmbiguousGroups[0].Rights) != 2 {
		t.Fatalf("ambiguous groups = %+v", result.AmbiguousGroups)
	}
}
