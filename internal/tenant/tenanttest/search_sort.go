// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sortFixture is the tenant the tests of sorted searches read: ties in
// every field, values that differ only by case or accents (which sort
// together, folded), absent values, a study with no study date, two
// receivers, a patient label with a capital, and one study (pat-m/stu-x)
// archived as received.
var sortFixture = []fixtureSeries{
	{patient: "pat-d", study: "stu-1", date: "20240301", label: "s01", vals: map[string]string{"Modality": "MR", "SliceThickness": "1",
		"SeriesDescription": "T1 axial", "AcquisitionDateTime": "20240301101500", "StationName": "MR1"}},
	{patient: "pat-d", study: "stu-1", date: "20240301", label: "s02", vals: map[string]string{"Modality": "mr", "SliceThickness": "5",
		"SeriesDescription": "t1 Axial", "StationName": "mr1"}},
	{patient: "pat-d", study: "stu-1", date: "20240301", label: "s03", vals: map[string]string{"Modality": "CT", "SeriesDescription": "Head"}},
	{patient: "pat-d", study: "stu-2", label: "s04", vals: map[string]string{"SliceThickness": "2.5", "SeriesDescription": "Ünï",
		"AcquisitionDateTime": "20231231235959.5"}},
	{patient: "pat-d", study: "stu-2", label: "s05", vals: map[string]string{"Modality": "PT", "SliceThickness": "2.5",
		"AcquisitionDateTime": "20231231235959"}},
	{patient: "pat-d", study: "stu-2", label: "s06", vals: map[string]string{"Modality": "Mr", "SliceThickness": "1"}},
	{patient: "pat-a", study: "stu-1", date: "20240301", label: "s07", vals: map[string]string{"Modality": "CT", "SliceThickness": "5",
		"SeriesDescription": "head"}},
	{patient: "pat-a", study: "stu-1", date: "20240301", label: "s08", vals: map[string]string{"Modality": "MR"}},
	{patient: "pat-a", study: "stu-9", date: "20190101", label: "s09", vals: map[string]string{"Modality": "SR", "SliceThickness": "0.5",
		"SeriesDescription": "Report"}},
	{patient: "pat-a", study: "stu-9", date: "20190101", label: "s10", vals: map[string]string{"Modality": "MR", "SliceThickness": "1",
		"AcquisitionDateTime": "20190101080000"}},
	{patient: "pat-a", study: "stu-9", date: "20190101", label: "s11", vals: map[string]string{"Modality": "CT", "SliceThickness": "2.5"}},
	{patient: "Pat-Z", study: "stu-1", date: "20250505", label: "s12", vals: map[string]string{"Modality": "mr", "SliceThickness": "3",
		"SeriesDescription": "T2"}},
	{patient: "Pat-Z", study: "stu-1", date: "20250505", label: "s13", vals: map[string]string{"SeriesDescription": "zzz"}},
	{patient: "pat-m", study: "stu-x", date: "20240301", label: "s14", vals: map[string]string{"Modality": "MR", "SliceThickness": "2"}},
	{patient: "pat-m", study: "stu-x", date: "20240301", label: "s15", vals: map[string]string{"Modality": "CT", "SliceThickness": "1"}},
	{patient: "pat-m", study: "stu-y", label: "s16", vals: map[string]string{"Modality": "MR", "SliceThickness": "4",
		"SeriesDescription": "T1 AXIAL"}},
	{patient: "pat-m", study: "stu-y", label: "s17", vals: map[string]string{"Modality": "PT"}},
}

// sortStudy is one study of the sorted searches' tenant, as the reference
// sorts it.
type sortStudy struct {
	patient, study, date, receiver, uid string
}

