// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// createdItem is one row of a level with the moment the catalog says it was
// first archived, and its place in the order of ids.
type createdItem struct {
	path string
	rank int
	at   time.Time
}

// createdItems walks the rows of a level in the order of ids, with hide as
// a masked key's search has it, and returns each with its Created.
func (e *penv) createdItems(level query.Level, hide bool) []createdItem {
	e.Helper()
	q := tenant.SearchQuery{Level: level, Hide: hide, Now: T0, Page: master.Page{Limit: 100}}
	var out []createdItem
	for {
		r, err := e.p.Search(e.ctx, q)
		e.ok("Search", err)
		for _, s := range r.Series {
			out = append(out, createdItem{path: s.PatientLabel + "/" + s.StudyLabel + "/" + s.Label, rank: len(out), at: s.Created})
		}
		for _, s := range r.Studies {
			out = append(out, createdItem{path: s.PatientLabel + "/" + s.Label, rank: len(out), at: s.Created})
		}
		for _, p := range r.Patients {
			out = append(out, createdItem{path: p.Label, rank: len(out), at: p.Created})
		}
		if r.Next == "" {
			return out
		}
		q.Page.Cursor = r.Next
	}
}

// byCreated returns the paths of items in the order of their moment, then
// of ids, both descending when desc.
func byCreated(items []createdItem, desc bool) []string {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b createdItem) int {
		c := a.at.Compare(b.at)
		if c == 0 {
			c = a.rank - b.rank
		}
		if desc {
			return -c
		}
		return c
	})
	out := make([]string, len(sorted))
	for i, s := range sorted {
		out[i] = s.path
	}
	return out
}

// testSearchSortedByCreated guards a search sorted by the moment each row
// was first archived (patient.created, study.created, series.created, a
// timestamp each database holds in its own form): walked by pages of 1, 2
// and 7 rows, ascending and descending, read from the catalog's index on
// (created, id) and sorted by the database under a condition on another
// field, with a masked key, the rows come in the order of the catalog's own
// Created with ties by id the order's way, none read twice or lost. The
// fields of a search give the moment as RFC 3339 text in UTC, the series'
// own and its study's; a condition and a facet on it are refused, naming
// why.
func testSearchSortedByCreated(e *penv) {
	e.sortTenant()
	for _, c := range []struct {
		level       query.Level
		order, cond string
		hide        bool
	}{
		{query.LevelSeries, "series.created", "", false},
		{query.LevelSeries, "series.created desc", "", true},
		{query.LevelSeries, "series.created desc", `Modality = "mr"`, false},
		{query.LevelStudy, "study.created desc", "", false},
		{query.LevelStudy, "study.created", "", true},
		{query.LevelPatient, "patient.created", "", false},
		{query.LevelPatient, "patient.created desc", "", false},
	} {
		items := e.createdItems(c.level, c.hide)
		if c.cond != "" {
			_, match := e.searchAll(tenant.SearchQuery{Level: c.level, Condition: e.searchCondition(c.cond), Now: T0}, 100)
			items = slices.DeleteFunc(items, func(i createdItem) bool { return !slices.Contains(match, i.path) })
		}
		want := byCreated(items, strings.HasSuffix(c.order, " desc"))
		if len(want) < 3 {
			e.Fatalf("order %q where %q: %d rows; the walk proves nothing", c.order, c.cond, len(want))
		}
		for _, limit := range []int{1, 2, 7} {
			q := e.sortedSearch(c.level, c.order, c.cond, 1000)
			q.Hide = c.hide
			if got := e.walkSorted(q, limit); !slices.Equal(got, want) {
				e.Errorf("order %q where %q (hide %v), pages of %d:\n got  %v\n want %v", c.order, c.cond, c.hide, limit, got, want)
			}
		}
	}

	r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Fields: []string{"series.created", "study.created"},
		Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search with the moments as fields", err)
	studies := map[string]time.Time{}
	for _, s := range e.createdItems(query.LevelStudy, false) {
		studies[s.path] = s.at
	}
	if len(r.Series) == 0 || len(r.Values) != len(r.Series) {
		e.Fatalf("%d series and %d rows of values", len(r.Series), len(r.Values))
	}
	for i, s := range r.Series {
		study := studies[s.PatientLabel+"/"+s.StudyLabel]
		for field, at := range map[string]time.Time{"series.created": s.Created, "study.created": study} {
			want := []string{at.UTC().Format(time.RFC3339Nano)}
			if got := r.Values[i][field]; !slices.Equal(got, want) || !strings.HasSuffix(got[0], "Z") {
				e.Errorf("series %s: %s is %q, want %q", s.Label, field, got, want)
			}
		}
	}

	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition("series.created present"),
		Page: master.Page{Limit: 5}, Now: T0})
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "no condition compares") {
		e.Errorf("a condition on series.created: %v; want Invalid saying no condition compares it", err)
	}
	facet, err := query.ParseField("study.created")
	e.ok("ParseField", err)
	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelStudy, Facet: &facet, CountRows: 100, Page: master.Page{Limit: 5}, Now: T0})
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "sort by it instead") {
		e.Errorf("a facet on study.created: %v; want Invalid saying to sort by it", err)
	}
}
