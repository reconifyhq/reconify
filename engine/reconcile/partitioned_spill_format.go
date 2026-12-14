package reconcile

import (
	"encoding/csv"
	"io"

	"github.com/reconifyhq/reconify/config"
)

// spillDelimiter separates the fields of every partition spill file.
//
// Spill files are an internal format, independent of the source format.
// Staging reads each source with that source's own delimiter and writes the
// raw cells back with encoding/csv, so partitions, duplicate spills, sorted
// group files, and carry-forward files are always comma-separated and quoted
// where a cell needs it (a "4 150,00" amount from a semicolon file stays one
// field). Nothing may read a spill file with the source's delimiter: raw
// readers use newSpillReader and parser reads use spillParserCfg.
const spillDelimiter = ','

// newSpillWriter returns a CSV writer for a spill file.
func newSpillWriter(w io.Writer) *csv.Writer {
	cw := csv.NewWriter(w)
	cw.Comma = spillDelimiter
	return cw
}

// newSpillReader returns a CSV reader for a spill file. encoding/csv quotes
// every cell that starts with a space when writing, so trimming leading space
// on read never alters a staged value.
func newSpillReader(r io.Reader) *csv.Reader {
	cr := csv.NewReader(r)
	cr.Comma = spillDelimiter
	cr.TrimLeadingSpace = true
	return cr
}

// spillParserCfg returns the source parser config with its format pinned to
// the spill format. Everything that shapes values (columns, decimal,
// thousands, multiplier, filter, duplicate policy) is kept: staged cells are
// the raw source cells, so they normalize exactly as they would in the source.
func spillParserCfg(cfg config.ParserCfg) config.ParserCfg {
	cfg.Type = "csv"
	cfg.Delimiter = string(spillDelimiter)
	// Staging drops the rows above parser.header_row: every spill file starts
	// with the header. The sidecars restore the physical rows.
	cfg.HeaderRow = 0
	// Staging already dropped rows that fail to parse (see
	// parser.NewRecordValidator). A spill re-parse must never skip one: the
	// row sidecars are positional, so a skipped row would shift every later
	// row's restored ID and location.
	cfg.OnRowError = config.RowErrorFail
	cfg.SkipBlankAmount = false
	// Staging tallied the balance in file order; spill files hold the rows
	// partition by partition, so a re-parse must not tally them again.
	cfg.Balance = nil
	return cfg
}
