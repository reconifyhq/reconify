//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package reconcile

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"

	. "github.com/reconifyhq/reconify/engine/domain"
)

// partitionRow is one entry of a partition row sidecar: where a staged row
// came from in the original input. Spill files are re-parsed, so the parser
// sees spill positions; the sidecar restores the original ID and location.
type partitionRow struct {
	// Row is the 1-based data row (the header is not counted), the number
	// used in transaction IDs.
	Row int
	// Line is the CSV line where the record starts when it differs from its
	// physical row, otherwise 0.
	Line int
	// Offset is the number of rows above the header beyond the first
	// (parser.header_row minus one). The physical row is Row+1+Offset.
	Offset int
}

// newPartitionRow describes data row dataRow of a CSV input, at physical row
// fileRow, whose record started at line.
func newPartitionRow(dataRow, fileRow, line int) partitionRow {
	r := partitionRow{Row: dataRow, Offset: fileRow - dataRow - 1}
	if line != fileRow {
		r.Line = line
	}
	return r
}

// fileRow is the physical row of the staged record.
func (r partitionRow) fileRow() int { return r.Row + 1 + r.Offset }

// parsePartitionRow reads a sidecar entry: "ROW", "ROW LINE", or
// "ROW LINE OFFSET", where LINE is 0 when only the offset is needed.
func parsePartitionRow(text string) (partitionRow, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 || len(fields) > 3 {
		return partitionRow{}, fmt.Errorf("invalid partition row number %q", text)
	}
	row, err := strconv.Atoi(fields[0])
	if err != nil || row <= 0 {
		return partitionRow{}, fmt.Errorf("invalid partition row number %q", text)
	}
	r := partitionRow{Row: row}
	if len(fields) > 1 {
		line, err := strconv.Atoi(fields[1])
		if err != nil || line < 0 || (line == 0 && len(fields) == 2) {
			return partitionRow{}, fmt.Errorf("invalid partition row line %q", text)
		}
		r.Line = line
	}
	if len(fields) > 2 {
		offset, err := strconv.Atoi(fields[2])
		if err != nil || offset <= 0 {
			return partitionRow{}, fmt.Errorf("invalid partition row offset %q", text)
		}
		r.Offset = offset
	}
	return r, nil
}

// write appends the sidecar entry and its newline.
func (r partitionRow) write(w *bufio.Writer) error {
	buf := strconv.AppendInt(make([]byte, 0, 32), int64(r.Row), 10)
	if r.Line != 0 || r.Offset != 0 {
		buf = append(buf, ' ')
		buf = strconv.AppendInt(buf, int64(r.Line), 10)
	}
	if r.Offset != 0 {
		buf = append(buf, ' ')
		buf = strconv.AppendInt(buf, int64(r.Offset), 10)
	}
	buf = append(buf, '\n')
	_, err := w.Write(buf)
	return err
}

// restore gives tx the ID and location of its original input row.
func (r partitionRow) restore(tx *Transaction, source, input string) {
	tx.ID = fmt.Sprintf("%s-%d", source, r.Row)
	tx.Location = Location{File: input, Row: r.fileRow(), Line: r.Line}
}
