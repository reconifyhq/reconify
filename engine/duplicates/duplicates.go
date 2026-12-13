// Package duplicates finds rows of one source that look like the same
// payment: exactly by key, or fuzzily by amount, date, and counterparty name.
package duplicates

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/matching"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

// DefaultMaxCandidates bounds the fuzzy comparisons of each row.
const DefaultMaxCandidates = 50

// probesPerCandidate bounds the amount buckets one row inspects, as a multiple
// of its candidate limit, so a wide tolerance over many distinct amounts stays
// linear in the number of rows.
const probesPerCandidate = 8

// Options selects the rules a scan applies. At least one must be enabled.
type Options struct {
	// Exact groups rows with identical non-empty keys (group_col, else ref_col).
	Exact bool
	// Fuzzy, when non-nil, groups rows that look like the same payment.
	Fuzzy *Fuzzy
}

// Fuzzy configures the fuzzy rule.
type Fuzzy struct {
	AmountToleranceMinor int64
	DateWindowDays       int
	// NameThreshold is the minimum name token overlap (Jaccard), in (0, 1].
	NameThreshold float64
	// MaxCandidates bounds the rows each row is compared with. Zero uses
	// DefaultMaxCandidates.
	MaxCandidates int
}

// Validate reports option values the scan cannot honour for cfg.
func (o Options) Validate(cfg config.ParserCfg) error {
	if !o.Exact && o.Fuzzy == nil {
		return errors.New("enable at least one rule (exact or fuzzy)")
	}
	if o.Exact && keyColumn(cfg) == "" {
		return errors.New("the exact rule needs ref_col or group_col")
	}
	if f := o.Fuzzy; f != nil {
		switch {
		case cfg.NameCol == "":
			return errors.New("the fuzzy rule needs name_col")
		case f.AmountToleranceMinor < 0:
			return errors.New("amount tolerance must not be negative")
		case f.DateWindowDays < 0:
			return errors.New("date window must not be negative")
		case !(f.NameThreshold > 0 && f.NameThreshold <= 1):
			return errors.New("name threshold must be greater than 0 and at most 1")
		case f.MaxCandidates < 0:
			return errors.New("max candidates must not be negative")
		}
	}
	return nil
}

func keyColumn(cfg config.ParserCfg) string {
	if cfg.GroupCol != "" {
		return cfg.GroupCol
	}
	return cfg.RefCol
}

// Find scans path with cfg and returns the duplicate groups. file is the name
// reported for the input. The result is deterministic: groups are ordered by
// their first row and rows by file position.
func Find(ctx context.Context, source, path, file string, cfg config.ParserCfg, opts Options) (schemas.Duplicates, error) {
	if err := opts.Validate(cfg); err != nil {
		return schemas.Duplicates{}, err
	}
	cfg.SkipRaw = true
	// Rows report the file as the caller names it, not the path opened.
	ctx = parser.WithLocationNames(ctx, map[string]string{path: file})
	var rows []domain.Transaction
	if err := parser.ParseEach(ctx, source, path, cfg, func(tx domain.Transaction, _ int) error {
		rows = append(rows, tx)
		return nil
	}); err != nil {
		return schemas.Duplicates{}, err
	}

	report := schemas.Duplicates{Schema: schemas.DuplicatesSchemaV1, Source: source, File: file, Groups: []schemas.DuplicateFinding{}}
	g := newGroups(rows)
	if opts.Exact {
		report.Rules.Exact = &schemas.ExactDuplicateRule{Column: keyColumn(cfg)}
		g.linkExact()
	}
	if f := opts.Fuzzy; f != nil {
		limit := f.MaxCandidates
		if limit == 0 {
			limit = DefaultMaxCandidates
		}
		report.Rules.Fuzzy = &schemas.FuzzyDuplicateRule{
			NameColumn: cfg.NameCol, AmountToleranceMinor: f.AmountToleranceMinor, DateWindowDays: f.DateWindowDays,
			NameThreshold: f.NameThreshold, MaxCandidates: limit,
		}
		if err := g.linkFuzzy(ctx, *f, limit, &report.Summary); err != nil {
			return schemas.Duplicates{}, err
		}
	}
	report.Summary.RowsScanned = len(rows)
	report.Groups = g.findings(&report.Summary)
	if report.Summary.CandidateLimitHits > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%d rows reached max_candidates (%d); some fuzzy pairs were not compared",
			report.Summary.CandidateLimitHits, report.Rules.Fuzzy.MaxCandidates))
	}
	return report, nil
}

