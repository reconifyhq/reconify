package profile

import (
	"sort"
	"strings"

	"github.com/reconifyhq/reconify/schemas"
)

const (
	// maxTrackedDistinct bounds per-column value counting; a column with more
	// distinct values is high-cardinality and reports no value counts.
	maxTrackedDistinct = 1000
	// maxListedValues caps the value_counts list.
	maxListedValues = 50
)

// columnCollector accumulates per-column type-candidate match counts while
// streaming rows, so a --full scan of an arbitrarily large file costs O(1)
// memory per column instead of retaining every cell value for a final pass.
type columnCollector struct {
	sampleValues int
	rowsScanned  int
	stats        map[string]*columnStats
}

// columnStats holds running counters for one column. It never retains raw
// values beyond the bounded sample; every classification probe is applied to
// each value as it streams past in observeRow/observeValue.
type columnStats struct {
	nonEmpty int

	dateMatches         []int // parallel to dateLayouts
	divergentSlashDates bool
	amountMatches       []int // parallel to amountCombos
	intMatches          int
	boolMatches         int

	sawParenNegative bool
	// currency is the canonical code of the first currency symbol or code
	// seen, currencySymbol the token as written, and currencyRows how many
	// non-empty values carried one. mixedCurrency is set when two differ.
	currency       string
	currencySymbol string
	currencyRows   int
	mixedCurrency  bool

	sampleValues []string
	sampleSeen   map[string]struct{}

	// valueCounts counts trimmed values until more than maxTrackedDistinct
	// are seen, then is dropped (nil) for the rest of the scan.
	valueCounts map[string]int
}

func newColumnStats() *columnStats {
	return &columnStats{
		dateMatches:   make([]int, len(dateLayouts)),
		amountMatches: make([]int, len(amountCombos)),
		sampleSeen:    make(map[string]struct{}),
		valueCounts:   make(map[string]int),
	}
}

func newColumnCollector(sampleValues int) *columnCollector {
	return &columnCollector{
		sampleValues: sampleValues,
		stats:        make(map[string]*columnStats),
	}
}

func (c *columnCollector) observeRow(row map[string]string) {
	c.rowsScanned++
	for name, v := range row {
		s := c.stats[name]
		if s == nil {
			s = newColumnStats()
			c.stats[name] = s
		}
		if v == "" {
			continue
		}
		s.nonEmpty++
		s.observeValue(v)
		s.countValue(v)
		if c.sampleValues > 0 && len(s.sampleValues) < c.sampleValues {
			if _, seen := s.sampleSeen[v]; !seen {
				s.sampleSeen[v] = struct{}{}
				s.sampleValues = append(s.sampleValues, v)
			}
		}
	}
}

func (s *columnStats) countValue(v string) {
	if s.valueCounts == nil {
		return
	}
	v = strings.TrimSpace(v)
	if _, ok := s.valueCounts[v]; !ok && len(s.valueCounts) >= maxTrackedDistinct {
		s.valueCounts = nil
		return
	}
	s.valueCounts[v]++
}

// lowCardinalityValues returns the most frequent values of a categorical
// column: at most 20 distinct values with at least one repeat, or values
// repeating four times on average. Identifier columns (document numbers,
// descriptions) fail both tests.
func (s *columnStats) lowCardinalityValues() (int, []schemas.ValueCount) {
	distinct := len(s.valueCounts)
	if s.valueCounts == nil || distinct == 0 || distinct >= s.nonEmpty {
		return 0, nil
	}
	if distinct > 20 && distinct*4 > s.nonEmpty {
		return 0, nil
	}
	counts := make([]schemas.ValueCount, 0, distinct)
	for value, count := range s.valueCounts {
		counts = append(counts, schemas.ValueCount{Value: value, Count: count})
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].Count != counts[j].Count {
			return counts[i].Count > counts[j].Count
		}
		return counts[i].Value < counts[j].Value
	})
	if len(counts) > maxListedValues {
		counts = counts[:maxListedValues]
	}
	return distinct, counts
}

func (c *columnCollector) buildColumnProfile(name string) schemas.ColumnProfile {
	s := c.stats[name]
	if s == nil {
		s = newColumnStats()
	}

	col := schemas.ColumnProfile{
		Name:          name,
		NonEmptyCount: s.nonEmpty,
		NullCount:     c.rowsScanned - s.nonEmpty,
	}

	if s.nonEmpty == 0 {
		col.InferredType = typeEmpty
		col.Candidates = []schemas.TypeCandidate{{Type: typeEmpty, Confidence: 1}}
		return col
	}

	classification := classify(s)
	col.InferredType = classification.inferredType
	col.Ambiguous = classification.ambiguous
	col.Candidates = classification.candidates
	col.DateLayout = classification.dateLayout
	col.DateLayoutCandidates = classification.dateLayoutCandidates
	col.AmountFormat = classification.amountFormat
	if c.sampleValues > 0 {
		col.SampleValues = s.sampleValues
	}
	if col.InferredType != typeDate {
		col.DistinctCount, col.ValueCounts = s.lowCardinalityValues()
	}

	return col
}
