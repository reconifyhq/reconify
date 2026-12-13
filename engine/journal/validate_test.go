package journal

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Sensitive fixture values. Diagnostics must never echo them.
const (
	secretSource  = "SECRET-SOURCE"
	secretAccount = "SECRET-ACCOUNT"
	secretAmount  = 7345191
)

var occurred = time.Date(2026, 3, 14, 9, 30, 0, 0, time.UTC)

func entry(id string) Entry {
	return Entry{ID: id, OccurredAt: occurred, Source: secretSource}
}

func debit(id, entryID, currency string, amount int64) Line {
	return Line{ID: id, EntryID: entryID, AccountID: secretAccount + "-D", Currency: currency, Direction: Debit, Amount: amount}
}

func credit(id, entryID, currency string, amount int64) Line {
	return Line{ID: id, EntryID: entryID, AccountID: secretAccount + "-C", Currency: currency, Direction: Credit, Amount: amount}
}

func reversing(id, target string) Entry {
	e := entry(id)
	e.Reverses = target
	return e
}

func replacing(id, target string) Entry {
	e := entry(id)
	e.Replaces = target
	return e
}

func balanced(id string, totals ...CurrencyTotal) Result {
	return Result{EntryID: id, Status: StatusBalanced, Totals: totals, Reasons: []Reason{}}
}

type fixture struct {
	name    string
	entries []Entry
	lines   []Line
	want    Report
}

