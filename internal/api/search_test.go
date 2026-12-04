// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testSearch guards Search: reader on the tenant; the rows of a search over
// real archived files are those the catalog's own modality filter lists, at
// each level; a count, a facet and a page agree with them; a condition that
// does not parse, that no index serves or that names a field the table does
// not hold is invalid, and is audited without its values; and a masked key
// finds no row archived as received.
func testSearch(t *testing.T) {
	d := newCatalogData(t)
	req := func(mod func(*v1.SearchRequest)) func(clients) outcome {
		return func(c clients) outcome {
			r := &v1.SearchRequest{Tenant: "lab1"}
			mod(r)
			return call(c.search.Search, r)
		}
	}
	d.refusals(t, "Search", func(c clients, tenant string) outcome {
		return call(c.search.Search, &v1.SearchRequest{Tenant: tenant})
	})
	reader := d.f.as(d.f.lab1Reader)
	modalities := map[string]bool{}
	for _, s := range d.seriesList {
		modalities[s.GetModality()] = true
	}
	for m := range modalities {
		var want []string
		for _, s := range d.seriesList {
			if s.GetModality() == m {
				want = append(want, seriesKey(s))
			}
		}
		slices.Sort(want)
		r := mustCall[*v1.SearchResponse](t, "Search "+m, req(func(r *v1.SearchRequest) {
			r.Query = `Modality == "` + m + `"`
			r.Count, r.Facet, r.PageSize = true, "Modality", 1
		})(reader))
		var got []string
		for {
			got = append(got, seriesKey(r.GetSeries()[0]))
			if r.GetNextPageToken() == "" {
				break
			}
			tok := r.GetNextPageToken()
			r = mustCall[*v1.SearchResponse](t, "Search next", req(func(r *v1.SearchRequest) {
				r.Query, r.PageSize, r.PageToken = `Modality == "`+m+`"`, 1, tok
			})(reader))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("a search for %s finds %v, the catalog lists %v", m, got, want)
		}
	}
	all := mustCall[*v1.SearchResponse](t, "Search of every series", req(func(r *v1.SearchRequest) { r.Count, r.Facet = true, "Modality" })(reader))
	if all.TotalCount == nil || int(all.GetTotalCount()) != len(d.seriesList) || all.GetTotalIsLowerBound() || len(all.GetSeries()) != len(d.seriesList) {
		t.Errorf("a search of every series answers %d series with count %v, want %d", len(all.GetSeries()), all.TotalCount, len(d.seriesList))
	}
	var counted int64
	for _, f := range all.GetFacet() {
		counted += f.GetCount()
	}
	if int(counted) != len(d.seriesList) || len(all.GetFacet()) != len(modalities) {
		t.Errorf("the facet of Modality is %v over %d series", all.GetFacet(), len(d.seriesList))
	}
	for _, m := range []string{"MR", "CT"} {
		if !modalities[m] {
			continue
		}
		want := d.studyWith(t, m)
		r := mustCall[*v1.SearchResponse](t, "Search studies", req(func(r *v1.SearchRequest) {
			r.Level, r.Query = v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Modality == "`+m+`")`
		})(reader))
		if !slices.Contains(studyKeys(r.GetStudies()), studyKey(want)) {
			t.Errorf("the studies holding a %s series are %v, want %s among them", m, studyKeys(r.GetStudies()), studyKey(want))
		}
		break
	}
	patients := mustCall[*v1.SearchResponse](t, "Search patients", req(func(r *v1.SearchRequest) {
		r.Level, r.Query = v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has study (has series (Modality present))`
	})(reader))
	if len(patients.GetPatients()) != len(d.patients) {
		t.Errorf("the patients holding a series with a modality are %d, want %d", len(patients.GetPatients()), len(d.patients))
	}
	bad := func(name string, mod func(*v1.SearchRequest), msg string) tcase {
		return tcase{name: name, as: d.f.lab1Reader, call: req(mod), code: connect.CodeInvalidArgument, msg: msg, audit: inTenant("lab1", master.OutcomeFailed)}
	}
	d.f.run(t, []tcase{
		{name: "audited", as: d.f.lab1Reader, call: req(func(r *v1.SearchRequest) { r.Query = `Modality == "Smith^John"` }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-", details: map[string]string{"level": "unspecified", "fields": "Modality"}}},
		bad("a condition that does not parse", func(r *v1.SearchRequest) { r.Query = `Modality ==` }, "query"),
		bad("a negation alone", func(r *v1.SearchRequest) { r.Query = `not Modality == "MR"` }, "negation"),
		bad("a contains of two characters", func(r *v1.SearchRequest) { r.Query = `SeriesDescription contains "mp"` }, "three characters"),
		bad("a field the table does not hold", func(r *v1.SearchRequest) { r.Query = `PatientBirthDate == 2000-01-01` }, "PatientBirthDate"),
		bad("a level the contract does not define", func(r *v1.SearchRequest) { r.Level = 77 }, "level"),
		bad("a facet of a field of another level", func(r *v1.SearchRequest) { r.Facet = "study.date" }, "facet"),
		bad("a page token that is not the search's", func(r *v1.SearchRequest) { r.PageToken = "garbage" }, "page"),
		bad("a page size above the bound", func(r *v1.SearchRequest) { r.PageSize = 100000 }, "page_size"),
	})
	// A masked key finds no series archived as received, whatever it asks.
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	seen := mustCall[*v1.ListSeriesResponse](t, "ListSeries masked", call(d.f.as(masked).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 1000})).GetSeries()
	var visible []string
	for _, s := range seen {
		if !s.GetValuesWithheld() {
			visible = append(visible, seriesKey(s))
		}
	}
	for _, q := range []string{"", `Modality present`, `has study (study.date absent or study.date present)`} {
		r := mustCall[*v1.SearchResponse](t, "Search masked", req(func(r *v1.SearchRequest) { r.Query, r.Count = q, true })(d.f.as(masked)))
		var got []string
		for _, s := range r.GetSeries() {
			got = append(got, seriesKey(s))
		}
		slices.Sort(got)
		slices.Sort(visible)
		if !slices.Equal(got, visible) || int(r.GetTotalCount()) != len(visible) {
			t.Errorf("a masked key's search %q finds %v counting %d, want the series not archived as received %v", q, got, r.GetTotalCount(), visible)
		}
	}
	t.Run("PatientAndStudyKeys", testSearchPatientAndStudyKeys)
}

// testSearchPatientAndStudyKeys guards the attributes of the patient and the
// study a search can name: the reader finds series by each, with every series the
// archive holds a value of, and a masked key finds none archived as received
// however it asks for them (by a condition, a count or a facet), so it
// learns no value read before de-identification.
func testSearchPatientAndStudyKeys(t *testing.T) {
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	search := func(c clients, q, facet string) *v1.SearchResponse {
		return mustCall[*v1.SearchResponse](t, "Search "+q, call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", Query: q, Count: true, Facet: facet, PageSize: 100}))
	}
	var visible []string
	for _, s := range mustCall[*v1.ListSeriesResponse](t, "ListSeries masked", call(d.f.as(masked).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 1000})).GetSeries() {
		if !s.GetValuesWithheld() {
			visible = append(visible, seriesKey(s))
		}
	}
	withheld := 0
	for _, k := range []string{"PatientName", "PatientID", "AccessionNumber", "StudyID", "StudyTime"} {
		q := k + ` present`
		all := search(reader, q, k)
		if len(all.GetSeries()) == 0 {
			continue
		}
		got := search(d.f.as(masked), q, k)
		for _, s := range got.GetSeries() {
			if !slices.Contains(visible, seriesKey(s)) {
				t.Errorf("a masked key's search %q finds %s, archived as received", q, seriesKey(s))
			}
		}
		for _, s := range all.GetSeries() {
			if !slices.Contains(visible, seriesKey(s)) {
				withheld++
			}
		}
		var counted, seenCount int64
		for _, f := range got.GetFacet() {
			counted += f.GetCount()
		}
		for _, s := range all.GetSeries() {
			if slices.Contains(visible, seriesKey(s)) {
				seenCount++
			}
		}
		if counted != seenCount || got.GetTotalCount() != seenCount {
			t.Errorf("a masked key's %q counts %d with a facet of %d, want the %d series it may see", q, got.GetTotalCount(), counted, seenCount)
		}
	}
	if withheld == 0 {
		t.Error("no series archived as received holds a patient or study attribute: the masked search proves nothing")
	}
}

// studyKeys returns the keys of studies.
func studyKeys(ss []*v1.Study) []string {
	var out []string
	for _, s := range ss {
		out = append(out, studyKey(s))
	}
	return out
}

// testListSearchAttributes guards ListSearchAttributes: reader on the
// tenant; every attribute of the search tables is listed, ready.
func testListSearchAttributes(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "ListSearchAttributes", func(c clients, tenant string) outcome {
		return call(c.search.ListSearchAttributes, &v1.ListSearchAttributesRequest{Tenant: tenant})
	})
	r := mustCall[*v1.ListSearchAttributesResponse](t, "ListSearchAttributes", call(d.f.as(d.f.lab1Reader).search.ListSearchAttributes,
		&v1.ListSearchAttributesRequest{Tenant: "lab1"}))
	got := map[string]bool{}
	for _, a := range r.GetAttributes() {
		got[a.GetField()] = a.GetReady()
	}
	for _, k := range []string{"Modality", "SeriesDescription", "SliceThickness", "ImageType", "OperatorsName",
		"PatientName", "PatientID", "AccessionNumber", "StudyID", "StudyTime"} {
		if ready, ok := got[k]; !ok || !ready {
			t.Errorf("the attribute %s is listed %v ready %v, want listed and ready", k, ok, ready)
		}
	}
	// Each attribute says what it holds, its kind and an example; the
	// catalog fields do the same.
	kinds := map[string]string{"PatientName": "person name", "PatientID": "text", "Modality": "code", "StudyTime": "time",
		"SliceThickness": "number", "AcquisitionDate": "date", "AcquisitionDateTime": "date and time"}
	for _, a := range r.GetAttributes() {
		if a.GetDescription() == "" || a.GetKind() == "" || a.GetExample() == "" {
			t.Errorf("the attribute %s is listed with description %q, kind %q and example %q", a.GetField(), a.GetDescription(), a.GetKind(), a.GetExample())
		}
		if want, ok := kinds[a.GetField()]; ok && a.GetKind() != want {
			t.Errorf("the attribute %s has kind %q, want %q", a.GetField(), a.GetKind(), want)
		}
		if multi := a.GetField() == "PatientName" || a.GetField() == "ImageType"; multi && !a.GetMulti() {
			t.Errorf("the attribute %s is not listed as holding several values", a.GetField())
		}
	}
	catalog := map[string]*v1.SearchCatalogField{}
	for _, f := range r.GetCatalogFields() {
		catalog[f.GetField()] = f
		if f.GetDescription() == "" || f.GetKind() == "" || f.GetExample() == "" || f.GetLevel() == "" {
			t.Errorf("the catalog field %s is listed incompletely: %v", f.GetField(), f)
		}
	}
	for field, level := range map[string]string{"study.date": "study", "study.receiver": "study", "calling_ae": "study", "called_ae": "study", "patient.label": "patient"} {
		if f := catalog[field]; f == nil || f.GetLevel() != level {
			t.Errorf("the catalog field %s is listed as %v, want level %s", field, f, level)
		}
	}
}