// groups is a union-find over row positions. Each root tracks its group's
// date and amount span, whether a fuzzy link joined it, and the weakest such
// link.
type groups struct {
	rows   []domain.Transaction
	days   []int64
	parent []int
	minDay []int64
	maxDay []int64
	minAmt []int64
	maxAmt []int64
	fuzzy  []bool
	score  []float64
}

func newGroups(rows []domain.Transaction) *groups {
	n := len(rows)
	g := &groups{rows: rows, days: make([]int64, n), parent: make([]int, n), minDay: make([]int64, n), maxDay: make([]int64, n),
		minAmt: make([]int64, n), maxAmt: make([]int64, n), fuzzy: make([]bool, n), score: make([]float64, n)}
	for i, tx := range rows {
		day := civilDay(tx.Date)
		g.days[i], g.parent[i] = day, i
		g.minDay[i], g.maxDay[i] = day, day
		g.minAmt[i], g.maxAmt[i] = tx.Amount, tx.Amount
		g.score[i] = 1
	}
	return g
}

// civilDay counts calendar days, ignoring the time of day.
func civilDay(t time.Time) int64 {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

func (g *groups) find(i int) int {
	for g.parent[i] != i {
		g.parent[i] = g.parent[g.parent[i]]
		i = g.parent[i]
	}
	return i
}

// union joins the groups of a and b; the smaller root index wins so roots
// are stable.
func (g *groups) union(a, b int) (root int, merged bool) {
	ra, rb := g.find(a), g.find(b)
	if ra == rb {
		return ra, false
	}
	if rb < ra {
		ra, rb = rb, ra
	}
	g.parent[rb] = ra
	g.minDay[ra], g.maxDay[ra] = min(g.minDay[ra], g.minDay[rb]), max(g.maxDay[ra], g.maxDay[rb])
	g.minAmt[ra], g.maxAmt[ra] = min(g.minAmt[ra], g.minAmt[rb]), max(g.maxAmt[ra], g.maxAmt[rb])
	g.fuzzy[ra] = g.fuzzy[ra] || g.fuzzy[rb]
	g.score[ra] = math.Min(g.score[ra], g.score[rb])
	return ra, true
}

func (g *groups) linkExact() {
	first := map[string]int{}
	for i, tx := range g.rows {
		if tx.GroupKey == "" {
			continue
		}
		if j, ok := first[tx.GroupKey]; ok {
			g.union(j, i)
			continue
		}
		first[tx.GroupKey] = i
	}
}

// linkFuzzy compares each row with later rows of the same sign whose amount
// is within the tolerance and whose date is within the window, in a fixed
// order and at most limit times per row. A link joins two groups only when
// the merged group still fits within the window and the tolerance, so
// recurring payments do not chain into one group.
func (g *groups) linkFuzzy(ctx context.Context, f Fuzzy, limit int, summary *schemas.DuplicatesSummary) error {
	order := make([]int, 0, len(g.rows))
	tokens := make([]map[string]bool, len(g.rows))
	for i, tx := range g.rows {
		if tx.Amount == 0 {
			continue
		}
		if tokens[i] = matching.Tokenize(normalizeName(tx.Name)); len(tokens[i]) == 0 {
			continue
		}
		order = append(order, i)
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := order[a], order[b]
		if g.rows[x].Amount != g.rows[y].Amount {
			return g.rows[x].Amount < g.rows[y].Amount
		}
		if g.days[x] != g.days[y] {
			return g.days[x] < g.days[y]
		}
		return x < y
	})
	// Rows of one amount form a bucket, sorted by date. A row is compared
	// with later rows of its own bucket, then with the date range of each
	// higher bucket within the tolerance, so each pair is considered once.
	bucketEnd := make([]int, len(order))
	for pos := len(order) - 1; pos >= 0; pos-- {
		bucketEnd[pos] = pos + 1
		if pos+1 < len(order) && g.rows[order[pos+1]].Amount == g.rows[order[pos]].Amount {
			bucketEnd[pos] = bucketEnd[pos+1]
		}
	}
	window := int64(f.DateWindowDays)
	for pos, i := range order {
		if pos%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		amount, day := g.rows[i].Amount, g.days[i]
		compared, probes, limited := 0, 0, false
		compare := func(j int) {
			if compared == limit {
				limited = true
				return
			}
			compared++
			if !sameCurrency(g.rows[i].Currency, g.rows[j].Currency) {
				return
			}
			similarity := matching.TokenOverlap(tokens[i], tokens[j])
			if similarity < f.NameThreshold || !g.fits(i, j, window, f.AmountToleranceMinor) {
				return
			}
			if root, merged := g.union(i, j); merged {
				g.fuzzy[root] = true
				g.score[root] = math.Min(g.score[root], roundScore(similarity))
			}
		}
		for next := pos + 1; next < bucketEnd[pos] && !limited && g.days[order[next]]-day <= window; next++ {
			compare(order[next])
		}
		for start := bucketEnd[pos]; start < len(order) && !limited; start = bucketEnd[start] {
			if probes++; probes > limit*probesPerCandidate {
				limited = true
				break
			}
			other := g.rows[order[start]].Amount
			if other-amount > f.AmountToleranceMinor || (other > 0) != (amount > 0) {
				break
			}
			end := bucketEnd[start]
			first := start + sort.Search(end-start, func(k int) bool { return g.days[order[start+k]] >= day-window })
			for next := first; next < end && !limited && g.days[order[next]]-day <= window; next++ {
				compare(order[next])
			}
		}
		if limited {
			summary.CandidateLimitHits++
		}
	}
	return nil
}