var fixtures = []fixture{
	{
		name:    "balanced single currency",
		entries: []Entry{entry("E1")},
		lines:   []Line{debit("L1", "E1", "USD", secretAmount), credit("L2", "E1", "USD", secretAmount)},
		want: Report{
			Results: []Result{balanced("E1", CurrencyTotal{"USD", secretAmount, secretAmount})},
			Reasons: []Reason{},
		},
	},
	{
		name:    "balanced multiple currencies sorted by currency",
		entries: []Entry{entry("E1")},
		lines: []Line{
			debit("L1", "E1", "USD", 500), credit("L2", "E1", "USD", 500),
			debit("L3", "E1", "EUR", 300), credit("L4", "E1", "EUR", 200), credit("L5", "E1", "EUR", 100),
		},
		want: Report{
			Results: []Result{balanced("E1", CurrencyTotal{"EUR", 300, 300}, CurrencyTotal{"USD", 500, 500})},
			Reasons: []Reason{},
		},
	},
	{
		name:    "unbalanced single currency",
		entries: []Entry{entry("E1")},
		lines:   []Line{debit("L1", "E1", "USD", secretAmount), credit("L2", "E1", "USD", secretAmount-1)},
		want: Report{
			Results: []Result{{
				EntryID: "E1", Status: StatusUnbalanced,
				Totals:  []CurrencyTotal{{"USD", secretAmount, secretAmount - 1}},
				Reasons: []Reason{{Code: CodeCurrencyUnbalanced, EntryID: "E1", Currency: "USD"}},
			}},
			Reasons: []Reason{},
		},
	},
	{
		name:    "currencies balance independently",
		entries: []Entry{entry("E1")},
		lines:   []Line{debit("L1", "E1", "USD", 100), credit("L2", "E1", "EUR", 100)},
		want: Report{
			Results: []Result{{
				EntryID: "E1", Status: StatusUnbalanced,
				Totals: []CurrencyTotal{{"EUR", 0, 100}, {"USD", 100, 0}},
				Reasons: []Reason{
					{Code: CodeCurrencyUnbalanced, EntryID: "E1", Currency: "EUR"},
					{Code: CodeCurrencyUnbalanced, EntryID: "E1", Currency: "USD"},
				},
			}},
			Reasons: []Reason{},
		},
	},
	{
		name:    "results sorted by entry ID",
		entries: []Entry{entry("E2"), entry("E1")},
		lines: []Line{
			debit("L3", "E2", "NGN", 5), credit("L4", "E2", "NGN", 4),
			debit("L1", "E1", "NGN", 9), credit("L2", "E1", "NGN", 9),
		},
		want: Report{
			Results: []Result{
				balanced("E1", CurrencyTotal{"NGN", 9, 9}),
				{
					EntryID: "E2", Status: StatusUnbalanced,
					Totals:  []CurrencyTotal{{"NGN", 5, 4}},
					Reasons: []Reason{{Code: CodeCurrencyUnbalanced, EntryID: "E2", Currency: "NGN"}},
				},
			},
			Reasons: []Reason{},
		},
	},
	{
		name: "missing entry fields",
		entries: []Entry{
			{ID: "E1"},
			{OccurredAt: occurred, Source: secretSource},
		},
		lines: []Line{debit("L1", "E1", "USD", 1), credit("L2", "E1", "USD", 1)},
		want: Report{
			Results: []Result{{
				EntryID: "E1", Status: StatusInvalid,
				Totals: []CurrencyTotal{{"USD", 1, 1}},
				Reasons: []Reason{
					{Code: CodeEntryMissingOccurredAt, EntryID: "E1", Position: 1},
					{Code: CodeEntryMissingSource, EntryID: "E1", Position: 1},
				},
			}},
			Reasons: []Reason{{Code: CodeEntryMissingID, Position: 2}},
		},
	},
	{
		name:    "duplicate entry ID and entry without lines",
		entries: []Entry{entry("E1"), entry("E1"), entry("E2")},
		lines:   []Line{debit("L1", "E1", "USD", 1), credit("L2", "E1", "USD", 1)},
		want: Report{
			Results: []Result{
				{
					EntryID: "E1", Status: StatusInvalid,
					Totals:  []CurrencyTotal{{"USD", 1, 1}},
					Reasons: []Reason{{Code: CodeEntryDuplicateID, EntryID: "E1", Position: 2}},
				},
				{
					EntryID: "E2", Status: StatusInvalid,
					Totals:  []CurrencyTotal{},
					Reasons: []Reason{{Code: CodeEntryNoLines, EntryID: "E2"}},
				},
			},
			Reasons: []Reason{},
		},
	},
	{
		name:    "invalid lines are excluded from totals",
		entries: []Entry{entry("E1")},
		lines: []Line{
			debit("L1", "E1", "USD", 10),
			credit("L2", "E1", "USD", 10),
			{ID: "", EntryID: "E1", AccountID: secretAccount, Currency: "USD", Direction: Debit, Amount: 5},
			{ID: "L4", EntryID: "E1", AccountID: "", Currency: "USD", Direction: Credit, Amount: 5},
			{ID: "L5", EntryID: "E1", AccountID: secretAccount, Currency: "", Direction: Debit, Amount: secretAmount},
			{ID: "L6", EntryID: "E1", AccountID: secretAccount, Currency: "usd", Direction: Debit, Amount: secretAmount},
			{ID: "L7", EntryID: "E1", AccountID: secretAccount, Currency: "USD", Direction: "DR", Amount: secretAmount},
			{ID: "L8", EntryID: "E1", AccountID: secretAccount, Currency: "USD", Direction: Credit, Amount: 0},
			{ID: "L9", EntryID: "E1", AccountID: secretAccount, Currency: "USD", Direction: Credit, Amount: -secretAmount},
			credit("L1", "E1", "EUR", 3),
		},
		want: Report{
			Results: []Result{{
				EntryID: "E1", Status: StatusInvalid,
				Totals: []CurrencyTotal{{"EUR", 0, 3}, {"USD", 15, 15}},
				Reasons: []Reason{
					{Code: CodeCurrencyUnbalanced, EntryID: "E1", Currency: "EUR"},
					{Code: CodeLineDuplicateID, EntryID: "E1", LineID: "L1", Position: 10},
					{Code: CodeLineInvalidCurrency, EntryID: "E1", LineID: "L6", Position: 6},
					{Code: CodeLineInvalidDirection, EntryID: "E1", LineID: "L7", Position: 7},
					{Code: CodeLineMissingAccountID, EntryID: "E1", LineID: "L4", Position: 4},
					{Code: CodeLineMissingCurrency, EntryID: "E1", LineID: "L5", Position: 5},
					{Code: CodeLineMissingID, EntryID: "E1", Position: 3},
					{Code: CodeLineNonPositiveAmt, EntryID: "E1", LineID: "L8", Position: 8},
					{Code: CodeLineNonPositiveAmt, EntryID: "E1", LineID: "L9", Position: 9},
				},
			}},
			Reasons: []Reason{},
		},
	},
	{
		name:    "lines without a present entry",
		entries: []Entry{entry("E1")},
		lines: []Line{
			debit("L1", "E1", "USD", 1), credit("L2", "E1", "USD", 1),
			debit("L3", "E9", "USD", secretAmount),
			{ID: "L4", AccountID: secretAccount, Currency: "USD", Direction: Credit, Amount: secretAmount},
		},
		want: Report{
			Results: []Result{balanced("E1", CurrencyTotal{"USD", 1, 1})},
			Reasons: []Reason{
				{Code: CodeLineMissingEntryID, LineID: "L4", Position: 4},
				{Code: CodeLineUnknownEntry, EntryID: "E9", LineID: "L3", Position: 3},
			},
		},
	},
	{
		name:    "total overflow is reported, not wrapped",
		entries: []Entry{entry("E1")},
		lines: []Line{
			debit("L1", "E1", "USD", math.MaxInt64), debit("L2", "E1", "USD", 1),
			credit("L3", "E1", "USD", math.MaxInt64),
			debit("L4", "E1", "EUR", 2), credit("L5", "E1", "EUR", 2),
		},
		want: Report{
			Results: []Result{{
				EntryID: "E1", Status: StatusInvalid,
				Totals:  []CurrencyTotal{{"EUR", 2, 2}},
				Reasons: []Reason{{Code: CodeCurrencyTotalOverflow, EntryID: "E1", Currency: "USD"}},
			}},
			Reasons: []Reason{},
		},
	},
	{
		name:    "valid reversal and replacement links",
		entries: []Entry{entry("E1"), reversing("E2", "E1"), replacing("E3", "E1")},
		lines: []Line{
			debit("L1", "E1", "USD", 40), credit("L2", "E1", "USD", 40),
			debit("L3", "E2", "USD", 40), credit("L4", "E2", "USD", 40),
			debit("L5", "E3", "USD", 45), credit("L6", "E3", "USD", 45),
		},
		want: Report{
			Results: []Result{
				balanced("E1", CurrencyTotal{"USD", 40, 40}),
				balanced("E2", CurrencyTotal{"USD", 40, 40}),
				balanced("E3", CurrencyTotal{"USD", 45, 45}),
			},
			Reasons: []Reason{},
		},
	},
	{
		name: "invalid correction links",
		entries: []Entry{
			reversing("E1", "E1"),
			replacing("E2", "E2"),
			reversing("E3", "E404"),
			replacing("E4", "E404"),
			{OccurredAt: occurred, Source: secretSource, Reverses: "E404"},
		},
		lines: []Line{
			debit("L1", "E1", "USD", 1), credit("L2", "E1", "USD", 1),
			debit("L3", "E2", "USD", 1), credit("L4", "E2", "USD", 1),
			debit("L5", "E3", "USD", 1), credit("L6", "E3", "USD", 1),
			debit("L7", "E4", "USD", 1), credit("L8", "E4", "USD", 2),
		},
		want: Report{
			Results: []Result{
				{
					EntryID: "E1", Status: StatusInvalid, Totals: []CurrencyTotal{{"USD", 1, 1}},
					Reasons: []Reason{{Code: CodeEntryReversesSelf, EntryID: "E1", Position: 1}},
				},
				{
					EntryID: "E2", Status: StatusInvalid, Totals: []CurrencyTotal{{"USD", 1, 1}},
					Reasons: []Reason{{Code: CodeEntryReplacesSelf, EntryID: "E2", Position: 2}},
				},
				{
					EntryID: "E3", Status: StatusInvalid, Totals: []CurrencyTotal{{"USD", 1, 1}},
					Reasons: []Reason{{Code: CodeEntryReversesUnknown, EntryID: "E3", Position: 3}},
				},
				{
					EntryID: "E4", Status: StatusInvalid, Totals: []CurrencyTotal{{"USD", 1, 2}},
					Reasons: []Reason{
						{Code: CodeCurrencyUnbalanced, EntryID: "E4", Currency: "USD"},
						{Code: CodeEntryReplacesUnknown, EntryID: "E4", Position: 4},
					},
				},
			},
			Reasons: []Reason{
				{Code: CodeEntryMissingID, Position: 5},
				{Code: CodeEntryReversesUnknown, Position: 5},
			},
		},
	},
	{
		name: "empty input",
		want: Report{Results: []Result{}, Reasons: []Reason{}},
	},
}

