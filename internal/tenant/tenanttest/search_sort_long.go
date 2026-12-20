// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// longFixture is the tenant the tests of long values read: free text far
// past what a search column keeps (1000 characters, and 5000, past what a
// reader reads at all, so absent as routing finds it), Han text whose
// cut falls inside a character, two values that differ only past the cut
// (which tie and are ordered by id), short values and an absent one. Every
// series holds three long values, so a page token resumes after three of
// the longest values a column keeps.
var longFixture = []fixtureSeries{
	{patient: "pat-l", study: "stu-1", label: "l1", vals: map[string]string{"Modality": "MR",
		"SeriesDescription": strings.Repeat("a", 1000), "ProtocolName": strings.Repeat("p", 1000), "StudyDescription": strings.Repeat("s", 1000)}},
	{patient: "pat-l", study: "stu-1", label: "l2", vals: map[string]string{"Modality": "MR",
		"SeriesDescription": strings.Repeat("a", 255) + "b" + strings.Repeat("c", 4744), "ProtocolName": strings.Repeat("q", 5000),
		"StudyDescription": strings.Repeat("t", 5000)}},
	{patient: "pat-l", study: "stu-1", label: "l3", vals: map[string]string{"Modality": "MR",
		"SeriesDescription": "ab" + strings.Repeat("山", 300), "ProtocolName": "ab" + strings.Repeat("田", 300), "StudyDescription": "ab" + strings.Repeat("花", 300)}},
	{patient: "pat-l", study: "stu-1", label: "l4", vals: map[string]string{"Modality": "MR",
		"SeriesDescription": strings.Repeat("a", 256) + strings.Repeat("z", 100), "ProtocolName": strings.Repeat("p", 256) + "z",
		"StudyDescription": strings.Repeat("s", 999)}},
	{patient: "pat-l", study: "stu-1", label: "l5", vals: map[string]string{"Modality": "MR", "SeriesDescription": "a", "ProtocolName": "p", "StudyDescription": "s"}},
	{patient: "pat-l", study: "stu-1", label: "l6", vals: map[string]string{"Modality": "MR", "SeriesDescription": "m" + strings.Repeat("é", 400),
		"ProtocolName": strings.Repeat("é", 700), "StudyDescription": strings.Repeat("ü", 700)}},
	{patient: "pat-l", study: "stu-1", label: "l7", vals: map[string]string{"Modality": "MR"}},
}

// longTenant archives longFixture as one study and returns its series.
func (e *penv) longTenant() []fixtureSeries {
	e.Helper()
	e.createReceiver("recv-a", "store", 11112)
	fx := slices.Clone(longFixture)
	spec := studySpec{receiver: "recv-a", patient: "pat-l", study: "stu-1", studyUID: 1, at: 10, profile: e.deidProfile(), date: "20240301"}
	for i := range fx {
		fx[i].ds = dataSetOf(e, fx[i].vals)
		spec.seriesList = append(spec.seriesList, seriesSpec{label: fx[i].label, modality: fx[i].vals["Modality"],
			description: fx[i].vals["SeriesDescription"], instances: 1, row: search.Extract(fx[i].ds, instanceOf(1, i, 0))})
	}
	e.archiveStudy(spec)
	return fx
}

// testSearchSortedLongValues guards a sorted walk over values longer than a
// search column keeps: by pages of 1, 2 and 3 rows, so a page ends on each
// long value, in both directions, read from an index and sorted by the
// database, by one field and by three, every row is read once and in the
// order of the values as kept (cut to search.MaxText bytes at a character's
// start; values that differ only past the cut tie and come by id). It also
// guards what is kept: the value cut, matched exactly, and the whole value,
// longer than any kept, matching nothing.
func testSearchSortedLongValues(e *penv) {
	fx := e.longTenant()
	items := e.sortItems(query.LevelSeries, fx, nil, false)
	for _, c := range []struct{ order, cond string }{
		{"SeriesDescription", ""},
		{"SeriesDescription desc", ""},
		{"SeriesDescription", `Modality = "MR"`},
		{"SeriesDescription desc", `Modality = "MR"`},
		{"SeriesDescription, ProtocolName desc, StudyDescription", ""},
		{"StudyDescription desc, ProtocolName, SeriesDescription desc", `Modality = "MR"`},
	} {
		want := sortReference(items, c.order)
		for _, limit := range []int{1, 2, 3} {
			if got := e.walkSorted(e.sortedSearch(query.LevelSeries, c.order, c.cond, 1000), limit); !slices.Equal(got, want) {
				e.Errorf("order %q where %q, pages of %d:\n got  %v\n want %v", c.order, c.cond, limit, got, want)
			}
		}
	}
	for _, f := range []fixtureSeries{fx[0], fx[2]} {
		v := f.vals["SeriesDescription"]
		kept := search.Cap(v)
		if len(kept) > search.MaxText || !strings.HasPrefix(v, kept) || len(kept) < search.MaxText-3 {
			e.Errorf("%s: %d bytes kept of %d, want a prefix of at most %d bytes cut at a character's start", f.label, len(kept), len(v), search.MaxText)
		}
		want := []string{f.path()}
		if f.label == "l1" {
			want = []string{fx[0].path(), fx[3].path()}
		}
		_, got := e.searchAll(tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(`SeriesDescription == ` + strconv.Quote(kept)), Now: T0}, 10)
		if !slices.Equal(got, want) {
			e.Errorf("%s: the value as kept (%d bytes) finds %v, want %v", f.label, len(kept), got, want)
		}
		if len(v) > query.MaxValueLength {
			continue
		}
		if _, got := e.searchAll(tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(`SeriesDescription == ` + strconv.Quote(v)), Now: T0}, 10); len(got) != 0 {
			e.Errorf("%s: the whole value (%d bytes) finds %v, want none: a column keeps %d bytes", f.label, len(v), got, search.MaxText)
		}
	}
}
