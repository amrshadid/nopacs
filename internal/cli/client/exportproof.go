// SPDX-License-Identifier: Apache-2.0

package client

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// The trailers that prove an export reached its last row (the server's
// route sends them after the last byte).
const (
	// ExportRowsTrailer carries the number of rows the export wrote.
	ExportRowsTrailer = "Nopacs-Rows"
	// ExportCompleteTrailer is "true" when the export reached its last row.
	ExportCompleteTrailer = "Nopacs-Complete"
	// ExportMoreTrailer is "true" when a limit stopped the export before
	// rows that match.
	ExportMoreTrailer = "Nopacs-More"
)

// TailWriter passes what it is given to W and keeps the last bytes, which
// hold the end line of JSON Lines.
type TailWriter struct {
	// W receives every write.
	W io.Writer
	// Tail holds the last 512 bytes written.
	Tail []byte
}

// Write writes p to the destination and remembers its last bytes.
func (t *TailWriter) Write(p []byte) (int, error) {
	n, err := t.W.Write(p)
	t.Tail = append(t.Tail, p[:n]...)
	if len(t.Tail) > 512 {
		t.Tail = t.Tail[len(t.Tail)-512:]
	}
	return n, err
}

// ExportProved checks that an export's body was read to its end and that the
// server proved it whole: no read error, the trailer Nopacs-Complete true, a
// Nopacs-Rows count, and for JSON Lines a last line {"_end": true, "rows": N}
// with the same N. It returns the rows counted.
func ExportProved(res *http.Response, jsonl bool, tail []byte, readErr error) (int, error) {
	cut := func(why string) error {
		return fault.New(fault.Unavailable, "the export is not whole ("+why+"): the server did not prove it reached the last row, so what was written is incomplete; run it again")
	}
	if readErr != nil {
		return 0, cut("the stream broke: " + readErr.Error())
	}
	if res.Trailer.Get(ExportCompleteTrailer) != "true" {
		return 0, cut("the answer has no " + ExportCompleteTrailer + " trailer")
	}
	rows, err := strconv.Atoi(res.Trailer.Get(ExportRowsTrailer))
	if err != nil || rows < 0 {
		return 0, cut("the answer has no " + ExportRowsTrailer + " trailer")
	}
	if jsonl {
		last := tail
		if i := strings.LastIndex(strings.TrimSuffix(string(tail), "\n"), "\n"); i >= 0 {
			last = tail[i+1:]
		}
		var end struct {
			End  bool `json:"_end"`
			Rows int  `json:"rows"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(string(last))), &end) != nil || !end.End || end.Rows != rows {
			return 0, cut("the last line is not the end line for " + strconv.Itoa(rows) + " rows")
		}
	}
	return rows, nil
}