func TestValidateFixtures(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			got := Validate(tc.entries, tc.lines)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("report mismatch\n got: %s\nwant: %s", mustJSON(t, got), mustJSON(t, tc.want))
			}
			wantBalanced := len(tc.want.Reasons) == 0
			for _, result := range tc.want.Results {
				wantBalanced = wantBalanced && result.Status == StatusBalanced
			}
			if got.Balanced() != wantBalanced {
				t.Fatalf("Balanced() = %v, want %v", got.Balanced(), wantBalanced)
			}
		})
	}
}

func TestValidateDoesNotModifyInput(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			entries := slices.Clone(tc.entries)
			lines := slices.Clone(tc.lines)
			Validate(entries, lines)
			if !reflect.DeepEqual(entries, tc.entries) || !reflect.DeepEqual(lines, tc.lines) {
				t.Fatal("Validate modified its input")
			}
		})
	}
}

func TestValidateIsIndependentOfInputOrder(t *testing.T) {
	// Without position-bearing reasons, reordering records must not change
	// the report.
	entries := []Entry{entry("E3"), reversing("E2", "E3"), entry("E1")}
	lines := []Line{
		debit("L1", "E1", "USD", 7), credit("L2", "E1", "USD", 6),
		debit("L3", "E2", "EUR", 4), credit("L4", "E2", "EUR", 4), debit("L5", "E2", "GBP", 1),
		debit("L6", "E3", "USD", 2), credit("L7", "E3", "USD", 2),
	}
	want := Validate(entries, lines)
	for i := range 20 {
		shuffledEntries := slices.Clone(entries)
		shuffledLines := slices.Clone(lines)
		rotate(shuffledEntries, i)
		rotate(shuffledLines, i*3)
		if i%2 == 1 {
			slices.Reverse(shuffledLines)
		}
		if got := Validate(shuffledEntries, shuffledLines); !reflect.DeepEqual(got, want) {
			t.Fatalf("order %d changed the report\n got: %s\nwant: %s", i, mustJSON(t, got), mustJSON(t, want))
		}
	}
}

func TestDiagnosticsOmitSensitiveValues(t *testing.T) {
	forbidden := []string{secretSource, secretAccount, strconv.Itoa(secretAmount), "usd", "DR"}
	for _, tc := range fixtures {
		report := Validate(tc.entries, tc.lines)
		reasons := slices.Clone(report.Reasons)
		for _, result := range report.Results {
			reasons = append(reasons, result.Reasons...)
		}
		for _, reason := range reasons {
			for _, text := range []string{reason.String(), string(mustJSON(t, reason))} {
				for _, value := range forbidden {
					if strings.Contains(text, value) {
						t.Errorf("%s: diagnostic %q contains %q", tc.name, text, value)
					}
				}
			}
		}
	}
}

func rotate[T any](s []T, n int) {
	if len(s) == 0 {
		return
	}
	n %= len(s)
	slices.Reverse(s[:n])
	slices.Reverse(s[n:])
	slices.Reverse(s)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
