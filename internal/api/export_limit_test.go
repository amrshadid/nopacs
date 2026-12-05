// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestExportLimit guards the limit parameter: an export over several pages
// stops at the limit, is still whole (its trailers and end line are sent),
// says whether rows that match were left out (exactly: a limit equal to the
// rows that match leaves none), and is recorded done with the rows written,
// not as a failed export; a limit out of range is refused.
func TestExportLimit(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	generateSeries(t, f, exportSeriesCount)
	s := serveExport(t, f.env, exportPageRows)
	reader := f.lab1Reader
	for _, c := range []struct {
		limit, rows int
		more        bool
	}{
		{250, 250, true},
		{exportPageRows, exportPageRows, true},
		{exportSeriesCount, exportSeriesCount, false},
		{exportSeriesCount + 1, exportSeriesCount, false},
		{1, 1, true},
	} {
		a := s.export(t, reader, "format=jsonl&limit="+strconv.Itoa(c.limit))
		if a.status != 200 || a.readErr != nil {
			t.Fatalf("limit %d: answered %d (%v)", c.limit, a.status, a.readErr)
		}
		var lines []string
		sc := bufio.NewScanner(bytes.NewReader(a.body))
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}
		end := `{"_end": true, "rows": ` + strconv.Itoa(c.rows)
		if c.more {
			end += `, "more": true`
		}
		end += "}"
		if len(lines) != c.rows+1 || lines[len(lines)-1] != end {
			t.Errorf("limit %d: %d lines ending %q, want %d rows and %s", c.limit, len(lines), lines[len(lines)-1], c.rows, end)
		}
		if a.trailer.Get(api.ExportRowsTrailer) != strconv.Itoa(c.rows) || a.trailer.Get(api.ExportCompleteTrailer) != "true" ||
			a.trailer.Get(api.ExportMoreTrailer) != strconv.FormatBool(c.more) {
			t.Errorf("limit %d: trailers %v", c.limit, a.trailer)
		}
		en := entriesOf(f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Outcome != master.OutcomeDone || en[0].Details["results"] != strconv.Itoa(c.rows) || en[0].Details["limit"] != strconv.Itoa(c.limit) {
			t.Errorf("limit %d: the entry is %+v", c.limit, en)
		}
	}
	a := s.export(t, reader, "limit=3")
	if header, rows := csvRows(t, a); len(header) == 0 || len(rows) != 3 || a.trailer.Get(api.ExportMoreTrailer) != "true" {
		t.Errorf("a CSV export of 3: %d rows, trailers %v", len(rows), a.trailer)
	}
	whole := s.export(t, reader, "format=jsonl")
	if !strings.HasSuffix(strings.TrimSpace(string(whole.body)), `{"_end": true, "rows": `+strconv.Itoa(exportSeriesCount)+"}") || whole.trailer.Get(api.ExportMoreTrailer) != "false" {
		t.Errorf("an export without a limit ends %q, trailers %v", whole.body[max(0, len(whole.body)-60):], whole.trailer)
	}
	for _, bad := range []string{"0", "-1", "x", "1000000001"} {
		if a := s.export(t, reader, "limit="+bad); a.status != 400 {
			t.Errorf("limit=%s: answered %d, want 400", bad, a.status)
		}
	}
}
