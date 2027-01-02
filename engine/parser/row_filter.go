package parser

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
)

// RowFilter evaluates a source's parser.filter conditions on raw rows. A nil
// *RowFilter keeps every row.
type RowFilter struct {
	conds []filterCond
}

type filterCond struct {
	column string
	match  func(string) bool
}

// NewRowFilter compiles filter conditions. It returns nil when there are none.
func NewRowFilter(filter []config.RowFilterCfg) *RowFilter {
	if len(filter) == 0 {
		return nil
	}
	f := &RowFilter{conds: make([]filterCond, 0, len(filter))}
	for _, cond := range filter {
		var match func(string) bool
		switch {
		case cond.Equals != nil:
			want := strings.TrimSpace(*cond.Equals)
			match = func(v string) bool { return v == want }
		case cond.In != nil:
			set := make(map[string]struct{}, len(cond.In))
			for _, v := range cond.In {
				set[strings.TrimSpace(v)] = struct{}{}
			}
			match = func(v string) bool { _, ok := set[v]; return ok }
		case cond.Prefix != nil:
			prefix := strings.TrimSpace(*cond.Prefix)
			match = func(v string) bool { return strings.HasPrefix(v, prefix) }
		default:
			match = func(string) bool { return false }
		}
		f.conds = append(f.conds, filterCond{column: cond.Column, match: match})
	}
	return f
}

// Columns returns the filtered column names in configuration order.
func (f *RowFilter) Columns() []string {
	if f == nil {
		return nil
	}
	cols := make([]string, len(f.conds))
	for i, c := range f.conds {
		cols[i] = c.column
	}
	return cols
}

// BindHeaders resolves the filter columns against a header row (trimmed,
// case-insensitive, like column mappings). It fails when a filter column is
// missing, so a typo cannot silently drop every row.
func (f *RowFilter) BindHeaders(headers []string) (*BoundRowFilter, error) {
	if f == nil {
		return nil, nil
	}
	b := &BoundRowFilter{filter: f, idx: make([]int, len(f.conds))}
	for i, c := range f.conds {
		b.idx[i] = -1
		want := strings.ToLower(strings.TrimSpace(c.column))
		for j, h := range headers {
			if strings.ToLower(strings.TrimSpace(h)) == want {
				b.idx[i] = j
				break
			}
		}
		if b.idx[i] < 0 {
			return nil, fmt.Errorf("filter column %q not found in input fields", c.column)
		}
	}
	return b, nil
}

// KeepMap reports whether a keyed row (JSON, NDJSON) satisfies every
// condition. A missing key is treated as an empty value.
func (f *RowFilter) KeepMap(values map[string]string) bool {
	if f == nil {
		return true
	}
	for _, c := range f.conds {
		if !c.match(strings.TrimSpace(getMapCol(values, c.column))) {
			return false
		}
	}
	return true
}

// BoundRowFilter is a RowFilter resolved against one header row.
type BoundRowFilter struct {
	filter *RowFilter
	idx    []int
}

// Keep reports whether a positional record satisfies every condition. Cells
// past the end of a short record are empty.
func (b *BoundRowFilter) Keep(record []string) bool {
	if b == nil {
		return true
	}
	for i, c := range b.filter.conds {
		v := ""
		if b.idx[i] < len(record) {
			v = strings.TrimSpace(record[b.idx[i]])
		}
		if !c.match(v) {
			return false
		}
	}
	return true
}

// InputStats collects how many data rows each input file held, how many its
// source filter excluded, and how many were skipped because they failed to
// parse. Counts are recorded when a file is read to the end and keyed by
// source name and the path the caller passed, so internal re-reads of spill
// files never replace the counts of a configured input, and two sources
// filtering the same file keep separate counts. It is safe for concurrent use.
type InputStats struct {
	mu    sync.Mutex
	files map[inputKey]InputCount
}

type inputKey struct{ source, path string }

// InputCount is the row count of one fully read input file. RowsKept counts
// the rows that were parsed and handed on: RowsRead - RowsFiltered -
// RowsSkipped.
type InputCount struct {
	RowsRead     int
	RowsKept     int
	RowsFiltered int
	// RowsSkipped counts rows that failed to parse under on_row_error: skip;
	// Skipped lists the first domain.MaxSkippedRowsListed of them.
	RowsSkipped int
	Skipped     []domain.SkippedRow
	// Balance is the statement balance tallied over the kept rows; nil
	// unless the source configures parser.balance.
	Balance *BalanceCount
	// DataQuality counts kept rows a reader should know about.
	DataQuality
}

// DataQuality counts rows that entered matching with a value the input does
// not state exactly.
type DataQuality struct {
	// RowsRounded counts rows with an amount that had more decimals than the
	// multiplier can hold; Rounded lists the first
	// domain.MaxRoundedRowsListed of their rounded cells.
	RowsRounded int
	Rounded     []domain.RoundedRow
	// RowsWithoutCurrency counts rows whose Transaction.Currency is blank.
	RowsWithoutCurrency int
}

type inputStatsKey struct{}

// WithInputStats returns a context whose parses record into stats.
func WithInputStats(ctx context.Context, stats *InputStats) context.Context {
	return context.WithValue(ctx, inputStatsKey{}, stats)
}

// InputStatsFrom returns the collector ctx carries, if any.
func InputStatsFrom(ctx context.Context) (*InputStats, bool) {
	stats, ok := ctx.Value(inputStatsKey{}).(*InputStats)
	return stats, ok && stats != nil
}

// NewInputStats returns an empty collector.
func NewInputStats() *InputStats {
	return &InputStats{files: map[inputKey]InputCount{}}
}

// RecordInputStats stores the counts for source's read of path when ctx
// carries a collector. A later complete read replaces the earlier counts.
func RecordInputStats(ctx context.Context, source, path string, count InputCount) {
	stats, _ := ctx.Value(inputStatsKey{}).(*InputStats)
	if stats == nil {
		return
	}
	stats.mu.Lock()
	defer stats.mu.Unlock()
	stats.files[inputKey{source, path}] = count
}

// recordRead stores the counts of one parse loop: read data rows, rows the
// filter kept, the rows skips left out, the balance tallied, and what the
// normalizer noticed about the kept rows.
func recordRead(ctx context.Context, source, path string, read, passed int, skips *rowSkips, balance *balanceTally, n *rowNormalizer) {
	RecordInputStats(ctx, source, path, InputCount{
		RowsRead:     read,
		RowsKept:     passed - skips.count,
		RowsFiltered: read - passed,
		RowsSkipped:  skips.count,
		Skipped:      skips.rows,
		Balance:      balance.result(),
		DataQuality:  n.quality,
	})
}

// Lookup returns the counts recorded for source's read of path.
func (s *InputStats) Lookup(source, path string) (InputCount, bool) {
	if s == nil {
		return InputCount{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.files[inputKey{source, path}]
	return c, ok
}
