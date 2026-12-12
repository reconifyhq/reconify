package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
)

// TestMatchInfoInEveryBackendAndFormat checks that every pair event carries
// match details naming the pass that produced it, in streaming, partitioned,
// and batch runs and in each structured output format.
func TestMatchInfoInEveryBackendAndFormat(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, "left.csv")
	right := filepath.Join(dir, "right.csv")
	// R1 exact, R2 amount diff, R3 timing diff, N1 name match, S1 subset sum.
	leftData := "date,amount,reference,name\n2024-01-01,10.00,R1,\n2024-01-02,20.00,R2,\n2024-01-03,30.00,R3,\n2024-01-04,40.00,,Acme Supplies Ltd\n2024-01-05,50.00,,\n"
	rightData := "date,amount,reference,name\n2024-01-01,10.00,R1,\n2024-01-02,25.00,R2,\n2024-01-20,30.00,R3,\n2024-01-04,40.00,,ACME supplies\n2024-01-05,20.00,,\n2024-01-05,30.00,,\n"
	for path, data := range map[string]string{left: leftData, right: rightData} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "reference", NameCol: "name", SkipRaw: true}
	pair := config.Pair{Left: "l", Right: "r", DateWindow: "2d", Passes: []config.PassConfig{
		{Type: config.PassTypeReferenceOneToOne},
		{Type: config.PassTypeNameTokensOneToOne},
		{Type: config.PassTypeSubsetSum},
	}}
	wantPass := map[string]string{
		"match:R1": "0:reference_one_to_one", "amount_diff:R2": "0:reference_one_to_one", "timing_diff:R3": "0:reference_one_to_one",
		"match:": "1:name_tokens_one_to_one", "subset_sum_match:": "2:subset_sum",
	}

	check := func(t *testing.T, events []pairEvent, wantPass map[string]string) {
		t.Helper()
		seen := map[string]bool{}
		for _, ev := range events {
			if ev.Match == nil {
				t.Fatalf("%s event for %q has no match details", ev.Type, ev.Ref)
			}
			key := ev.Type + ":" + ev.Ref
			got := strings.Join([]string{itoa(ev.Match.PassIndex), ev.Match.Pass}, ":")
			if wantPass[key] != got {
				t.Fatalf("%s: pass %s, want %s", key, got, wantPass[key])
			}
			seen[key] = true
			if key == "amount_diff:R2" && (ev.Match.AmountDeltaMinor != -500 || strings.Join(ev.Match.Keys, ",") != "reference,date") {
				t.Fatalf("amount diff match = %+v", ev.Match)
			}
			if key == "timing_diff:R3" && ev.Match.DateDeltaDays != 17 {
				t.Fatalf("timing diff match = %+v", ev.Match)
			}
			if key == "match:" && ev.Match.Score == nil {
				t.Fatalf("name match has no score: %+v", ev.Match)
			}
		}
		if len(seen) != len(wantPass) {
			t.Fatalf("saw %v, want every pass kind in %v", seen, wantPass)
		}
	}

	t.Run("streaming", func(t *testing.T) {
		for _, format := range []string{"ndjson", "json", "json-stream"} {
			var buf bytes.Buffer
			w, err := NewResultWriter(format, &buf)
			if err != nil {
				t.Fatal(err)
			}
			idx := NewMemoryIndex()
			if err := ReconcileStreaming(context.Background(), "p", "l", "r", left, right, cfg, cfg, pair, idx, w, 0); err != nil {
				t.Fatal(err)
			}
			_ = idx.Close()
			check(t, pairEvents(t, format, buf.Bytes()), wantPass)
		}
	})
	t.Run("partitioned", func(t *testing.T) {
		onlyReference := pair
		onlyReference.Passes = pair.Passes[:1]
		var buf bytes.Buffer
		w, err := NewResultWriter("ndjson", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if err := ReconcilePartitioned(context.Background(), "p", "l", "r", left, right, cfg, cfg, onlyReference, w, 0, 2); err != nil {
			t.Fatal(err)
		}
		check(t, pairEvents(t, "ndjson", buf.Bytes()), map[string]string{
			"match:R1": "0:reference_one_to_one", "amount_diff:R2": "0:reference_one_to_one", "timing_diff:R3": "0:reference_one_to_one",
		})
	})
	t.Run("batch", func(t *testing.T) {
		l, err := parser.Parse("l", left, cfg)
		if err != nil {
			t.Fatal(err)
		}
		r, err := parser.Parse("r", right, cfg)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Reconcile("p", "l", "r", l, r, pair)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		check(t, pairEvents(t, "json", data), wantPass)
	})
}

type pairEvent struct {
	Type  string
	Ref   string
	Match *domain.MatchInfo
}

// decodeEvents flattens pair events from an NDJSON stream or a JSON result
// document into (type, left reference, match).
func pairEvents(t *testing.T, format string, data []byte) []pairEvent {
	t.Helper()
	type pairData struct {
		Left  domain.Transaction `json:"left"`
		Match *domain.MatchInfo  `json:"match"`
	}
	var events []pairEvent
	if format == "ndjson" {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var ev struct {
				Type string   `json:"type"`
				Data pairData `json:"data"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			switch ev.Type {
			case "match", "amount_diff", "timing_diff", "subset_sum_match":
				events = append(events, pairEvent{ev.Type, ev.Data.Left.Reference, ev.Data.Match})
			}
		}
		return events
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for key, typ := range map[string]string{"matched": "match", "amount_diff": "amount_diff", "timing_diff": "timing_diff", "subset_sum_matched": "subset_sum_match"} {
		var pairs []pairData
		if raw, ok := doc[key]; ok {
			if err := json.Unmarshal(raw, &pairs); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range pairs {
			events = append(events, pairEvent{typ, p.Left.Reference, p.Match})
		}
	}
	return events
}
