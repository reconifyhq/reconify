//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/xuri/excelize/v2"
)

const limitsCSVHeader = "date,description,amount,ref_id,currency\n"

func parseWithLimits(path string, cfg config.ParserCfg, limits InputLimits) ([]Transaction, error) {
	var txns []Transaction
	err := ParseEach(WithLimits(context.Background(), limits), "bank", path, cfg, func(tx Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	})
	return txns, err
}

func requireLimit(t *testing.T, err error, limit string, maxValue int64) *LimitError {
	t.Helper()
	var limitErr *LimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("error = %v, want *LimitError for %s", err, limit)
	}
	if limitErr.Limit != limit || limitErr.Max != maxValue || limitErr.Value <= maxValue {
		t.Fatalf("limit error = %+v, want limit %s with max %d and value above it", limitErr, limit, maxValue)
	}
	return limitErr
}

// allocatedDuring reports bytes allocated while fn runs.
func allocatedDuring(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func writeLimitFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func csvRows(n int) string {
	var b strings.Builder
	b.WriteString(limitsCSVHeader)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "2024-01-%02d,Payment %d,%d.00,REF-%d,USD\n", i%28+1, i, i, i)
	}
	return b.String()
}

func TestLimits_ZeroValueKeepsHistoricalBehaviour(t *testing.T) {
	path := writeLimitFile(t, "input.csv", csvRows(5))
	want, err := Parse("bank", path, baseParserCfg("csv"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseWithLimits(path, baseParserCfg("csv"), InputLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("zero limits changed output:\n got %+v\nwant %+v", got, want)
	}
}

func TestLimits_MaxInputBytesCheckedBeforeParsing(t *testing.T) {
	content := csvRows(50)
	for _, ext := range []string{"csv", "json", "xlsx"} {
		t.Run(ext, func(t *testing.T) {
			// The size check runs before the format is read, so the bytes need not
			// be valid for the extension.
			path := writeLimitFile(t, "input."+ext, content)
			_, err := parseWithLimits(path, baseParserCfg(ext), InputLimits{MaxInputBytes: int64(len(content)) - 1})
			limitErr := requireLimit(t, err, LimitMaxInputBytes, int64(len(content))-1)
			if limitErr.Value != int64(len(content)) || limitErr.Source != "bank" || limitErr.File != path {
				t.Fatalf("limit error = %+v", limitErr)
			}
		})
	}
	path := writeLimitFile(t, "input.csv", content)
	if _, err := parseWithLimits(path, baseParserCfg("csv"), InputLimits{MaxInputBytes: int64(len(content))}); err != nil {
		t.Fatalf("file exactly at the limit should parse: %v", err)
	}
}

func TestLimits_CSVMaxRows(t *testing.T) {
	path := writeLimitFile(t, "input.csv", csvRows(10))
	if got, err := parseWithLimits(path, baseParserCfg("csv"), InputLimits{MaxRows: 10}); err != nil || len(got) != 10 {
		t.Fatalf("10 rows at max_rows=10: got %d rows, err %v", len(got), err)
	}
	_, err := parseWithLimits(path, baseParserCfg("csv"), InputLimits{MaxRows: 9})
	if limitErr := requireLimit(t, err, LimitMaxRows, 9); limitErr.Row != 10 {
		t.Fatalf("row = %d, want 10", limitErr.Row)
	}
}

// TestLimits_CSVOneVeryLongLine is the oversized-record acceptance case: a
// single 64 MiB field must fail without encoding/csv buffering the record.
func TestLimits_CSVOneVeryLongLine(t *testing.T) {
	const fieldBytes = 64 << 20
	path := filepath.Join(t.TempDir(), "long.csv")
	f, err := os.Create(path) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(limitsCSVHeader + "2024-01-01,"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(f, repeatReader('x'), fieldBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(",1.00,REF-1,USD\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		limits InputLimits
		limit  string
		max    int64
	}{
		{"cell", InputLimits{MaxCellBytes: 1 << 20}, LimitMaxCellBytes, 1 << 20},
		{"row", InputLimits{MaxRowBytes: 1 << 20}, LimitMaxRowBytes, 1 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parseErr error
			allocated := allocatedDuring(func() {
				_, parseErr = parseWithLimits(path, baseParserCfg("csv"), tc.limits)
			})
			if limitErr := requireLimit(t, parseErr, tc.limit, tc.max); limitErr.Row != 1 {
				t.Fatalf("row = %d, want 1", limitErr.Row)
			}
			if allocated > 16<<20 {
				t.Fatalf("allocated %d bytes reading a %d-byte field; the record was buffered", allocated, fieldBytes)
			}
		})
	}
}

func TestLimits_CSVColumns(t *testing.T) {
	wide := "a" + strings.Repeat(",a", 9) + "\n"
	path := writeLimitFile(t, "wide.csv", wide)
	_, err := ReadInputHeaders(WithLimits(context.Background(), InputLimits{MaxColumns: 5}), path, config.ParserCfg{})
	if limitErr := requireLimit(t, err, LimitMaxColumns, 5); limitErr.Row != 0 || limitErr.Value != 6 {
		t.Fatalf("header breach = %+v, want value 6 on the header (row 0)", limitErr)
	}
	if _, err := ReadInputHeaders(WithLimits(context.Background(), InputLimits{MaxColumns: 10}), path, config.ParserCfg{}); err != nil {
		t.Fatalf("10 columns at max_columns=10: %v", err)
	}
}

// TestLimits_CSVGuardMatchesEncodingCSV checks the byte-level guard against
// RFC 4180 edge cases: quoted delimiters, quoted line breaks, escaped quotes,
// leading spaces, CRLF, and blank lines. Under limits that are exactly met,
// the guarded reader must return the same records and raise no breach.
func TestLimits_CSVGuardMatchesEncodingCSV(t *testing.T) {
	content := "id,note\r\n" +
		"1,\"a,b\"\r\n" +
		"\r\n" +
		"2,\"line1\nline2\"\n" +
		"3, \"say \"\"hi\"\"\"\n" +
		"4,plain\n"
	path := writeLimitFile(t, "edge.csv", content)

	read := func(limits InputLimits) ([][]string, error) {
		in, err := OpenCSV(WithLimits(context.Background(), limits), "", path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = in.Close() }()
		var records [][]string
		for {
			record, err := in.Read()
			if err == io.EOF {
				return records, nil
			}
			if err != nil {
				return records, err
			}
			records = append(records, record)
		}
	}
	want, err := read(InputLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 5 || want[2][1] != "line1\nline2" || want[3][1] != `say "hi"` {
		t.Fatalf("unexpected baseline records: %q", want)
	}
	tight := InputLimits{MaxRows: 4, MaxColumns: 2, MaxCellBytes: int64(len("line1\nline2")), MaxRowBytes: 64}
	got, err := read(tight)
	if err != nil {
		t.Fatalf("limits exactly met must not breach: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("guarded records differ:\n got %q\nwant %q", got, want)
	}

	_, err = read(InputLimits{MaxCellBytes: int64(len("line1\nline2")) - 1})
	if limitErr := requireLimit(t, err, LimitMaxCellBytes, int64(len("line1\nline2"))-1); limitErr.Row != 2 {
		t.Fatalf("quoted multi-line cell breach row = %d, want 2", limitErr.Row)
	}
	_, err = read(InputLimits{MaxRows: 3})
	if limitErr := requireLimit(t, err, LimitMaxRows, 3); limitErr.Row != 4 {
		t.Fatalf("row breach = %+v, want row 4 (blank lines are not rows)", limitErr)
	}
}

func TestLimits_JSONTooManyRows(t *testing.T) {
	var array, ndjson strings.Builder
	array.WriteString("[")
	for i := 1; i <= 5; i++ {
		row := fmt.Sprintf(`{"date":"2024-01-0%d","description":"P","amount":"1.00","ref_id":"R%d","currency":"USD"}`, i, i)
		if i > 1 {
			array.WriteString(",")
		}
		array.WriteString(row)
		ndjson.WriteString(row + "\n")
	}
	array.WriteString("]")

	for name, content := range map[string]string{"input.json": array.String(), "input.ndjson": ndjson.String()} {
		t.Run(name, func(t *testing.T) {
			path := writeLimitFile(t, name, content)
			if got, err := parseWithLimits(path, baseParserCfg("json"), InputLimits{MaxRows: 5}); err != nil || len(got) != 5 {
				t.Fatalf("5 rows at max_rows=5: got %d, err %v", len(got), err)
			}
			_, err := parseWithLimits(path, baseParserCfg("json"), InputLimits{MaxRows: 4})
			if limitErr := requireLimit(t, err, LimitMaxRows, 4); limitErr.Row != 5 || limitErr.Source != "bank" {
				t.Fatalf("limit error = %+v", limitErr)
			}
		})
	}
}

func TestLimits_JSONValuesKeysAndRowSize(t *testing.T) {
	longString := `[{"date":"2024-01-01","amount":"1.00","description":"` + strings.Repeat("y", 4096) + `"}]`
	manyKeys := `{"date":"2024-01-01","amount":"1.00","k1":1,"k2":2,"k3":3,"k4":4}` + "\n"
	longNumber := `{"date":"2024-01-01","amount":` + strings.Repeat("9", 4096) + `}` + "\n"
	nested := `{"date":"2024-01-01","amount":"1.00","meta":{"a":"` + strings.Repeat("z", 100) + `"}}` + "\n"

	cases := []struct {
		name    string
		file    string
		content string
		limits  InputLimits
		limit   string
		max     int64
	}{
		{"string", "s.json", longString, InputLimits{MaxCellBytes: 1024}, LimitMaxCellBytes, 1024},
		{"keys", "k.ndjson", manyKeys, InputLimits{MaxColumns: 5}, LimitMaxColumns, 5},
		{"number", "n.ndjson", longNumber, InputLimits{MaxCellBytes: 1024}, LimitMaxCellBytes, 1024},
		{"row", "r.json", longString, InputLimits{MaxRowBytes: 1024}, LimitMaxRowBytes, 1024},
		// The nested object is re-encoded as one cell; only the exact
		// post-decode check sees its full size.
		{"nested", "x.ndjson", nested, InputLimits{MaxCellBytes: 100}, LimitMaxCellBytes, 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeLimitFile(t, tc.file, tc.content)
			_, _, err := RawRowsEach(WithLimits(context.Background(), tc.limits), path, config.ParserCfg{}, 0, func(map[string]string, int) error { return nil })
			if limitErr := requireLimit(t, err, tc.limit, tc.max); limitErr.Row != 1 {
				t.Fatalf("row = %d, want 1", limitErr.Row)
			}
		})
	}
}

// writeZipBomb writes a valid workbook plus one extra part that inflates from
// a few kilobytes to inflated bytes.
func writeZipBomb(t *testing.T, inflated int64) string {
	t.Helper()
	dir := t.TempDir()
	base := filepath.Join(dir, "base.xlsx")
	writeWorkbook(t, base, "Sheet1", [][]string{
		{"date", "description", "amount", "ref_id", "currency"},
		{"2024-01-01", "Payment", "1.00", "REF-1", "USD"},
	})
	src, err := zip.OpenReader(base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()

	path := filepath.Join(dir, "bomb.xlsx")
	out, err := os.Create(path) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, entry := range src.File {
		if err := zw.Copy(entry); err != nil {
			t.Fatal(err)
		}
	}
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "xl/media/bomb.bin", Method: zip.Deflate})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(w, repeatReader(0), inflated); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLimits_XLSXZipBomb is the decompression-bomb acceptance case: a workbook
// of a few hundred kilobytes that inflates to 256 MiB must be rejected from the
// zip directory alone, before excelize inflates anything.
func TestLimits_XLSXZipBomb(t *testing.T) {
	const inflated = 256 << 20
	path := writeZipBomb(t, inflated)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 2<<20 {
		t.Fatalf("fixture is %d bytes; expected a small compressed file", info.Size())
	}

	limits := InputLimits{XLSXMaxUnzipBytes: 16 << 20}
	var parseErr error
	allocated := allocatedDuring(func() {
		_, parseErr = parseWithLimits(path, baseParserCfg("xlsx"), limits)
	})
	limitErr := requireLimit(t, parseErr, LimitXLSXMaxUnzipBytes, 16<<20)
	if limitErr.Value < inflated {
		t.Fatalf("value = %d, want the declared total (>= %d)", limitErr.Value, inflated)
	}
	if allocated > 4<<20 {
		t.Fatalf("allocated %d bytes rejecting a %d-byte bomb; the archive was inflated", allocated, inflated)
	}
}

// TestLimits_XLSXLyingZipHeader covers an entry whose header declares a huge
// uncompressed size: it is rejected from the declared size, without reading
// the data.
func TestLimits_XLSXLyingZipHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "declared.xlsx")
	out, err := os.Create(path) // #nosec G304 -- path is under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	var compressed bytes.Buffer
	fw, err := flate.NewWriter(&compressed, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("<x/>")); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name: "xl/worksheets/sheet1.xml", Method: zip.Deflate,
		CRC32:              crc32.ChecksumIEEE([]byte("<x/>")),
		CompressedSize64:   uint64(len(compressed.Bytes())), // #nosec G115 -- length is non-negative.
		UncompressedSize64: 1 << 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(compressed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = parseWithLimits(path, baseParserCfg("xlsx"), InputLimits{XLSXMaxUnzipBytes: 1 << 30})
	if limitErr := requireLimit(t, err, LimitXLSXMaxUnzipBytes, 1<<30); limitErr.Value != 1<<40 {
		t.Fatalf("value = %d, want %d", limitErr.Value, int64(1)<<40)
	}
}

func TestLimits_XLSXSheetsRowsColumnsAndCells(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.xlsx")
	f := excelize.NewFile()
	for _, name := range []string{"Two", "Three"} {
		if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
	}
	setRows(t, f, "Sheet1", [][]string{
		{"date", "description", "amount", "ref_id", "currency"},
		{"2024-01-01", "Payment 1", "1.00", "REF-1", "USD"},
		{"2024-01-02", strings.Repeat("d", 200), "2.00", "REF-2", "USD"},
	})
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	cases := []struct {
		name   string
		limits InputLimits
		limit  string
		max    int64
		row    int64
	}{
		{"sheets", InputLimits{XLSXMaxSheets: 2}, LimitXLSXMaxSheets, 2, 0},
		{"rows", InputLimits{MaxRows: 1}, LimitMaxRows, 1, 2},
		{"columns", InputLimits{MaxColumns: 4}, LimitMaxColumns, 4, 0},
		{"cell", InputLimits{MaxCellBytes: 100}, LimitMaxCellBytes, 100, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWithLimits(path, baseParserCfg("xlsx"), tc.limits)
			if limitErr := requireLimit(t, err, tc.limit, tc.max); limitErr.Row != tc.row {
				t.Fatalf("row = %d, want %d", limitErr.Row, tc.row)
			}
		})
	}
	generous := InputLimits{XLSXMaxSheets: 3, MaxRows: 2, MaxColumns: 5, MaxCellBytes: 200, XLSXMaxUnzipBytes: 1 << 30}
	if got, err := parseWithLimits(path, baseParserCfg("xlsx"), generous); err != nil || len(got) != 2 {
		t.Fatalf("limits exactly met: got %d rows, err %v", len(got), err)
	}
}

type repeatReader byte

func (r repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}
