// SPDX-License-Identifier: Apache-2.0

package exportrows_test

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/exportrows"
	"github.com/amrshadid/nopacs/internal/query"
)

// rowsOf writes one row of a series export with one value in the extra column
// and returns what a writer wrote.
func rowsOf(t *testing.T, jsonl, safe bool, value string) string {
	t.Helper()
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	x := exportrows.NewWriter(bw, jsonl, safe, query.LevelSeries, []exportrows.Column{{Name: "note"}})
	if err := x.Begin(); err != nil {
		t.Fatal(err)
	}
	cells := make([][]string, len(exportrows.FixedColumns(query.LevelSeries))+1)
	cells[len(cells)-1] = []string{value}
	if err := x.Row(cells); err != nil {
		t.Fatal(err)
	}
	if err := x.End(1, false); err != nil {
		t.Fatal(err)
	}
	if err := bw.Flush(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// TestCSVRowsFollowRFC4180AndGuardFormulas guards the CSV a metadata table
// and an export share: a field with a comma, a quote or a line break is
// quoted with its quotes doubled and read back whole by a CSV reader (RFC 4180
// 2), and with the guard on a value that would be read as a formula gets a
// leading apostrophe, which is dropped only by the spreadsheet.
func TestCSVRowsFollowRFC4180AndGuardFormulas(t *testing.T) {
	for _, tc := range []struct {
		value string
		safe  bool
		want  string
	}{
		{`a,b "c"` + "\nd", true, `a,b "c"` + "\nd"},
		{"=1+1", true, "'=1+1"},
		{"@SUM(A1)", true, "'@SUM(A1)"},
		{"-5", true, "'-5"},
		{"=1+1", false, "=1+1"},
	} {
		out := rowsOf(t, false, tc.safe, tc.value)
		recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		if err != nil || len(recs) != 2 {
			t.Fatalf("%q: %v %q", tc.value, err, out)
		}
		if got := recs[1][len(recs[1])-1]; got != tc.want {
			t.Errorf("%q safe=%v: read back %q, want %q", tc.value, tc.safe, got, tc.want)
		}
	}
	if !strings.HasSuffix(rowsOf(t, false, true, "x"), "\r\n") {
		t.Errorf("a CSV record is not ended by CRLF")
	}
}

// TestJSONLinesRowsEndWithAMarker guards the JSON Lines form: one object a
// row keyed by column name, and a last line that says how many rows came.
func TestJSONLinesRowsEndWithAMarker(t *testing.T) {
	out := rowsOf(t, true, true, `say "hi"`)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"note":"say \"hi\""`) || lines[1] != `{"_end": true, "rows": 1}` {
		t.Errorf("JSON Lines: %q", out)
	}
}