// sortTenant archives sortFixture, the studies in the order they first
// appear, and returns its series with their data sets and its studies.
func (e *penv) sortTenant() ([]fixtureSeries, []sortStudy) {
	e.Helper()
	e.createReceiver("recv-a", "store", 11112)
	e.createReceiver("recv-b", "store", 11113)
	profile := e.deidProfile()
	fx := slices.Clone(sortFixture)
	var studies []sortStudy
	for i := range fx {
		fx[i].ds = dataSetOf(e, fx[i].vals)
	}
	for i := 0; i < len(fx); {
		n := len(studies) + 1
		spec := studySpec{receiver: "recv-a", patient: fx[i].patient, study: fx[i].study, studyUID: n, at: 10 + 10*n, profile: profile, date: fx[i].date}
		if fx[i].study == "stu-9" || fx[i].study == "stu-x" {
			spec.receiver = "recv-b"
		}
		if fx[i].study == "stu-x" {
			spec.profile = tenant.ProfileRef{}
		}
		for ; i < len(fx) && fx[i].patient == spec.patient && fx[i].study == spec.study; i++ {
			spec.seriesList = append(spec.seriesList, seriesSpec{label: fx[i].label, modality: fx[i].vals["Modality"],
				description: fx[i].vals["SeriesDescription"], instances: 1, row: search.Extract(fx[i].ds, instanceOf(n, len(spec.seriesList), 0))})
		}
		e.archiveStudy(spec)
		studies = append(studies, sortStudy{patient: spec.patient, study: spec.study, date: spec.date, receiver: spec.receiver, uid: uidOf(1, n)})
	}
	return fx, studies
}

// sortItem is one row as the reference sorts it: its path as searchAll
// gives it, its place in the order of ids, and its value of a field (nil
// for absent: folded text for a field with a folded column, a float64 for
// a number).
type sortItem struct {
	path  string
	rank  int
	value func(field string) any
}

// seriesSortValue is a series' value of a field, as its column holds it:
// text folded, as kept (search.Cap), and absent past what is read.
func seriesSortValue(f fixtureSeries, field string) any {
	switch field {
	case "series.label":
		return query.Fold(f.label)
	case "SliceThickness":
		if v, ok := f.vals[field]; ok {
			n, _ := strconv.ParseFloat(v, 64)
			return n
		}
	case "AcquisitionDateTime":
		if v, ok := f.vals[field]; ok {
			return v
		}
	default:
		// A value longer than a reader reads is not read at all, as routing
		// does not read it (query.MaxReadLength).
		if v := f.vals[field]; v != "" && len(v) <= query.MaxReadLength {
			return search.Cap(query.Fold(search.Cap(v)))
		}
	}
	return nil
}

// studySortValue is a study's value of a field, as its column holds it; an
// empty study date is absent.
func studySortValue(s sortStudy, field string) any {
	switch field {
	case "study.date":
		if s.date != "" {
			return s.date
		}
		return nil
	case "study.label":
		return query.Fold(s.study)
	case "study.study_uid":
		return s.uid
	case "study.receiver":
		return s.receiver
	}
	return nil
}

// sortReference sorts items in Go: each field of the order in its direction,
// an absent value last either way, then the place in the order of ids the
// first field's way.
func sortReference(items []sortItem, order string) []string {
	o, err := query.ParseOrder(order)
	if err != nil {
		panic(err)
	}
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b sortItem) int {
		for _, f := range o {
			x, y := a.value(query.FieldString(f.Field)), b.value(query.FieldString(f.Field))
			switch {
			case x == nil && y == nil:
				continue
			case x == nil:
				return 1
			case y == nil:
				return -1
			}
			c := 0
			if xs, ok := x.(string); ok {
				c = strings.Compare(xs, y.(string))
			} else if xf, yf := x.(float64), y.(float64); xf != yf {
				c = 1
				if xf < yf {
					c = -1
				}
			}
			if f.Descending {
				c = -c
			}
			if c != 0 {
				return c
			}
		}
		if len(o) > 0 && o[0].Descending {
			return b.rank - a.rank
		}
		return a.rank - b.rank
	})
	out := make([]string, len(sorted))
	for i, s := range sorted {
		out[i] = s.path
	}
	return out
}

