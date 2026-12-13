package schema

import (
	"reflect"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/schemas"
)

func TestPublishedDuplicatesSchemaHasNoDrift(t *testing.T) {
	generated, err := GenerateDuplicatesSchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	if got := schemas.DuplicatesV1(); !reflect.DeepEqual(generated, got) {
		t.Fatal("published duplicates schema drifted; run go generate ./schemas")
	}
}

func TestPublishedDuplicatesSchemaValidatesDocuments(t *testing.T) {
	resolved := resolvePublished(t, schemas.DuplicatesV1())
	row := func(id string, row int) domain.Transaction {
		return domain.Transaction{ID: id, Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), Amount: -12500, Name: "Acme", Source: "payments",
			Location: domain.Location{File: "payments.csv", Row: row}}
	}
	validateJSON(t, resolved, schemas.Duplicates{
		Schema: schemas.DuplicatesSchemaV1, Source: "payments", File: "payments.csv",
		Rules: schemas.DuplicateRules{
			Exact: &schemas.ExactDuplicateRule{Column: "reference"},
			Fuzzy: &schemas.FuzzyDuplicateRule{NameColumn: "payee", DateWindowDays: 3, NameThreshold: 0.5, MaxCandidates: 50},
		},
		Summary: schemas.DuplicatesSummary{RowsScanned: 4, Groups: 1, FuzzyGroups: 1, DuplicateRows: 1, DuplicateAmountMinor: -12500},
		Groups: []schemas.DuplicateFinding{{Rule: schemas.DuplicateRuleFuzzy, Score: 0.67, DateDeltaDays: 2,
			Transactions: []domain.Transaction{row("payments-1", 2), row("payments-3", 4)}}},
	})
	validateJSON(t, resolved, schemas.Duplicates{Schema: schemas.DuplicatesSchemaV1, Source: "input", File: "x.csv", Groups: []schemas.DuplicateFinding{}})

	bad := map[string]any{
		"schema": schemas.DuplicatesSchemaV1, "source": "s", "file": "f", "rules": map[string]any{},
		"summary": map[string]any{"rows_scanned": 0, "groups": 0, "exact_groups": 0, "fuzzy_groups": 0, "duplicate_rows": 0, "duplicate_amount_minor": 0, "candidate_limit_hits": 0},
		"groups":  []any{map[string]any{"rule": "maybe", "score": 1, "amount_delta_minor": 0, "date_delta_days": 0, "transactions": []any{}}},
	}
	if err := resolved.Validate(bad); err == nil {
		t.Fatal("schema accepted an unknown duplicate rule")
	}
}
