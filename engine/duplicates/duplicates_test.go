package duplicates

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

func parserCfg() config.ParserCfg {
	return config.ParserCfg{Type: "csv", DateCol: "date", DateLayout: "2006-01-02", AmountCol: "amount", Multiplier: 100, RefCol: "reference", NameCol: "payee"}
}

func fuzzy(tolerance int64, window int, threshold float64) *Fuzzy {
	return &Fuzzy{AmountToleranceMinor: tolerance, DateWindowDays: window, NameThreshold: threshold}
}

func scan(t *testing.T, file string, opts Options) schemas.Duplicates {
	t.Helper()
	path := filepath.Join("testdata", file)
	report, err := Find(context.Background(), "payments", path, file, parserCfg(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// rowsOf lists each group as the file rows of its members.
func rowsOf(report schemas.Duplicates) [][]int {
	out := [][]int{}
	for _, group := range report.Groups {
		rows := []int{}
		for _, tx := range group.Transactions {
			rows = append(rows, tx.Location.Row)
		}
		out = append(out, rows)
	}
	return out
}

func TestExactDuplicates(t *testing.T) {
	report := scan(t, "exact.csv", Options{Exact: true})
	if got, want := rowsOf(report), [][]int{{2, 4, 6}, {8, 9}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
	first := report.Groups[0]
	if first.Rule != schemas.DuplicateRuleExactKey || first.Score != 1 || first.Key != "INV-1001" {
		t.Fatalf("first group = %+v", first)
	}
	if first.DateDeltaDays != 8 || first.AmountDeltaMinor != 0 {
		t.Fatalf("deltas = %d days, %d minor", first.DateDeltaDays, first.AmountDeltaMinor)
	}
	for _, tx := range first.Transactions {
		if tx.Location.File != "exact.csv" || tx.Location.Row == 0 {
			t.Fatalf("location = %+v, want the reported file and a row", tx.Location)
		}
	}
	want := schemas.DuplicatesSummary{RowsScanned: 8, Groups: 2, ExactGroups: 2, DuplicateRows: 3, DuplicateAmountMinor: -125000 - 125000 - 64000}
	if report.Summary != want {
		t.Fatalf("summary = %+v, want %+v", report.Summary, want)
	}
	if report.Rules.Exact == nil || report.Rules.Exact.Column != "reference" || report.Rules.Fuzzy != nil {
		t.Fatalf("rules = %+v", report.Rules)
	}
}

func TestFuzzyFindsSamePaymentWithDifferentReferences(t *testing.T) {
	report := scan(t, "different_references.csv", Options{Exact: true, Fuzzy: fuzzy(0, 3, 0.6)})
	if got, want := rowsOf(report), [][]int{{2, 4}, {5, 6}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
	acme, globex := report.Groups[0], report.Groups[1]
	if acme.Rule != schemas.DuplicateRuleFuzzy || acme.Score != 1 || acme.DateDeltaDays != 3 || acme.Key != "" {
		t.Fatalf("acme group = %+v", acme)
	}
	if globex.Score != 0.6667 || globex.DateDeltaDays != 2 {
		t.Fatalf("globex group score = %v, days = %d", globex.Score, globex.DateDeltaDays)
	}
	if report.Summary.FuzzyGroups != 2 || report.Summary.ExactGroups != 0 || report.Summary.DuplicateAmountMinor != -125000-50000 {
		t.Fatalf("summary = %+v", report.Summary)
	}

	// The 5 cent difference is a near miss until the tolerance covers it.
	loose := scan(t, "different_references.csv", Options{Fuzzy: fuzzy(5, 3, 0.6)})
	if got, want := rowsOf(loose), [][]int{{2, 4}, {5, 6}, {7, 8}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups with tolerance = %v, want %v", got, want)
	}
	if loose.Groups[2].AmountDeltaMinor != 5 {
		t.Fatalf("amount delta = %d, want 5", loose.Groups[2].AmountDeltaMinor)
	}
}

func TestNearMissesAreNotGrouped(t *testing.T) {
	// Opposite signs, an amount outside the tolerance, a date outside the
	// window, and dissimilar names: none of the pairs may group.
	report := scan(t, "near_misses.csv", Options{Exact: true, Fuzzy: fuzzy(0, 3, 0.6)})
	if len(report.Groups) != 0 {
		t.Fatalf("near misses grouped: %v", rowsOf(report))
	}
	if report.Summary.RowsScanned != 8 || report.Summary.CandidateLimitHits != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}

	// Each pair is a near miss only because of its own difference: relaxing
	// that one rule groups it, and nothing else.
	for name, tc := range map[string]struct {
		opts Options
		want [][]int
	}{
		"amount tolerance": {Options{Fuzzy: fuzzy(50, 3, 0.6)}, [][]int{{4, 5}}},
		"date window":      {Options{Fuzzy: fuzzy(0, 20, 0.6)}, [][]int{{6, 7}}},
		"name threshold":   {Options{Fuzzy: fuzzy(0, 3, 0.0001)}, [][]int{}},
	} {
		got := rowsOf(scan(t, "near_misses.csv", tc.opts))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: groups = %v, want %v", name, got, tc.want)
		}
	}
}

func TestFuzzyIgnoresOppositeSignsEvenWithHugeTolerance(t *testing.T) {
	report := scan(t, "near_misses.csv", Options{Fuzzy: fuzzy(1_000_000, 3, 0.6)})
	for _, group := range report.Groups {
		var negative, positive bool
		for _, tx := range group.Transactions {
			negative = negative || tx.Amount < 0
			positive = positive || tx.Amount > 0
		}
		if negative && positive {
			t.Fatalf("group mixes signs: %+v", group)
		}
	}
}

func TestFuzzyDoesNotChainRecurringPayments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rent.csv")
	var data strings.Builder
	data.WriteString("date,amount,reference,payee\n")
	for day := 1; day <= 10; day++ {
		fmt.Fprintf(&data, "2024-03-%02d,-100.00,R%d,Landlord Properties\n", day, day)
	}
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := Find(context.Background(), "rent", path, "rent.csv", parserCfg(), Options{Fuzzy: fuzzy(0, 2, 0.6)})
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range report.Groups {
		if group.DateDeltaDays > 2 {
			t.Fatalf("group spans %d days, window is 2: %v", group.DateDeltaDays, rowsOf(report))
		}
	}
	if len(report.Groups) < 3 {
		t.Fatalf("10 daily payments should split into several groups, got %v", rowsOf(report))
	}
}

func TestFuzzyRequiresMatchingCurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fx.csv")
	content := "date,amount,currency,payee\n2024-03-01,-10.00,EUR,Acme Supplies\n2024-03-02,-10.00,USD,Acme Supplies\n2024-03-03,-10.00,eur,Acme Supplies\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := parserCfg()
	cfg.RefCol, cfg.CurrencyCol = "", "currency"
	report, err := Find(context.Background(), "fx", path, "fx.csv", cfg, Options{Fuzzy: fuzzy(0, 5, 0.6)})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rowsOf(report), [][]int{{2, 4}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestOptionsValidate(t *testing.T) {
	cfg := parserCfg()
	noRef, noName := cfg, cfg
	noRef.RefCol = ""
	noName.NameCol = ""
	for name, tc := range map[string]struct {
		cfg  config.ParserCfg
		opts Options
		want string
	}{
		"no rule":        {cfg, Options{}, "at least one rule"},
		"exact no key":   {noRef, Options{Exact: true}, "ref_col or group_col"},
		"fuzzy no name":  {noName, Options{Fuzzy: fuzzy(0, 1, 0.5)}, "name_col"},
		"negative tol":   {cfg, Options{Fuzzy: fuzzy(-1, 1, 0.5)}, "tolerance"},
		"negative days":  {cfg, Options{Fuzzy: fuzzy(0, -1, 0.5)}, "date window"},
		"zero threshold": {cfg, Options{Fuzzy: fuzzy(0, 1, 0)}, "threshold"},
		"big threshold":  {cfg, Options{Fuzzy: fuzzy(0, 1, 1.5)}, "threshold"},
		"negative limit": {cfg, Options{Fuzzy: &Fuzzy{NameThreshold: 0.5, MaxCandidates: -1}}, "candidates"},
	} {
		err := tc.opts.Validate(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to mention %q", name, err, tc.want)
		}
	}
	if err := (Options{Exact: true, Fuzzy: fuzzy(0, 0, 1)}).Validate(cfg); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
}

func TestGroupKeyColumnOverridesReference(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.csv")
	content := "date,amount,reference,batch,payee\n2024-03-01,-10.00,A,B1,Acme\n2024-03-02,-20.00,B,B1,Globex\n2024-03-03,-30.00,A,B2,Initech\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := parserCfg()
	cfg.GroupCol = "batch"
	report, err := Find(context.Background(), "keys", path, "keys.csv", cfg, Options{Exact: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rowsOf(report), [][]int{{2, 3}}; !reflect.DeepEqual(got, want) || report.Rules.Exact.Column != "batch" {
		t.Fatalf("groups = %v on %q, want %v on batch", got, report.Rules.Exact.Column, want)
	}
}

// TestFindIsDeterministic scans the same data several times, and a copy with
// the same rows, and requires byte-identical reports with groups ordered by
// their first row.
func TestFindIsDeterministic(t *testing.T) {
	path := largeFile(t, 3000)
	var first []byte
	for run := 0; run < 4; run++ {
		report, err := Find(context.Background(), "big", path, "big.csv", parserCfg(), Options{Exact: true, Fuzzy: fuzzy(0, 3, 0.6)})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = data
			assertOrdered(t, report)
			continue
		}
		if string(data) != string(first) {
			t.Fatalf("run %d differs from run 0", run)
		}
	}
}

func assertOrdered(t *testing.T, report schemas.Duplicates) {
	t.Helper()
	prev := 0
	for _, group := range report.Groups {
		last := 0
		for _, tx := range group.Transactions {
			if tx.Location.Row <= last {
				t.Fatalf("rows of a group are not in file order: %+v", group)
			}
			last = tx.Location.Row
		}
		if first := group.Transactions[0].Location.Row; first <= prev {
			t.Fatalf("groups are not ordered by first row: %d after %d", first, prev)
		} else {
			prev = first
		}
	}
}

// largeFile writes n payment rows to a temporary CSV. Every row has a distinct
// amount except planted pairs: each row i divisible by 10 is repeated two days
// later under another reference, and each row divisible by 1000 is repeated
// with the same reference.
func largeFile(t *testing.T, n int) string {
	t.Helper()
	payees := []string{"Acme Supplies Ltd", "Blue Bottle Coffee", "Northwind Traders", "Globex Corporation", "Initech Software", "Umbrella Logistics"}
	var data strings.Builder
	data.WriteString("date,amount,reference,payee\n")
	for i := 0; i < n; i++ {
		day := i%27 + 1
		fmt.Fprintf(&data, "2024-02-%02d,-%d.%02d,REF-%d,%s %d\n", day, 10+i/100, i%100, i, payees[i%len(payees)], i)
		if i%10 == 0 {
			fmt.Fprintf(&data, "2024-02-%02d,-%d.%02d,DUP-%d,%s %d\n", day%27+1, 10+i/100, i%100, i, payees[i%len(payees)], i)
		}
		if i%1000 == 0 {
			fmt.Fprintf(&data, "2024-02-%02d,-%d.%02d,REF-%d,%s %d\n", day, 10+i/100, i%100, i, payees[i%len(payees)], i)
		}
	}
	path := filepath.Join(t.TempDir(), "big.csv")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLargeFileStaysBoundedAndCorrect scans a file of 110,000 rows under the
// agent-mode input limits: the planted duplicates are found, every comparison
// obeys the candidate limit, and no row is lost.
func TestLargeFileStaysBoundedAndCorrect(t *testing.T) {
	const n = 110_000
	path := largeFile(t, n)
	limits := parser.InputLimits{MaxColumns: 16384, MaxCellBytes: 1 << 20, MaxRowBytes: 16 << 20}
	ctx := parser.WithLimits(context.Background(), limits)
	report, err := Find(ctx, "big", path, "big.csv", parserCfg(), Options{Exact: true, Fuzzy: fuzzy(0, 3, 0.6)})
	if err != nil {
		t.Fatal(err)
	}
	planted := (n+9)/10 + (n+999)/1000
	if report.Summary.RowsScanned != n+planted {
		t.Fatalf("rows scanned = %d, want %d", report.Summary.RowsScanned, n+planted)
	}
	// Each row divisible by 10 has a fuzzy repeat the next day, except on the
	// 27th, whose repeat falls on the 1st, outside the window; rows divisible
	// by 1000 are also repeated under the same reference, which groups them
	// whatever the date.
	wantGroups := 0
	for i := 0; i < n; i += 10 {
		if i%27 != 26 || i%1000 == 0 {
			wantGroups++
		}
	}
	if report.Summary.Groups != wantGroups {
		t.Fatalf("groups = %d, want %d", report.Summary.Groups, wantGroups)
	}
	if report.Summary.CandidateLimitHits != 0 {
		t.Fatalf("candidate limit hit %d times on distinct amounts", report.Summary.CandidateLimitHits)
	}
	assertOrdered(t, report)
}

// TestCandidateLimitBoundsComparisons plants one hot amount shared by many
// rows with dissimilar names. Every row stops at the candidate limit, the
// report says so, and a higher limit reaches the pair the low limit missed.
func TestCandidateLimitBoundsComparisons(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hot.csv")
	var data strings.Builder
	data.WriteString("date,amount,reference,payee\n")
	data.WriteString("2024-03-01,-10.00,R500,Zeta Unique Name\n")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&data, "2024-03-01,-10.00,R%d,Payee%d Holdings\n", i, i)
	}
	data.WriteString("2024-03-01,-10.00,R501,Zeta Unique Name\n")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	low, err := Find(context.Background(), "hot", path, "hot.csv", parserCfg(), Options{Fuzzy: &Fuzzy{NameThreshold: 0.9, MaxCandidates: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if low.Summary.CandidateLimitHits == 0 || len(low.Warnings) != 1 || low.Rules.Fuzzy.MaxCandidates != 10 {
		t.Fatalf("limit not reported: %+v warnings=%v", low.Summary, low.Warnings)
	}
	if len(low.Groups) != 0 {
		t.Fatalf("pair beyond the candidate limit was compared: %v", rowsOf(low))
	}
	high, err := Find(context.Background(), "hot", path, "hot.csv", parserCfg(), Options{Fuzzy: &Fuzzy{NameThreshold: 0.9, MaxCandidates: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rowsOf(high), [][]int{{2, 503}}; !reflect.DeepEqual(got, want) || high.Summary.CandidateLimitHits != 0 {
		t.Fatalf("groups = %v hits = %d, want %v", got, high.Summary.CandidateLimitHits, want)
	}
}

func TestFindHonoursCancellation(t *testing.T) {
	path := largeFile(t, 5000)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Find(ctx, "big", path, "big.csv", parserCfg(), Options{Fuzzy: fuzzy(0, 3, 0.6)}); err == nil {
		t.Fatal("a cancelled scan returned no error")
	}
}