// sortedSearch returns a search of level with the order and the condition
// (none when empty) given, bounded by sortRows.
func (e *penv) sortedSearch(level query.Level, order, cond string, sortRows int64) tenant.SearchQuery {
	e.Helper()
	o, err := query.ParseOrder(order)
	e.ok("ParseOrder "+order, err)
	q := tenant.SearchQuery{Level: level, Order: o, SortRows: sortRows, Now: T0}
	if cond != "" {
		q.Condition = e.searchCondition(cond)
	}
	return q
}

// walkSorted reads every page of q, limit rows a page, and reports a row
// read twice.
func (e *penv) walkSorted(q tenant.SearchQuery, limit int) []string {
	e.Helper()
	_, got := e.searchAll(q, limit)
	seen := map[string]bool{}
	for _, p := range got {
		if seen[p] {
			e.Errorf("order %q, pages of %d: %s is read twice", query.PrintOrder(q.Order), limit, p)
		}
		seen[p] = true
	}
	return got
}

// sortItems returns the tenant's rows at a level as the reference sorts
// them, each placed in the order of ids by an unsorted walk; with hide, the
// rows a caller that may not learn original values sees.
func (e *penv) sortItems(level query.Level, fx []fixtureSeries, studies []sortStudy, hide bool) []sortItem {
	e.Helper()
	_, byID := e.searchAll(tenant.SearchQuery{Level: level, Hide: hide, Now: T0}, 100)
	rank := map[string]int{}
	for i, p := range byID {
		rank[p] = i
	}
	var out []sortItem
	add := func(path string, value func(string) any) {
		if r, ok := rank[path]; ok {
			out = append(out, sortItem{path: path, rank: r, value: value})
		}
	}
	switch level {
	case query.LevelSeries:
		for _, f := range fx {
			add(f.path(), func(field string) any { return seriesSortValue(f, field) })
		}
	case query.LevelStudy:
		for _, s := range studies {
			add(s.patient+"/"+s.study, func(field string) any { return studySortValue(s, field) })
		}
	default:
		for _, s := range studies {
			if !slices.ContainsFunc(out, func(i sortItem) bool { return i.path == s.patient }) {
				add(s.patient, func(field string) any { return query.Fold(s.patient) })
			}
		}
	}
	if len(out) != len(byID) {
		e.Fatalf("level %s: %d rows of the fixture, %d searched", level, len(out), len(byID))
	}
	return out
}

// testSearchSortedWalks guards the walk of a sorted search by pages of 1, 2
// and 7 rows, read from an index or sorted by the database, at every level
// and with a masked key: no row repeated, none lost, and the rows in the
// order a sort in Go gives (folded text, numbers as numbers, an absent value
// last either way, ties by id the first field's way).
func testSearchSortedWalks(e *penv) {
	fx, studies := e.sortTenant()
	for _, c := range []struct {
		level       query.Level
		order, cond string
		hide        bool
	}{
		{query.LevelSeries, "Modality", "", false},
		{query.LevelSeries, "Modality desc", "", false},
		{query.LevelSeries, "SliceThickness", "", false},
		{query.LevelSeries, "SliceThickness desc", "", true},
		{query.LevelSeries, "SeriesDescription desc", "", false},
		{query.LevelSeries, "AcquisitionDateTime", "", false},
		{query.LevelSeries, "Modality", `Modality = "mr"`, false},
		{query.LevelSeries, "SliceThickness desc", `SliceThickness >= 1 and SliceThickness < 5`, false},
		{query.LevelSeries, "Modality, SliceThickness desc", "", false},
		{query.LevelSeries, "SliceThickness desc, Modality, AcquisitionDateTime", "", true},
		{query.LevelSeries, "SliceThickness", `Modality = "mr"`, false},
		{query.LevelSeries, "series.label desc", "", false},
		{query.LevelStudy, "study.date desc", "", false},
		{query.LevelStudy, "study.date", "", true},
		{query.LevelStudy, "study.date desc", "study.date >= 2020-01-01", false},
		{query.LevelStudy, "study.label", "", false},
		{query.LevelStudy, "study.study_uid desc", "", false},
		{query.LevelStudy, "study.receiver desc, study.date", "", false},
		{query.LevelPatient, "patient.label desc", "", false},
		{query.LevelPatient, "patient.label", "", true},
	} {
		items := e.sortItems(c.level, fx, studies, c.hide)
		if c.cond != "" {
			q := tenant.SearchQuery{Level: c.level, Condition: e.searchCondition(c.cond), Now: T0}
			_, match := e.searchAll(q, 100)
			items = slices.DeleteFunc(items, func(i sortItem) bool { return !slices.Contains(match, i.path) })
		}
		want := sortReference(items, c.order)
		for _, limit := range []int{1, 2, 7} {
			q := e.sortedSearch(c.level, c.order, c.cond, 1000)
			q.Hide = c.hide
			if got := e.walkSorted(q, limit); !slices.Equal(got, want) {
				e.Errorf("order %q where %q (hide %v), pages of %d:\n got  %v\n want %v", c.order, c.cond, c.hide, limit, got, want)
			}
		}
	}
}

