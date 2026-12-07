// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"cmp"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// refusedPage is the message every refused page token is answered with.
const refusedPage = "page_token: is not one this list returned for these arguments"

// TestSearchOrder guards a search's order on the API: a walk by pages of one
// row of series by SeriesNumber descending then Modality, and of studies by
// StudyDate descending, answers every row once in that order, an absent
// value last; the page token of an ordered search is sealed (it shows no
// sort value) and serves only its own order: altered, of another order, or
// one an unordered search made, it is refused with the message of every
// refused page token; the audit entry holds the order's fields, an alias as
// its field, and directions, never a value; an order the level cannot be
// sorted by, of four fields or naming one twice, is refused as invalid
// naming the field; and an order the database must sort is refused past
// search.sort-rows as a precondition failure naming the setting, the
// tenant's own value of it when one is set.
func TestSearchOrder(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	order := func(text ...string) []*v1.SearchOrder {
		var out []*v1.SearchOrder
		for _, o := range text {
			field, dir, _ := strings.Cut(o, " ")
			out = append(out, &v1.SearchOrder{Field: field, Descending: dir == "desc"})
		}
		return out
	}
	page := func(level v1.SearchLevel, q string, o []*v1.SearchOrder, token string) *v1.SearchResponse {
		t.Helper()
		return mustCall[*v1.SearchResponse](t, "Search", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: q,
			Order: o, PageToken: token, PageSize: 1}))
	}
	series, study := v1.SearchLevel_SEARCH_LEVEL_SERIES, v1.SearchLevel_SEARCH_LEVEL_STUDY

	// Series by SeriesNumber descending, then Modality: every page one row.
	var walked []*v1.Series
	var tokens []string
	for token := ""; ; {
		r := page(series, "", order("SeriesNumber desc", "Modality"), token)
		if len(r.GetSeries()) != 1 {
			t.Fatalf("a page of one row holds %d", len(r.GetSeries()))
		}
		walked = append(walked, r.GetSeries()...)
		if token = r.GetNextPageToken(); token == "" {
			break
		}
		tokens = append(tokens, token)
	}
	if got, want := keys(walked, seriesKey), keys(d.seriesList, seriesKey); !slices.Equal(got, want) {
		t.Fatalf("the walk answers %v, want every series once: %v", got, want)
	}
	if !slices.IsSortedFunc(walked, func(a, b *v1.Series) int {
		if c := cmpAbsentLast(a.SeriesNumber, b.SeriesNumber, true); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToUpper(a.GetModality()), strings.ToUpper(b.GetModality()))
	}) {
		t.Errorf("the walk is not by SeriesNumber descending, absent last, then Modality: %v", seriesNumbers(walked))
	}
	// The token holds no sort value: neither the series number nor the
	// modality of its row as the database's cursor writes a field, its
	// length, a colon, its kind and its value. A sealed token's bytes are
	// random, so a short value alone ("n4", "MR") turns up in them by chance;
	// a whole field does not.
	field := func(f string) string { return strconv.Itoa(len(f)) + ":" + f }
	for i, tok := range tokens {
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil {
			t.Fatalf("token %d is not base64: %v", i, err)
		}
		if n := walked[i].SeriesNumber; n != nil && strings.Contains(string(raw), field("n"+strconv.Itoa(int(*n)))) {
			t.Errorf("token %d shows the series number %d of its row", i, *n)
		}
		for _, m := range []string{walked[i].GetModality(), strings.ToUpper(walked[i].GetModality()), strings.ToLower(walked[i].GetModality())} {
			if m != "" && strings.Contains(string(raw), field("t"+m)) {
				t.Errorf("token %d shows the modality %q of its row", i, m)
			}
		}
	}

	// Studies by StudyDate descending, the alias of study.date.
	var studies []*v1.Study
	for token := ""; ; {
		r := page(study, "", order("StudyDate desc"), token)
		studies = append(studies, r.GetStudies()...)
		if token = r.GetNextPageToken(); token == "" {
			break
		}
	}
	if got, want := keys(studies, studyKey), keys(d.studies, studyKey); !slices.Equal(got, want) {
		t.Fatalf("the walk of studies answers %v, want every study once: %v", got, want)
	}
	if !slices.IsSortedFunc(studies, func(a, b *v1.Study) int {
		switch {
		case a.GetStudyDate() == b.GetStudyDate():
			return 0
		case a.GetStudyDate() == "":
			return 1
		case b.GetStudyDate() == "":
			return -1
		}
		return -cmp.Compare(a.GetStudyDate(), b.GetStudyDate())
	}) {
		t.Errorf("the studies are not by date descending, absent last")
	}

	first := page(series, "", order("SeriesNumber desc", "Modality"), "")
	unordered := page(series, "", nil, "")
	altered := []byte(first.GetNextPageToken())
	altered[len(altered)/2] = map[bool]byte{true: 'B', false: 'A'}[altered[len(altered)/2] == 'A']
	req := func(level v1.SearchLevel, q string, o []*v1.SearchOrder, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: q, Order: o, PageToken: token, PageSize: 1})
		}
	}
	refused := inTenant("lab1", master.OutcomeFailed)
	three := threeSeries(d)
	d.f.run(t, []tcase{
		{name: "audited by fields and directions", as: d.f.lab1Reader, call: req(study, "", order("StudyDate desc", "calling_ae"), ""),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"level": "study", "order": "study.date desc, calling_ae"}}},
		{name: "an altered token", as: d.f.lab1Reader, call: req(series, "", order("SeriesNumber desc", "Modality"), string(altered)),
			code: connect.CodeInvalidArgument, msg: refusedPage, audit: refused},
		{name: "a token of another order", as: d.f.lab1Reader, call: req(series, "", order("SeriesNumber", "Modality"), first.GetNextPageToken()),
			code: connect.CodeInvalidArgument, msg: refusedPage, audit: refused},
		{name: "a token an unordered search made", as: d.f.lab1Reader, call: req(series, "", order("SeriesNumber desc", "Modality"), unordered.GetNextPageToken()),
			code: connect.CodeInvalidArgument, msg: refusedPage, audit: refused},
		{name: "an ordered token without the order", as: d.f.lab1Reader, call: req(series, "", nil, first.GetNextPageToken()),
			code: connect.CodeInvalidArgument, msg: refusedPage, audit: refused},
		{name: "a multi-valued field", as: d.f.lab1Reader, call: req(series, "", order("ImageType"), ""), code: connect.CodeInvalidArgument,
			msg: "order: ImageType: it is multi-valued", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"order": "invalid"}}},
		{name: "a field of another level", as: d.f.lab1Reader, call: req(study, "", order("Modality"), ""), code: connect.CodeInvalidArgument,
			msg: "order: Modality: it is held at level series", audit: refused},
		{name: "four fields", as: d.f.lab1Reader, call: req(series, "", order("SeriesNumber", "Modality", "StationName", "BodyPartExamined"), ""),
			code: connect.CodeInvalidArgument, msg: "order: BodyPartExamined: an order names at most 3 fields", audit: refused},
		{name: "a field twice by two names", as: d.f.lab1Reader, call: req(study, "", order("study.date", "StudyDate desc"), ""),
			code: connect.CodeInvalidArgument, msg: "order: StudyDate: it names study.date", audit: refused},
		{name: "an empty field", as: d.f.lab1Reader, call: req(series, "", []*v1.SearchOrder{{}}, ""), code: connect.CodeInvalidArgument,
			msg: "order: each entry names a field", audit: refused},
	})
	// No entry holds a value the walk sorted by.
	for _, e := range d.f.tenantLog("lab1") {
		for k, v := range e.Details {
			for _, s := range d.seriesList {
				if s.GetSeriesInstanceUid() != "" && strings.Contains(v, s.GetSeriesInstanceUid()) {
					t.Errorf("an entry keeps a series' UID in %s=%q", k, v)
				}
			}
		}
	}

	// The database sorts a search whose condition is on another field: past
	// the bound it is refused, naming the setting; at the bound it is served.
	api.SetSortRows(d.f.handlers, 2)
	d.f.run(t, []tcase{
		{name: "past search.sort-rows", as: d.f.lab1Reader, call: req(series, three, order("Modality"), ""), code: connect.CodeFailedPrecondition,
			msg:   "the search matches more than 2 rows, which an order is not made of; narrow the search, sort by the field the condition names, or ask the tenant's admin to raise search.sort-rows",
			audit: refused},
		{name: "read from the index whatever the bound", as: d.f.lab1Reader, call: req(series, "", order("Modality"), ""),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"order": "Modality"}}},
	})
	api.SetSortRows(d.f.handlers, 3)
	r := mustCall[*v1.SearchResponse](t, "Search", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Query: three, Order: order("Modality"), PageSize: 10}))
	if len(r.GetSeries()) != 3 {
		t.Errorf("at search.sort-rows the search answers %d series, want 3", len(r.GetSeries()))
	}

	// Without the stand-in, the bound is the tenant's own search.sort-rows,
	// set through the API on the tenant, not the installation's default.
	call(d.f.as(d.f.lab1Admin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "search.sort-rows", Scope: tenantScope("lab1"), Value: "1234"}})
	api.SetSortRows(d.f.handlers, 0)
	var read []int64
	api.SetSortRowsRead(d.f.handlers, func(n int64) { read = append(read, n) })
	r = mustCall[*v1.SearchResponse](t, "Search", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Query: three, Order: order("Modality"), PageSize: 10}))
	if len(r.GetSeries()) != 3 || !slices.Equal(read, []int64{1234}) {
		t.Errorf("with the tenant's search.sort-rows at 1234 the search answers %d series and read %v, want 3 and [1234]", len(r.GetSeries()), read)
	}
}

