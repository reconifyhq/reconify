//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// Reasons a bank statement file is rejected, reported in
// StatementError.Reason.
const (
	// StatementReasonMalformed: the file breaks the format's syntax, for
	// example truncated XML or an unterminated OFX tag.
	StatementReasonMalformed = "malformed"
	// StatementReasonDoctypeForbidden: the file declares a DOCTYPE or
	// entities. Statements never need one, and refusing it rules out entity
	// expansion and external entity attacks.
	StatementReasonDoctypeForbidden = "doctype_forbidden"
	// StatementReasonDepthExceeded: elements nest deeper than any statement
	// does.
	StatementReasonDepthExceeded = "depth_exceeded"
	// StatementReasonUnsupportedDocument: the file is well formed but is not
	// a statement of the format, such as a camt.052 report or a pain.001
	// payment file read as camt053.
	StatementReasonUnsupportedDocument = "unsupported_document"
	// StatementReasonCharsetUnsupported: the file declares a character set
	// the parser cannot decode.
	StatementReasonCharsetUnsupported = "charset_unsupported"
	// StatementReasonExtraPrecision: the opening or closing balance has more
	// decimals than the multiplier can hold, under on_extra_precision: fail.
	StatementReasonExtraPrecision = "extra_precision"
)

// StatementReasons lists every StatementError reason.
var StatementReasons = []string{
	StatementReasonMalformed,
	StatementReasonDoctypeForbidden,
	StatementReasonDepthExceeded,
	StatementReasonUnsupportedDocument,
	StatementReasonCharsetUnsupported,
	StatementReasonExtraPrecision,
}

// maxStatementDepth bounds element nesting in XML and OFX statements. Real
// statements nest about a dozen levels deep.
const maxStatementDepth = 64

// StatementError reports a bank statement file that cannot be read as a
// whole: it is malformed, hostile, or not a statement of its format. Problems
// with one entry are *RowError instead, so parser.on_row_error applies.
type StatementError struct {
	// Format is the parser type: ofx, camt053, or mt940.
	Format string
	// Source is the configured source name, or "" outside a source mapping.
	Source string
	// File is the input path.
	File string
	// Line is the 1-based line where the problem was found, or 0.
	Line int
	// Reason is one of the StatementReason constants.
	Reason string
	// Detail describes the problem.
	Detail string
}

func (e *StatementError) Error() string {
	where := e.File
	if e.Source != "" {
		where = fmt.Sprintf("%s: source %q", where, e.Source)
	}
	if e.Line > 0 {
		where = fmt.Sprintf("%s: line %d", where, e.Line)
	}
	return fmt.Sprintf("%s: invalid %s statement (%s): %s", where, e.Format, e.Reason, e.Detail)
}

// statementEntry is one row of a statement: the canonical fields of an entry
// (or of one transaction detail under split_batches).
type statementEntry struct {
	fields map[string]string
	// line is the 1-based line the entry starts on.
	line int
	// rawBytes is the size of the entry in the file, for max_row_bytes.
	rawBytes int64
	// reason, when set, makes the row a *RowError instead: the entry is
	// present but cannot be read, such as an MT940 :61: line that does not
	// parse. column names the offending element.
	reason string
	column string
	value  string
}

// statementBalance is one balance a statement states.
type statementBalance struct {
	opening  bool
	amount   string // signed, "." decimal
	date     string // YYYY-MM-DD, or "" when the file gives none
	account  string
	currency string
	line     int
}

// statementInput is what a format reader needs: the opened input, its
// limits, and the identity used in errors.
type statementInput struct {
	format string
	source string
	file   string
	cfg    config.ParserCfg
	limits InputLimits
	// utf16 is set when the file began with a UTF-16 byte order mark and
	// the reader sees it transcoded to UTF-8.
	utf16 bool
}