// testSearchSortedWhileArchiving guards a sorted walk against series
// archived between its pages, in index order and sorted by the database: a
// row sorting before the last row read is not read, one sorting after it
// is read in its place, and one with no value is read last.
func testSearchSortedWhileArchiving(e *penv) {
	fx, studies := e.sortTenant()
	for n, order := range []string{"Modality", "Modality desc, SliceThickness"} {
		q := e.sortedSearch(query.LevelSeries, order, "", 1000)
		q.Page = master.Page{Limit: 4}
		first, err := e.p.Search(e.ctx, q)
		e.ok("Search "+order, err)
		if len(first.Series) != 4 || first.Next == "" {
			e.Fatalf("order %q: the first page is %d series with next %q, want 4 with more", order, len(first.Series), first.Next)
		}
		// Folded, "aa" sorts before every value and "zz" after: before the
		// last row read and after it, whichever the direction.
		early, late := "AA", "ZZ"
		if strings.HasSuffix(strings.Split(order, ",")[0], "desc") {
			early, late = late, early
		}
		uid := 80 + n
		added := []fixtureSeries{
			{patient: "pat-n", study: "stu-" + strconv.Itoa(uid), label: "early", vals: map[string]string{"Modality": early, "SliceThickness": "1"}},
			{patient: "pat-n", study: "stu-" + strconv.Itoa(uid), label: "late", vals: map[string]string{"Modality": late}},
			{patient: "pat-n", study: "stu-" + strconv.Itoa(uid), label: "none", vals: map[string]string{"SliceThickness": "9"}},
		}
		spec := studySpec{receiver: "recv-a", patient: "pat-n", study: "stu-" + strconv.Itoa(uid), studyUID: uid, at: 900 + 10*n, date: "20300101"}
		for i := range added {
			added[i].ds = dataSetOf(e, added[i].vals)
			spec.seriesList = append(spec.seriesList, seriesSpec{label: added[i].label, modality: added[i].vals["Modality"], instances: 1,
				row: search.Extract(added[i].ds, instanceOf(uid, i, 0))})
		}
		e.archiveStudy(spec)
		got := seriesPaths(first.Series)
		for next := first.Next; next != ""; {
			q.Page.Cursor = next
			r, err := e.p.Search(e.ctx, q)
			e.ok("Search "+order, err)
			got = append(got, seriesPaths(r.Series)...)
			next = r.Next
		}
		// Every series of the tenant but the one archived before the last
		// row read (the first walk's series were archived before the second
		// began, so the second reads them all).
		fx = append(fx, added...)
		items := e.sortItems(query.LevelSeries, fx, studies, false)
		items = slices.DeleteFunc(items, func(i sortItem) bool { return i.path == "pat-n/stu-"+strconv.Itoa(uid)+"/early" })
		if want := sortReference(items, order); !slices.Equal(got, want) {
			e.Errorf("order %q with series archived after the first page:\n got  %v\n want %v", order, got, want)
		}
	}
}