// fits reports whether the groups of a and b together stay within the date
// window and the amount tolerance.
func (g *groups) fits(a, b int, window, tolerance int64) bool {
	ra, rb := g.find(a), g.find(b)
	if ra == rb {
		return true
	}
	return max(g.maxDay[ra], g.maxDay[rb])-min(g.minDay[ra], g.minDay[rb]) <= window &&
		max(g.maxAmt[ra], g.maxAmt[rb])-min(g.minAmt[ra], g.minAmt[rb]) <= tolerance
}

// normalizeName turns punctuation into spaces so "Acme, Inc." and "ACME Inc"
// share tokens.
func normalizeName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, name)
}

// sameCurrency treats an empty currency as unknown, which matches any.
func sameCurrency(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(a, b)
}

func roundScore(v float64) float64 { return math.Round(v*10000) / 10000 }

// findings lists groups of two or more rows in order of their first row.
func (g *groups) findings(summary *schemas.DuplicatesSummary) []schemas.DuplicateFinding {
	members := map[int][]int{}
	var roots []int
	for i := range g.rows {
		root := g.find(i)
		if len(members[root]) == 0 {
			roots = append(roots, root)
		}
		members[root] = append(members[root], i)
	}
	out := []schemas.DuplicateFinding{}
	for _, root := range roots {
		idx := members[root]
		if len(idx) < 2 {
			continue
		}
		finding := schemas.DuplicateFinding{
			Rule: schemas.DuplicateRuleExactKey, Score: 1,
			AmountDeltaMinor: g.maxAmt[root] - g.minAmt[root],
			DateDeltaDays:    int(g.maxDay[root] - g.minDay[root]),
			Transactions:     make([]domain.Transaction, 0, len(idx)),
		}
		if g.fuzzy[root] {
			finding.Rule, finding.Score = schemas.DuplicateRuleFuzzy, g.score[root]
			summary.FuzzyGroups++
		} else {
			finding.Key = g.rows[idx[0]].GroupKey
			summary.ExactGroups++
		}
		for n, i := range idx {
			finding.Transactions = append(finding.Transactions, g.rows[i])
			if n > 0 {
				summary.DuplicateRows++
				summary.DuplicateAmountMinor += g.rows[i].Amount
			}
		}
		out = append(out, finding)
	}
	summary.Groups = len(out)
	return out
}
