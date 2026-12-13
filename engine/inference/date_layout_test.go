package inference

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reconifyhq/reconify/schemas"
)

// datedCSV writes one row per date with a distinct amount and reference, so
// rows of two files built from the same dates pair by amount and reference.
func datedCSV(t *testing.T, name string, dates []time.Time, layout string) string {
	t.Helper()
	var data strings.Builder
	data.WriteString("Date,Montant,Reference\n")
	for i, date := range dates {
		fmt.Fprintf(&data, "%s,%d.%02d,VIR%03d\n", date.Format(layout), 100+i*7, i%100, i)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// days returns n dates from start, repeating each date perDay times.
func days(start time.Time, n, perDay int) []time.Time {
	dates := make([]time.Time, 0, n*perDay)
	for i := 0; i < n; i++ {
		for j := 0; j < perDay; j++ {
			dates = append(dates, start.AddDate(0, 0, i))
		}
	}
	return dates
}

const (
	isoLayout      = "2006-01-02"
	monthFirst     = "01/02/2006"
	dayFirst       = "02/01/2006"
	dayFirstSlash  = "date_layout: 02/01/2006"
	monthFirstYAML = "date_layout: 01/02/2006"
)

func december(day int) time.Time { return time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC) }

func layoutWarning(p schemas.ConfigProposal, source string) *schemas.ProposalWarning {
	for i, w := range p.Warnings {
		if w.Code == schemas.ProposalWarningDateLayoutTie && w.Source == source {
			return &p.Warnings[i]
		}
	}
	return nil
}

func dateRole(t *testing.T, p schemas.ConfigProposal, source string) schemas.InferredRole {
	t.Helper()
	for _, s := range p.Sources {
		if s.Name != source {
			continue
		}
		for _, m := range s.Mappings {
			if m.Role == "date" {
				return m
			}
		}
	}
	t.Fatalf("no date mapping for %s", source)
	return schemas.InferredRole{}
}

// The reproduction from issue 169: a bank in ISO dates and a ledger in
// day-first dates whose days are all 12 or less.
func TestInferSettlesDayFirstFromOtherFile(t *testing.T) {
	dates := days(december(1), 11, 10)
	bank := datedCSV(t, "releve.csv", dates, isoLayout)
	ledger := datedCSV(t, "compta.csv", dates, dayFirst)

	got, cfg, err := InferWithConfig(context.Background(), bank, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" {
		t.Fatalf("status = %q, reasons %v", got.Status, got.Reasons)
	}
	if layout := cfg.Sources["right"].Parser.DateLayout; layout != dayFirst {
		t.Fatalf("right date_layout = %q, want %q", layout, dayFirst)
	}
	if !strings.Contains(got.ProposedYAML, dayFirstSlash) || strings.Contains(got.ProposedYAML, monthFirstYAML) {
		t.Fatalf("proposed YAML does not carry the day-first layout:\n%s", got.ProposedYAML)
	}
	w := layoutWarning(got, "right")
	if w == nil {
		t.Fatalf("missing date_layout_tie warning: %+v", got.Warnings)
	}
	if w.Column != "Date" || strings.Join(w.DateLayouts, ",") != monthFirst+","+dayFirst {
		t.Fatalf("warning = %+v", *w)
	}
	if layoutWarning(got, "left") != nil {
		t.Fatalf("the unambiguous ISO side has a layout warning: %+v", got.Warnings)
	}
}

// Both files day first within one month: the swapped reading of both agrees
// just as well, and both stay in order under either reading.
func TestInferNeedsInputWhenNothingSettlesTheLayout(t *testing.T) {
	dates := days(december(1), 11, 10)
	left := datedCSV(t, "bank.csv", dates, dayFirst)
	right := datedCSV(t, "ledger.csv", dates, dayFirst)

	got, err := Infer(context.Background(), left, right)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "needs_input" {
		t.Fatalf("status = %q, want needs_input", got.Status)
	}
	for _, source := range []string{"left", "right"} {
		if role := dateRole(t, got, source); role.Ready {
			t.Fatalf("%s date mapping is ready: %+v", source, role)
		}
		want := fmt.Sprintf("%s date column %q reads equally as %s and %s", source, "Date", monthFirst, dayFirst)
		if !strings.Contains(strings.Join(got.Reasons, "\n"), want) {
			t.Fatalf("reasons %v do not name %q", got.Reasons, want)
		}
	}
}

// Both files day first and crossing a month boundary with every day at most
// 12: the other file cannot settle it, but only day first keeps rows in order.
func TestInferSettlesDayFirstFromRowOrder(t *testing.T) {
	// 5 to 12 November, then 1 to 4 December.
	dates := append(days(time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), 8, 6), days(december(1), 4, 6)...)
	left := datedCSV(t, "bank.csv", dates, dayFirst)
	right := datedCSV(t, "ledger.csv", dates, dayFirst)

	got, cfg, err := InferWithConfig(context.Background(), left, right)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" {
		t.Fatalf("status = %q, reasons %v", got.Status, got.Reasons)
	}
	for _, source := range []string{"left", "right"} {
		if layout := cfg.Sources[source].Parser.DateLayout; layout != dayFirst {
			t.Fatalf("%s date_layout = %q, want %q", source, layout, dayFirst)
		}
		w := layoutWarning(got, source)
		if w == nil || !strings.Contains(w.Message, "in order") {
			t.Fatalf("%s: want a row-order date_layout_tie warning, got %+v", source, got.Warnings)
		}
	}
}