// testSearchSortBound guards the bound of a search the database sorts: one
// that matches more rows than the bound is refused before any row is read,
// naming search.sort-rows, one that matches as many is served, and a search
// read from an index is served whatever the bound, since it sorts nothing.
func testSearchSortBound(e *penv) {
	fx, _ := e.sortTenant()
	n := int64(len(fx))
	_, err := e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelSeries, "Modality, SliceThickness", "", n-1), 5))
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "search.sort-rows") ||
		!strings.Contains(fault.Message(err), "more than "+strconv.FormatInt(n-1, 10)+" rows") {
		e.Errorf("a sorted search of %d rows bound by %d: %v; want a precondition failure naming the bound and search.sort-rows", n, n-1, err)
	}
	r, err := e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelSeries, "Modality, SliceThickness", "", n), 5))
	if e.ok("a sorted search of as many rows as its bound", err); len(r.Series) != 5 {
		e.Errorf("a sorted search bound by its %d rows answers %d, want 5", n, len(r.Series))
	}
	_, err = e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelSeries, "SliceThickness", `Modality = "mr"`, 1), 5))
	if fault.KindOf(err) != fault.Precondition {
		e.Errorf("a sorted search by another field than its condition, bound by 1: %v; want a precondition failure", err)
	}
	if _, err := e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelSeries, "SliceThickness desc", "", 1), 5)); err != nil {
		e.Errorf("a search read from an index, bound by 1: %v; want it served", err)
	}
	if _, err := e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelStudy, "study.date desc", "study.date < 2030-01-01", 1), 5)); err != nil {
		e.Errorf("a search of studies by date, kept to a range of dates, bound by 1: %v; want it served", err)
	}
}

// withPage returns q with a first page of limit rows.
func withPage(q tenant.SearchQuery, limit int) tenant.SearchQuery {
	q.Page = master.Page{Limit: limit}
	return q
}

// testSearchSortRefusals guards what a sorted search refuses: a field that
// does not sort at the level, and a page token of another order, of no
// order, or used by a search without one, each with the message every
// refused token has.
func testSearchSortRefusals(e *penv) {
	e.sortTenant()
	for order, want := range map[string]string{
		"ImageType":        "multi-valued",
		"study.date":       "held at level study",
		"PatientName desc": "multi-valued",
	} {
		_, err := e.p.Search(e.ctx, withPage(e.sortedSearch(query.LevelSeries, order, "", 1000), 5))
		if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), want) {
			e.Errorf("a search of series sorted by %s: %v; want Invalid saying %q", order, err, want)
		}
	}
	page := func(q tenant.SearchQuery) string {
		r, err := e.p.Search(e.ctx, withPage(q, 2))
		e.ok("Search", err)
		if r.Next == "" {
			e.Fatal("the first page has no next page")
		}
		return r.Next
	}
	byIndex := page(e.sortedSearch(query.LevelSeries, "Modality", "", 1000))
	bounded := page(e.sortedSearch(query.LevelSeries, "Modality, SliceThickness", "", 1000))
	unsorted := page(tenant.SearchQuery{Level: query.LevelSeries, Now: T0})
	for _, c := range []struct {
		name   string
		q      tenant.SearchQuery
		cursor string
	}{
		{"the other direction", e.sortedSearch(query.LevelSeries, "Modality desc", "", 1000), byIndex},
		{"another field", e.sortedSearch(query.LevelSeries, "SliceThickness", "", 1000), byIndex},
		{"a longer order", e.sortedSearch(query.LevelSeries, "Modality, SliceThickness desc", "", 1000), bounded},
		{"an index order's token in a sorted one", e.sortedSearch(query.LevelSeries, "Modality, SliceThickness", "", 1000), byIndex},
		{"an unsorted token", e.sortedSearch(query.LevelSeries, "Modality", "", 1000), unsorted},
		{"a sorted token in an unsorted search", tenant.SearchQuery{Level: query.LevelSeries, Now: T0}, byIndex},
		{"another condition", e.sortedSearch(query.LevelSeries, "Modality", `Modality = "mr"`, 1000), byIndex},
	} {
		c.q.Page = master.Page{Limit: 2, Cursor: c.cursor}
		_, err := e.p.Search(e.ctx, c.q)
		if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "page token") {
			e.Errorf("%s: %v; want Invalid naming the page token", c.name, err)
		}
	}
}
