// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSearchStudyScope guards a search of series kept to one study
// (SearchQuery.StudyUID): it finds the series of that Study Instance UID's study that
// the condition matches and no other, with the count and the facet over
// them; a study the tenant does not hold finds nothing; a level other than
// series refuses it; and a page token of a scoped search is not a token of
// the same search over the whole tenant.
func testSearchStudyScope(e *penv) {
	e.searchTenant(e.deidProfile())
	studyUID := uidOf(1, 1)
	all := tenant.SearchQuery{Level: query.LevelSeries, Page: master.Page{Limit: 100}, Now: T0, Count: true, CountRows: 1000}
	whole, wholePaths := e.searchAll(all, 3)
	scoped := all
	scoped.StudyUID = studyUID
	r, paths := e.searchAll(scoped, 2)
	if len(paths) == 0 || len(paths) >= len(wholePaths) {
		e.Fatalf("a search kept to one study finds %v of the tenant's %v", paths, wholePaths)
	}
	study := strings.Join(strings.Split(paths[0], "/")[:2], "/")
	for _, p := range paths {
		if got := strings.Join(strings.Split(p, "/")[:2], "/"); got != study {
			e.Errorf("a search kept to one study finds %s, of study %s and %s", p, got, study)
		}
	}
	if r.Total != int64(len(paths)) || whole.Total != int64(len(wholePaths)) {
		e.Errorf("the counts are %d and %d, want %d and %d", r.Total, whole.Total, len(paths), len(wholePaths))
	}
	// A condition and the scope are both kept.
	both := scoped
	both.Condition = e.searchCondition(`Modality == "MR"`)
	_, mr := e.searchAll(both, 100)
	_, wholeMR := e.searchAll(tenant.SearchQuery{Level: query.LevelSeries, Condition: both.Condition, Now: T0}, 100)
	for _, p := range mr {
		if !slices.Contains(paths, p) || !slices.Contains(wholeMR, p) {
			e.Errorf("%s is found by the scoped MR search and not by both the scope and the condition", p)
		}
	}
	for _, p := range wholeMR {
		if slices.Contains(paths, p) && !slices.Contains(mr, p) {
			e.Errorf("%s is of the study and of modality MR and the scoped search lacks it", p)
		}
	}
	none := scoped
	none.StudyUID = "2.25.99.99"
	if r, paths := e.searchAll(none, 10); len(paths) != 0 || r.Total != 0 {
		e.Errorf("a study the tenant does not hold finds %v counting %d", paths, r.Total)
	}
	studies := scoped
	studies.Level = query.LevelStudy
	_, err := e.p.Search(e.ctx, studies)
	e.wantKind("a search of studies kept to one study", err, fault.Invalid)
	// A token of the scoped search is not the unscoped search's.
	a, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, StudyUID: studyUID, Page: master.Page{Limit: 1}, Now: T0})
	e.ok("Search", err)
	if a.Next == "" {
		e.Fatal("a scoped search of several series answers one page")
	}
	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Page: master.Page{Limit: 1, Cursor: a.Next}, Now: T0})
	e.wantKind("a page token of a scoped search used unscoped", err, fault.Invalid)
}