// errorf returns a *StatementError for the input.
func (in *statementInput) errorf(line int, reason, format string, args ...any) *StatementError {
	return &StatementError{Format: in.format, Source: in.source, File: in.file, Line: line, Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// limit returns a *LimitError for the input.
func (in *statementInput) limit(limit string, value, maxValue, row int64) *LimitError {
	return &LimitError{Limit: limit, Value: value, Max: maxValue, Source: in.source, File: in.file, Row: row}
}

// statementReader reads one statement file, calling emit for every entry in
// file order and returning the balances the file states.
type statementReader func(ctx context.Context, in *statementInput, r io.Reader, emit func(statementEntry) error) ([]statementBalance, error)

func statementReaderFor(parserType string) (statementReader, bool) {
	switch parserType {
	case config.ParserTypeOFX:
		return readOFX, true
	case config.ParserTypeCAMT053:
		return readCAMT053, true
	case config.ParserTypeMT940:
		return readMT940, true
	default:
		return nil, false
	}
}

// openStatement checks MaxInputBytes and opens a statement file.
func openStatement(limits InputLimits, sourceName, filePath string) (*os.File, error) {
	if err := checkInputSize(limits, sourceName, filePath); err != nil {
		return nil, err
	}
	f, err := os.Open(filePath) // #nosec G304 -- parser input paths are explicit CLI/config/user-selected files.
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", filePath, err)
	}
	return f, nil
}

// statementText drops a UTF-8 byte order mark, which Windows tools often
// write and encoding/xml rejects as text before the root element, and
// transcodes a file that starts with a UTF-16 byte order mark to UTF-8. Any
// other input is returned as is, so a Latin-1 or Windows-1252 file keeps its
// bytes for the format's own charset handling. utf16 reports a transcoded
// file.
func statementText(br *bufio.Reader) (r *bufio.Reader, utf16 bool) {
	head, _ := br.Peek(3)
	switch {
	case len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF:
		_, _ = br.Discard(3)
		return br, false
	case len(head) >= 2 && (head[0] == 0xFF && head[1] == 0xFE || head[0] == 0xFE && head[1] == 0xFF):
		// ExpectBOM reads the mark and takes the byte order from it.
		dec := unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder()
		return bufio.NewReaderSize(transform.NewReader(br, dec), 1<<20), true
	}
	return br, false
}

// readStatementRows streams the canonical rows of a statement file, applying
// the row, cell, and row-size limits. fn receives each row with its 1-based
// position.
func readStatementRows(
	ctx context.Context,
	parserType, sourceName, filePath string,
	cfg config.ParserCfg,
	fn func(entry statementEntry, rowNum int) error,
) ([]statementBalance, error) {
	read, ok := statementReaderFor(parserType)
	if !ok {
		return nil, fmt.Errorf("unsupported parser type %q", parserType)
	}
	limits := LimitsFromContext(ctx)
	f, err := openStatement(limits, sourceName, filePath)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	in := &statementInput{format: parserType, source: sourceName, file: filePath, cfg: cfg, limits: limits}
	text, utf16 := statementText(bufio.NewReaderSize(f, 1<<20))
	in.utf16 = utf16
	rowNum := 0
	return read(ctx, in, text, func(entry statementEntry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rowNum++
		row := int64(rowNum)
		if err := checkRowCount(limits, sourceName, filePath, row); err != nil {
			return err
		}
		if limits.MaxRowBytes > 0 && entry.rawBytes > limits.MaxRowBytes {
			return in.limit(LimitMaxRowBytes, entry.rawBytes, limits.MaxRowBytes, row)
		}
		record := make([]string, 0, len(entry.fields))
		for _, v := range entry.fields {
			record = append(record, v)
		}
		if err := checkRecord(limits, sourceName, filePath, row, record); err != nil {
			return err
		}
		return fn(entry, rowNum)
	})
}

// parseStatementEach parses a bank statement file through the shared row
// pipeline: each entry's canonical fields are filtered, normalized, skipped
// on a row error per on_row_error, and tallied for the balance report.
func parseStatementEach(
	ctx context.Context,
	parserType, sourceName, filePath string,
	cfg config.ParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	cfg = cfg.WithStatementDefaults()
	normalizer, err := newRowNormalizer(sourceName, filePath, cfg)
	if err != nil {
		return err
	}
	normalizer.locationFile = LocationFile(ctx, filePath)
	filter := NewRowFilter(cfg.Filter)
	skips := newRowSkips(cfg, normalizer.locationFile)
	balance := &balanceTally{}
	accounts := newAccountSet()
	read, kept := 0, 0

	balances, err := readStatementRows(ctx, parserType, sourceName, filePath, cfg, func(entry statementEntry, rowNum int) error {
		read = rowNum
		accounts.add(entry.fields[config.StatementFieldAccount])
		if !filter.KeepMap(entry.fields) {
			return nil
		}
		kept++
		var tx Transaction
		var err error
		if entry.reason != "" {
			err = normalizer.rowError(rowNum, entry.column, entry.value, nil, entry.reason)
		} else {
			tx, err = normalizer.fromMap(entry.fields, rowNum, rowNum)
		}
		if err != nil {
			if err := skips.handle(err, ""); err != nil {
				return err
			}
			return nil
		}
		if entry.line != rowNum {
			tx.Location.Line = entry.line
		}
		if err := balance.add(tx, normalizer); err != nil {
			return err
		}
		return fn(tx, rowNum)
	})
	if err != nil {
		return err
	}
	if err := balance.setStatement(balances, accounts, cfg, parserType, sourceName, filePath); err != nil {
		return err
	}
	recordRead(ctx, sourceName, filePath, read, kept, skips, balance, normalizer)
	return nil
}

// rawStatementRowsEach streams the canonical rows of a statement file for
// profiling. Rows a reader could not split into fields are passed with the
// fields it could read.
func rawStatementRowsEach(ctx context.Context, parserType, filePath string, cfg config.ParserCfg, limit int, fn func(row map[string]string, rowNum int) error) ([]string, bool, error) {
	headers := append([]string(nil), config.StatementFields...)
	errStop := errors.New("stop")
	truncated := false
	_, err := readStatementRows(ctx, parserType, "", filePath, cfg.WithStatementDefaults(), func(entry statementEntry, rowNum int) error {
		if limit > 0 && rowNum > limit {
			truncated = true
			return errStop
		}
		return fn(entry.fields, rowNum)
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return headers, truncated, err
}

// newStatementFields returns an entry with every canonical field present and
// blank.
func newStatementFields() map[string]string {
	fields := make(map[string]string, len(config.StatementFields))
	for _, f := range config.StatementFields {
		fields[f] = ""
	}
	return fields
}

// accountSet counts the distinct accounts of a statement file.
type accountSet map[string]struct{}

func newAccountSet() accountSet { return accountSet{} }

func (s accountSet) add(account string) {
	account = strings.TrimSpace(account)
	if account != "" {
		s[account] = struct{}{}
	}
}

// signedAmount returns a statement amount in the canonical signed form:
// surrounding space removed, a comma decimal turned into a period, and a
// leading minus when negative is set. A value that is not a plain number is
// returned as is, so the normalizer reports it as a row error.
func signedAmount(value string, negative bool) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, ",") && !strings.Contains(value, ".") {
		value = strings.Replace(value, ",", ".", 1)
	}
	value = strings.TrimPrefix(value, "+")
	if value == "" || !negative {
		return value
	}
	if strings.HasPrefix(value, "-") {
		return strings.TrimPrefix(value, "-")
	}
	return "-" + value
}

// isoDate returns the YYYY-MM-DD date at the start of value, which may carry
// a time and offset after it. A value that does not start with one is
// returned as is, so the normalizer reports it as a row error.
func isoDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 && value[4] == '-' && value[7] == '-' && digits(value[0:4]) && digits(value[5:7]) && digits(value[8:10]) {
		return value[:10]
	}
	return value
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// decodeText returns s as UTF-8: unchanged when it is valid UTF-8, otherwise
// decoded as Windows-1252, the superset of ISO-8859-1 that OFX and MT940
// exports from older banking systems use.
func decodeText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	out, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return strings.ToValidUTF8(s, "�")
	}
	return out
}

// firstNonEmpty returns the first argument that is not blank after trimming.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
