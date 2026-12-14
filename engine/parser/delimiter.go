package parser

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reconifyhq/reconify/config"
)

const (
	// delimiterSampleBytes bounds how much of a file DetectDelimiter reads.
	delimiterSampleBytes = 64 << 10
	// delimiterSampleRecords is the number of records, header included, whose
	// field counts DetectDelimiter compares.
	delimiterSampleRecords = 51
)

// delimiterCandidates are the separators DetectDelimiter considers, in
// tie-break order: comma wins any tie.
var delimiterCandidates = []rune{',', ';', '\t', '|'}

// ResolveDelimiter returns the field separator used to read filePath as a
// delimited file. An explicit parser.delimiter always wins. Otherwise .tsv
// files are tab-separated, .txt files are detected with DetectDelimiter, and
// every other file (.csv included) is comma-separated, so existing CSV
// sources keep their behaviour.
func ResolveDelimiter(filePath string, cfg config.ParserCfg) (rune, error) {
	if cfg.Delimiter != "" {
		delim, ok := config.ParseDelimiter(cfg.Delimiter)
		if !ok {
			return 0, fmt.Errorf("unsupported parser.delimiter %q (valid: \",\", \";\", \"\\t\", \"|\")", cfg.Delimiter)
		}
		return delim, nil
	}
	if delim, ok := DefaultDelimiter(filePath); ok {
		return delim, nil
	}
	return DetectDelimiter(filePath)
}

// DefaultDelimiter returns the separator a delimited file is read with when
// parser.delimiter is unset: tab for .tsv and comma for everything else
// except .txt, whose separator is detected from its content (ok is false).
func DefaultDelimiter(filePath string) (delim rune, ok bool) {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".tsv":
		return '\t', true
	case ".txt":
		return 0, false
	default:
		return ',', true
	}
}

// DetectDelimiter reads the header and first lines of filePath (at most 64
// KiB) and returns the separator they use. See DetectDelimiterSample.
func DetectDelimiter(filePath string) (rune, error) {
	sample, err := ReadDelimitedSample(filePath)
	if err != nil {
		return 0, err
	}
	return DetectDelimiterSample(sample), nil
}

// ReadDelimitedSample returns the first 64 KiB of filePath, cut after the
// last complete line when the file is longer, with any UTF-8 byte order mark
// removed. Delimiter and header row detection both read this sample.
func ReadDelimitedSample(filePath string) ([]byte, error) {
	f, err := os.Open(filePath) // #nosec G304 -- parser input paths are explicit CLI/config/user-selected files.
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", filePath, err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, delimiterSampleBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %q: %w", filePath, err)
	}
	sample := buf[:n]
	if n == len(buf) {
		// The file continues past the sample: drop the partial last line.
		if cut := bytes.LastIndexByte(sample, '\n'); cut > 0 {
			sample = sample[:cut+1]
		}
	}
	return bytes.TrimPrefix(sample, []byte("\xef\xbb\xbf")), nil
}

// SampleFromLine returns sample starting at its 1-based line, or nil when
// sample has fewer lines.
func SampleFromLine(sample []byte, line int) []byte {
	for ; line > 1; line-- {
		cut := bytes.IndexByte(sample, '\n')
		if cut < 0 {
			return nil
		}
		sample = sample[cut+1:]
	}
	return sample
}

// DelimiterShape reports how delim splits sample: the field count of its
// first record and whether the next records (up to 50) all have that count.
func DelimiterShape(sample []byte, delim rune) (headerFields int, consistent bool) {
	return delimiterShape(sample, delim)
}

// SampleRecord is one record of a delimited sample and the 1-based line it
// starts on.
type SampleRecord struct {
	Line   int
	Fields []string
}

// SampleRecords splits up to max lines of sample with delim, one record per
// line, tolerating records of any width and stray quotes, as title lines
// above a header often have. Each line is split on its own, so an unclosed
// quote cannot swallow the lines after it; a quoted cell spanning lines is
// split as separate lines, which is good enough to find a header. Blank lines
// are not records; the line numbers show where they were.
func SampleRecords(sample []byte, delim rune, max int) []SampleRecord {
	var records []SampleRecord
	for line := 1; len(sample) > 0 && len(records) < max; line++ {
		text := sample
		if cut := bytes.IndexByte(sample, '\n'); cut >= 0 {
			text, sample = sample[:cut], sample[cut+1:]
		} else {
			sample = nil
		}
		text = bytes.TrimSuffix(text, []byte("\r"))
		if len(bytes.TrimSpace(text)) == 0 {
			continue
		}
		r := csv.NewReader(bytes.NewReader(text))
		r.Comma = delim
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		r.TrimLeadingSpace = trimLeadingSpace(delim)
		record, err := r.Read()
		if err != nil {
			record = []string{string(text)}
		}
		records = append(records, SampleRecord{Line: line, Fields: record})
	}
	return records
}

// DetectDelimiterSample returns the separator, among ',', ';', '\t', and
// '|', that splits the header and the first records of sample consistently.
//
// Each candidate parses the sample with encoding/csv, so quoted fields that
// contain other candidates do not count. A candidate qualifies when the header
// has more than one field; a qualifying candidate whose sampled records all
// have the header's field count beats one that does not. Among equals, the
// candidate with more header fields wins, then the earlier candidate, so a
// tie resolves to comma. When no candidate splits the header, comma is
// returned.
func DetectDelimiterSample(sample []byte) rune {
	sample = bytes.TrimPrefix(sample, []byte("\xef\xbb\xbf"))
	best, bestFields, bestConsistent := ',', 0, false
	for _, candidate := range delimiterCandidates {
		fields, consistent := delimiterShape(sample, candidate)
		if fields < 2 {
			continue
		}
		better := bestFields == 0 ||
			(consistent && !bestConsistent) ||
			(consistent == bestConsistent && fields > bestFields)
		if better {
			best, bestFields, bestConsistent = candidate, fields, consistent
		}
	}
	return best
}

// delimiterShape parses up to delimiterSampleRecords records of sample with
// delim. It returns the header's field count and whether every later record
// has the same count. A parse error ends the scan as inconsistent; an error
// on the header reports zero fields.
func delimiterShape(sample []byte, delim rune) (headerFields int, consistent bool) {
	r := csv.NewReader(bytes.NewReader(sample))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = trimLeadingSpace(delim)
	r.ReuseRecord = true
	for i := 0; i < delimiterSampleRecords; i++ {
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return headerFields, false
		}
		if i == 0 {
			headerFields = len(record)
			continue
		}
		if len(record) != headerFields {
			return headerFields, false
		}
	}
	return headerFields, true
}

// trimLeadingSpace reports whether a reader with delim trims leading spaces.
// encoding/csv trims every leading whitespace rune, delimiter included, so
// trimming a tab-separated file would merge empty fields into the next one.
func trimLeadingSpace(delim rune) bool {
	return delim != '\t'
}

// singleColumnHint explains a header read as one column when another
// candidate separator would split it. It returns "" when there is nothing to
// suggest, including when parser.delimiter is set explicitly.
func singleColumnHint(headers []string, delim rune, cfg config.ParserCfg) string {
	if len(headers) != 1 || cfg.Delimiter != "" {
		return ""
	}
	for _, candidate := range delimiterCandidates {
		if candidate == delim || !strings.ContainsRune(headers[0], candidate) {
			continue
		}
		return fmt.Sprintf("the header was read as one column but contains %q; set parser.delimiter to %q if the file is %q-separated",
			string(candidate), string(candidate), string(candidate))
	}
	return ""
}