// threeSeries returns a condition that matches the first three series of
// the fixture by their UIDs, which no order by another field reads from an
// index: the database sorts its matches.
func threeSeries(d *catalogData) string {
	uids := make([]string, 0, 3)
	for _, s := range d.seriesList[:3] {
		uids = append(uids, `"`+s.GetSeriesInstanceUid()+`"`)
	}
	return "SeriesInstanceUID in (" + strings.Join(uids, ", ") + ")"
}

// cmpAbsentLast compares two optional numbers, an absent one after any
// present, from the largest down when desc.
func cmpAbsentLast(a, b *int32, desc bool) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	case desc:
		return cmp.Compare(*b, *a)
	}
	return cmp.Compare(*a, *b)
}

// seriesNumbers lists the series numbers of rows, "-" for an absent one.
func seriesNumbers(rows []*v1.Series) []string {
	out := make([]string, len(rows))
	for i, s := range rows {
		out[i] = "-"
		if s.SeriesNumber != nil {
			out[i] = strconv.Itoa(int(*s.SeriesNumber))
		}
	}
	return out
}

// TestExportOrder guards the export's order: order=StudyDate desc writes the
// studies by date, the latest first, its entry holding the order's field and
// direction and no value; an order that does not parse, or that the level
// cannot be sorted by, is refused 400 before any byte, its entry saying the
// order was invalid and never quoting a word the caller wrote; and one the database must sort is refused past
// search.sort-rows naming the setting.
func TestExportOrder(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	reader := d.f.lab1Reader
	a := s.export(t, reader, "level=study&fields=study.date&order="+urlQuery("StudyDate desc"))
	header, rows := csvRows(t, a)
	col := slices.Index(header, "study.date")
	if len(rows) != len(d.studies) || col < 0 {
		t.Fatalf("the export holds %v under %v", rows, header)
	}
	if !slices.IsSortedFunc(rows, func(x, y []string) int {
		switch {
		case x[col] == y[col]:
			return 0
		case x[col] == "":
			return 1
		case y[col] == "":
			return -1
		}
		return -cmp.Compare(x[col], y[col])
	}) {
		t.Errorf("the export's dates %v are not the latest first, absent last", rows)
	}
	if en := entriesOf(d.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader)); len(en) != 1 || en[0].Details["order"] != "study.date desc" {
		t.Errorf("the export's entry is %+v, want the order study.date desc", en)
	}
	for _, c := range []struct{ name, query, msg string }{
		{"an order that does not parse", "level=study&order=" + urlQuery("study.date SMITH"), "order: the order does not parse at offset 11"},
		{"a field of another level", "level=study&order=Modality", "order: Modality: it is held at level series"},
	} {
		a := s.export(t, reader, c.query)
		if a.status != http.StatusBadRequest || len(a.trailer.Values(api.ExportCompleteTrailer)) != 0 {
			t.Errorf("%s: answered %d with trailers %v; want 400 and none", c.name, a.status, a.trailer)
		}
		en := entriesOf(d.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Outcome != master.OutcomeFailed || en[0].Details["order"] != "invalid" || !strings.Contains(en[0].Reason, c.msg) || strings.Contains(en[0].Reason, "SMITH") {
			t.Errorf("%s: the entries are %+v, want one failed with the order invalid and the reason %q, never the caller's word", c.name, en, c.msg)
		}
	}
	api.SetSortRows(s.h, 2)
	a = s.export(t, reader, "q="+urlQuery(threeSeries(d))+"&order=SeriesNumber")
	if a.status == http.StatusOK || len(a.trailer.Values(api.ExportCompleteTrailer)) != 0 {
		t.Errorf("an export the database sorts past search.sort-rows answered %d with trailers %v", a.status, a.trailer)
	}
	en := entriesOf(d.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))
	if len(en) != 1 || en[0].Outcome != master.OutcomeFailed || !strings.Contains(en[0].Reason, "ask the tenant's admin to raise search.sort-rows") {
		t.Errorf("the export past search.sort-rows wrote %+v, want one failed entry naming the setting", en)
	}
	api.SetSortRows(s.h, 3)
	if _, rows := csvRows(t, s.export(t, reader, "q="+urlQuery(threeSeries(d))+"&order=SeriesNumber")); len(rows) != 3 {
		t.Errorf("at search.sort-rows the export holds %d rows, want 3", len(rows))
	}
}