// testSearchMixedStudies guards SearchQuery.HideMixed: beside Hide it leaves
// out a series archived de-identified in a study that holds another as
// received, which Hide alone answers, and keeps the series of a study
// de-identified whole; without Hide it says nothing; it holds with the scope
// of one study, and a page token of one search is not the other's.
func testSearchMixedStudies(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	deid := e.deidProfile()
	mr := search.Extract(dataSetOf(e, map[string]string{"Modality": "MR"}), "2.25.9")
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-a", study: "whole", studyUID: 1, at: 10, date: "20240101", profile: deid,
		seriesList: []seriesSpec{{label: "s1", instances: 1, row: mr}, {label: "s2", instances: 1, row: mr}}})
	e.archiveMixed(studySpec{receiver: "recv-a", patient: "pat-a", study: "mixed", studyUID: 2, at: 20, date: "20240101", profile: deid,
		seriesList: []seriesSpec{{label: "s3", instances: 1, row: mr}, {label: "s4", instances: 1, row: mr}, {label: "raw", instances: 1, row: mr}}},
		map[string]bool{"raw": true})
	for _, c := range []struct {
		hide, mixed bool
		studyUID    string
		want        []string
	}{
		{false, true, "", []string{"pat-a/mixed/raw", "pat-a/mixed/s3", "pat-a/mixed/s4", "pat-a/whole/s1", "pat-a/whole/s2"}},
		{true, false, "", []string{"pat-a/mixed/s3", "pat-a/mixed/s4", "pat-a/whole/s1", "pat-a/whole/s2"}},
		{true, true, "", []string{"pat-a/whole/s1", "pat-a/whole/s2"}},
		{true, true, uidOf(1, 2), nil},
		{true, true, uidOf(1, 1), []string{"pat-a/whole/s1", "pat-a/whole/s2"}},
	} {
		for _, cond := range []string{"", `Modality == "MR"`} {
			q := tenant.SearchQuery{Level: query.LevelSeries, Hide: c.hide, HideMixed: c.mixed, StudyUID: c.studyUID, Now: T0}
			if cond != "" {
				q.Condition = e.searchCondition(cond)
			}
			_, got := e.searchAll(q, 1)
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				e.Errorf("%q with Hide %v, HideMixed %v, study %q finds %v, want %v", cond, c.hide, c.mixed, c.studyUID, got, c.want)
			}
		}
	}
	a, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Hide: true, Page: master.Page{Limit: 1}, Now: T0})
	e.ok("Search", err)
	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Hide: true, HideMixed: true, Page: master.Page{Limit: 1, Cursor: a.Next}, Now: T0})
	e.wantKind("a page token of a search without HideMixed used with it", err, fault.Invalid)
}

// testSearchNewestFirst guards SearchQuery.Newest: the rows of each level come
// in the opposite of the order of their ids, whatever the page's size, and a
// series archived between two pages neither repeats nor skips one; a page
// token of one way is not the other's; and it is refused beside an order.
func testSearchNewestFirst(e *penv) {
	e.searchTenant(e.deidProfile())
	for _, level := range []query.Level{query.LevelPatient, query.LevelStudy, query.LevelSeries} {
		_, want := e.searchAll(tenant.SearchQuery{Level: level, Now: T0}, 100)
		slices.Reverse(want)
		for _, size := range []int{1, 3, 100} {
			if _, got := e.searchAll(tenant.SearchQuery{Level: level, Newest: true, Now: T0}, size); len(want) < 3 || !slices.Equal(got, want) {
				e.Errorf("the rows of level %s, newest first in pages of %d, are %v, want %v", level, size, got, want)
			}
		}
	}
	q := tenant.SearchQuery{Level: query.LevelSeries, Newest: true, Page: master.Page{Limit: 3}, Now: T0}
	_, want := e.searchAll(q, 100)
	first, err := e.p.Search(e.ctx, q)
	e.ok("Search", err)
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-late", study: "stu-late", studyUID: 90, at: 900, date: "20300101",
		seriesList: []seriesSpec{{label: "late", instances: 1, row: search.Extract(dataSetOf(e, map[string]string{"Modality": "MR"}), instanceOf(90, 0, 0))}}})
	got := seriesPaths(first.Series)
	for next := first.Next; next != ""; {
		q.Page.Cursor = next
		r, err := e.p.Search(e.ctx, q)
		e.ok("Search", err)
		got = append(got, seriesPaths(r.Series)...)
		next = r.Next
	}
	if !slices.Equal(got, want) {
		e.Errorf("with a series archived between the pages they hold %v, want %v", got, want)
	}
	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Page: master.Page{Limit: 3, Cursor: first.Next}, Now: T0})
	e.wantKind("a page token of a search newest first used in order", err, fault.Invalid)
	order, err := query.ParseOrder("series.created")
	e.ok("ParseOrder", err)
	q.Page.Cursor, q.Order, q.SortRows = "", order, 1000
	_, err = e.p.Search(e.ctx, q)
	e.wantKind("a search newest first and in an order", err, fault.Invalid)
}