func TestInferLeavesSettledLayoutsAlone(t *testing.T) {
	dates := days(december(1), 20, 5) // includes days above 12
	bank := datedCSV(t, "releve.csv", dates, isoLayout)
	ledger := datedCSV(t, "compta.csv", dates, dayFirst)

	got, cfg, err := InferWithConfig(context.Background(), bank, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || cfg.Sources["right"].Parser.DateLayout != dayFirst {
		t.Fatalf("status %q, right layout %q", got.Status, cfg.Sources["right"].Parser.DateLayout)
	}
	for _, w := range got.Warnings {
		if w.Code == schemas.ProposalWarningDateLayoutTie {
			t.Fatalf("unexpected layout warning: %+v", w)
		}
	}
}

func TestInferSourceDateLayoutTie(t *testing.T) {
	tests := []struct {
		name       string
		dates      []time.Time
		wantReady  bool
		wantLayout string
	}{
		{name: "one_month_stays_ambiguous", dates: days(december(1), 11, 10), wantReady: false, wantLayout: monthFirst},
		{
			name:       "month_boundary_settles_by_order",
			dates:      append(days(time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), 8, 6), days(december(1), 4, 6)...),
			wantReady:  true,
			wantLayout: dayFirst,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := datedCSV(t, "ledger.csv", tt.dates, dayFirst)
			source, cfg, err := InferSource(context.Background(), path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DateLayout != tt.wantLayout {
				t.Fatalf("date_layout = %q, want %q", cfg.DateLayout, tt.wantLayout)
			}
			for _, m := range source.Mappings {
				if m.Role == "date" && m.Ready != tt.wantReady {
					t.Fatalf("date ready = %v, want %v: %+v", m.Ready, tt.wantReady, m)
				}
			}
		})
	}
}

func TestAgreementCountsPartnersWithinWindow(t *testing.T) {
	rows := []datedRow{
		{date: december(1), amount: 100, reference: "A"},
		{date: december(2), amount: 200},                 // partner by amount, 31 days off
		{date: december(3), amount: 300, reference: "C"}, // partner by reference only
		{date: december(4), amount: 400},                 // no partner
	}
	others := []datedRow{
		{date: december(2), amount: 100},
		{date: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC), amount: 200},
		{date: december(3), amount: 999, reference: "C"},
	}
	agree, partnered := agreement(rows, others)
	if agree != 2 || partnered != 3 {
		t.Fatalf("agreement = %d of %d, want 2 of 3", agree, partnered)
	}
}

func TestInOrder(t *testing.T) {
	asc := []datedRow{{date: december(1)}, {date: december(1)}, {date: december(3)}}
	desc := []datedRow{{date: december(3)}, {date: december(2)}, {date: december(2)}}
	mixed := []datedRow{{date: december(2)}, {date: december(1)}, {date: december(3)}}
	if !inOrder(asc) || !inOrder(desc) || inOrder(mixed) {
		t.Fatalf("inOrder: asc=%v desc=%v mixed=%v", inOrder(asc), inOrder(desc), inOrder(mixed))
	}
}
