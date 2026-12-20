// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestSearchOrderLongValues guards an ordered search and export over free
// text longer than a search column keeps (1000 and 5000 bytes, Han text cut
// inside a character, values that differ only past the cut), sorted by one
// such field and by three: walked by pages of 1, 2 and 3 rows, in both
// directions, read from an index and sorted by the database, every sealed
// page token is taken back and the walk answers every series once, in the
// order of the one page that needs no token; an export by pages of one row
// writes every series in that order and ends with its trailers; and the
// value an export writes is the one kept, at most search.MaxText bytes of
// valid UTF-8.
func TestSearchOrderLongValues(t *testing.T) {
	t.Parallel()
	made, _ := testkit.LongSearchFiles(t, filepath.Join("..", "receive", "testdata"))
	files := make([][]byte, len(made))
	for i, m := range made {
		files[i] = m.Bytes
	}
	f := newPlaceFixture(t)
	receiveArchive(t, f, files)
	reader := f.as(f.lab1Reader)
	order := func(text string) []*v1.SearchOrder {
		var out []*v1.SearchOrder
		for _, o := range strings.Split(text, ", ") {
			field, dir, _ := strings.Cut(o, " ")
			out = append(out, &v1.SearchOrder{Field: field, Descending: dir == "desc"})
		}
		return out
	}
	walk := func(o, cond string, size int32) []string {
		t.Helper()
		var out []string
		for token, n := "", 0; ; n++ {
			r := mustCall[*v1.SearchResponse](t, "Search", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_SERIES,
				Query: cond, Order: order(o), PageToken: token, PageSize: size}))
			for _, s := range r.GetSeries() {
				out = append(out, seriesKey(s))
			}
			if len(token) > api.MaxSearchPageTokenLength {
				t.Errorf("order %q: a page token of %d bytes, past its bound of %d", o, len(token), api.MaxSearchPageTokenLength)
			}
			if token = r.GetNextPageToken(); token == "" || n > 20 {
				return out
			}
		}
	}
	s := serveExport(t, f.env, 1)
	for _, c := range []struct{ order, cond string }{
		{"SeriesDescription", ""},
		{"SeriesDescription desc", ""},
		{"SeriesDescription", `Modality = "MR"`},
		{"SeriesDescription desc", `Modality = "MR"`},
		{"SeriesDescription, ProtocolName desc, StudyDescription", ""},
		{"StudyDescription desc, ProtocolName, SeriesDescription desc", `Modality = "MR"`},
	} {
		want := walk(c.order, c.cond, 100)
		if len(want) != len(made) {
			t.Fatalf("order %q where %q: one page answers %v, want the %d series", c.order, c.cond, want, len(made))
		}
		for _, size := range []int32{1, 2, 3} {
			if got := walk(c.order, c.cond, size); !slices.Equal(got, want) {
				t.Errorf("order %q where %q, pages of %d:\n got  %v\n want %v", c.order, c.cond, size, got, want)
			}
		}
		q := "level=series&fields=patient.label,study.label,series.label,SeriesDescription&order=" + urlQuery(c.order)
		if c.cond != "" {
			q += "&q=" + urlQuery(c.cond)
		}
		header, rows := csvRows(t, s.export(t, f.lab1Reader, q))
		var got []string
		desc := slices.Index(header, "SeriesDescription")
		for _, r := range rows {
			got = append(got, r[0]+"/"+r[1]+"/"+r[2])
			if v := r[desc]; len(v) > search.MaxText || !utf8.ValidString(v) {
				t.Errorf("order %q: the export writes a SeriesDescription of %d bytes (valid UTF-8 %v), want at most %d", c.order, len(v), utf8.ValidString(v), search.MaxText)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("order %q where %q, exported by pages of one row:\n got  %v\n want %v", c.order, c.cond, got, want)
		}
	}
}
