package domain

import (
	"testing"
	"time"
)

func TestTransactionKeyFor(t *testing.T) {
	tx := Transaction{
		Date:          time.Date(2026, 3, 9, 17, 45, 0, 0, time.UTC),
		Reference:     "REF-1",
		Name:          "Acme",
		GroupKey:      "INV-9",
		SettlementKey: "BATCH-7",
	}
	tests := map[string]string{
		"reference":      "REF-1",
		"name":           "Acme",
		"group_key":      "INV-9",
		"settlement_key": "BATCH-7",
		"date":           "2026-03-09",
		"":               "REF-1",
		"unknown":        "REF-1",
	}
	for selector, want := range tests {
		if got := tx.KeyFor(selector); got != want {
			t.Errorf("KeyFor(%q)=%q, want %q", selector, got, want)
		}
	}
	if got := (Transaction{}).KeyFor("date"); got != "" {
		t.Errorf("zero date key=%q, want empty so undated rows never group", got)
	}
}

func TestTransactionKeyForDateUsesParsedLocation(t *testing.T) {
	lagos := time.FixedZone("WAT", 60*60)
	// 23:30 UTC on the 9th is 00:30 on the 10th in Lagos; the key follows the
	// location the parser assigned, which is the source's business day.
	tx := Transaction{Date: time.Date(2026, 3, 10, 0, 30, 0, 0, lagos)}
	if got := tx.KeyFor("date"); got != "2026-03-10" {
		t.Fatalf("KeyFor(date)=%q, want 2026-03-10", got)
	}
}
