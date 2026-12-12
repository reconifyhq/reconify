//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package matching

import (
	"reflect"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

func tx(amount int64, day int, currency, name string) Transaction {
	return Transaction{Amount: amount, Date: time.Date(2024, 1, day, 0, 0, 0, 0, time.UTC), Currency: currency, Name: name}
}

func TestEffectivePasses(t *testing.T) {
	if got := EffectivePasses(config.Pair{}); len(got) != 1 || got[0].Type != config.PassTypeReferenceOneToOne {
		t.Fatalf("legacy pipeline = %+v", got)
	}
	if got := EffectivePasses(config.Pair{NameMode: "tokens"}); len(got) != 2 || got[1].Type != config.PassTypeNameTokensOneToOne {
		t.Fatalf("legacy token pipeline = %+v", got)
	}
	explicit := []config.PassConfig{{Type: config.PassTypeOneToMany}}
	if got := EffectivePasses(config.Pair{Passes: explicit}); !reflect.DeepEqual(got, explicit) {
		t.Fatalf("explicit pipeline = %+v", got)
	}
}

func TestPassContextDescribe(t *testing.T) {
	pair := config.Pair{Passes: []config.PassConfig{
		{Type: config.PassTypeReferenceOneToOne},
		{Type: config.PassTypeNameTokensOneToOne},
		{Type: config.PassTypeOneToMany, GroupBy: config.GroupByGroupKey},
		{Type: config.PassTypeSubsetSum},
	}}
	tests := []struct {
		name          string
		pc            PassContext
		lefts, rights []Transaction
		wantKeys      []string
		wantAmount    int64
		wantDays      int
		wantScore     *float64
	}{
		{"exact reference", NewPassContext(pair, 0, 0, 2),
			[]Transaction{tx(1000, 5, "EUR", "")}, []Transaction{tx(1000, 5, "EUR", "")},
			[]string{"reference", "amount", "date", "currency"}, 0, 0, nil},
		{"amount difference within window", NewPassContext(pair, 0, 10, 2),
			[]Transaction{tx(1000, 5, "EUR", "")}, []Transaction{tx(950, 7, "USD", "")},
			[]string{"reference", "date"}, 50, 2, nil},
		{"no window means same day only", NewPassContext(pair, 0, 0, 0),
			[]Transaction{tx(1000, 5, "", "")}, []Transaction{tx(1000, 9, "", "")},
			[]string{"reference", "amount"}, 0, 4, nil},
		{"name tokens score", NewPassContext(pair, 1, 0, 1),
			[]Transaction{tx(500, 1, "", "ACME Corp invoice")}, []Transaction{tx(500, 1, "", "acme corp")},
			[]string{"name", "amount", "date"}, 0, 0, ptrFloat(TokenOverlap(Tokenize("ACME Corp invoice"), Tokenize("acme corp")))},
		{"one to many sums rights", NewPassContext(pair, 2, 0, 3),
			[]Transaction{tx(1000, 10, "EUR", "")}, []Transaction{tx(600, 8, "EUR", ""), tx(400, 12, "EUR", "")},
			[]string{"group_key", "amount", "date", "currency"}, 0, 2, nil},
		{"subset sum has no key", NewPassContext(pair, 3, 0, 5),
			[]Transaction{tx(1000, 10, "", "")}, []Transaction{tx(700, 10, "", ""), tx(300, 11, "", "")},
			[]string{"amount", "date"}, 0, 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.pc.Group(tt.lefts, tt.rights)
			if got.Pass != tt.pc.Type || got.PassIndex != tt.pc.Index {
				t.Fatalf("pass = %s/%d, want %s/%d", got.Pass, got.PassIndex, tt.pc.Type, tt.pc.Index)
			}
			if !reflect.DeepEqual(got.Keys, tt.wantKeys) || got.AmountDeltaMinor != tt.wantAmount || got.DateDeltaDays != tt.wantDays {
				t.Fatalf("got keys %v amount %d days %d, want %v %d %d", got.Keys, got.AmountDeltaMinor, got.DateDeltaDays, tt.wantKeys, tt.wantAmount, tt.wantDays)
			}
			if (got.Score == nil) != (tt.wantScore == nil) || (got.Score != nil && *got.Score != roundScore(*tt.wantScore)) {
				t.Fatalf("score = %v, want %v", got.Score, tt.wantScore)
			}
		})
	}
}

func TestAnnotateSinceOnlyTouchesNewPairs(t *testing.T) {
	result := &Result{Matched: []MatchedPair{{Left: tx(1, 1, "", ""), Right: tx(1, 1, "", "")}}}
	mark := MarkResult(result)
	result.Matched = append(result.Matched, MatchedPair{Left: tx(2, 1, "", ""), Right: tx(2, 1, "", "")})
	result.GroupedMatched = append(result.GroupedMatched, GroupedMatchedPair{Left: tx(3, 1, "", ""), Rights: []Transaction{tx(3, 1, "", "")}})
	pc := PassContext{Type: config.PassTypeOneToMany, Index: 2, GroupBy: config.GroupByReference}
	pc.AnnotateSince(result, mark)
	if result.Matched[0].Match != nil || result.Matched[1].Match == nil || result.GroupedMatched[0].Match == nil {
		t.Fatalf("annotation touched the wrong pairs: %+v %+v", result.Matched, result.GroupedMatched)
	}
}

func ptrFloat(v float64) *float64 { return &v }
