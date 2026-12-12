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
	// physical row (Row+1), otherwise 0.
	Line int
}

// newPartitionRow describes data row dataRow of a CSV input whose record
// started at line.
func newPartitionRow(dataRow, line int) partitionRow {
	r := partitionRow{Row: dataRow}
	if line != dataRow+1 {
		r.Line = line
	}
	return r
}

// parsePartitionRow reads a sidecar entry: "ROW" or "ROW LINE".
func parsePartitionRow(text string) (partitionRow, error) {
	rowText, lineText, hasLine := strings.Cut(strings.TrimSpace(text), " ")
	row, err := strconv.Atoi(rowText)
	if err != nil || row <= 0 {
		return partitionRow{}, fmt.Errorf("invalid partition row number %q", text)
	}
	r := partitionRow{Row: row}
	if hasLine {
		line, err := strconv.Atoi(lineText)
		if err != nil || line <= 0 {
			return partitionRow{}, fmt.Errorf("invalid partition row line %q", text)
		}
		r.Line = line
	}
	return r, nil
}

// write appends the sidecar entry and its newline.
func (r partitionRow) write(w *bufio.Writer) error {
	buf := strconv.AppendInt(make([]byte, 0, 24), int64(r.Row), 10)
	if r.Line != 0 {
		buf = append(buf, ' ')
		buf = strconv.AppendInt(buf, int64(r.Line), 10)
	}
	buf = append(buf, '\n')
	_, err := w.Write(buf)
	return err
}

// restore gives tx the ID and location of its original input row.
func (r partitionRow) restore(tx *Transaction, source, input string) {
	tx.ID = fmt.Sprintf("%s-%d", source, r.Row)
	tx.Location = Location{File: input, Row: r.Row + 1, Line: r.Line}
}
