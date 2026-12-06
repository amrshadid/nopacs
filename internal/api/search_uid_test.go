// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestSearchByUIDAndAlias guards the UIDs and the DICOM keywords a search
// names: each study's and series' UID, written by its catalog field, by its
// keyword or by its tag, with == or =, finds exactly its row;
// ModalitiesInStudy at the study level finds the studies holding a series of
// that modality, and StudyDate what study.date finds; a page token made with
// an alias serves the same search written with the field; a facet of an
// alias is the facet of its field; the audit entry names the field, never
// the keyword; and a value that is not a UID, an alias kept to the study
// level used at another, and a facet of it are refused, the refusal naming
// the field and never the value.
func TestSearchByUIDAndAlias(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	search := func(level v1.SearchLevel, q, facet, token string, size int32) *v1.SearchResponse {
		t.Helper()
		return mustCall[*v1.SearchResponse](t, "Search "+q, call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: q,
			Facet: facet, PageToken: token, PageSize: size, Count: true}))
	}
	study, series := v1.SearchLevel_SEARCH_LEVEL_STUDY, v1.SearchLevel_SEARCH_LEVEL_SERIES
	for _, s := range d.studies {
		uid := s.GetStudyInstanceUid()
		for _, q := range []string{`study.study_uid == "` + uid + `"`, `StudyInstanceUID == "` + uid + `"`, `(0020,000D) = "` + uid + `"`} {
			if got := studyKeys(search(study, q, "", "", 0).GetStudies()); !slices.Equal(got, []string{studyKey(s)}) {
				t.Errorf("the search %q finds %v, want the one study %s", q, got, studyKey(s))
			}
		}
	}
	for _, s := range d.seriesList {
		uid := s.GetSeriesInstanceUid()
		for _, q := range []string{`SeriesInstanceUID == "` + uid + `"`, `(0020,000E) in ("` + uid + `", "2.25.1")`} {
			if got := keys(search(series, q, "", "", 0).GetSeries(), seriesKey); !slices.Equal(got, []string{seriesKey(s)}) {
				t.Errorf("the search %q finds %v, want the one series %s", q, got, seriesKey(s))
			}
		}
	}
	for _, pair := range [][2]string{
		{`ModalitiesInStudy == "MR"`, `has series (Modality == "MR")`},
		{`ModalitiesInStudy in ("CT", "MR")`, `has series (Modality in ("CT", "MR"))`},
		{`StudyDate present`, `study.date present`},
	} {
		got, want := studyKeys(search(study, pair[0], "", "", 0).GetStudies()), studyKeys(search(study, pair[1], "", "", 0).GetStudies())
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("the search %q finds %v, %q finds %v: want the same rows, at least one", pair[0], got, pair[1], want)
		}
	}
	uid := d.studies[0].GetStudyInstanceUid()
	req := func(level v1.SearchLevel, q, facet string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: q, Facet: facet})
		}
	}
	hidesValue := func(value string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			if o.err == nil || strings.Contains(o.err.Error(), value) {
				t.Errorf("the refusal %v names the value %q", o.err, value)
			}
		}
	}
	refused := inTenant("lab1", master.OutcomeFailed)
	d.f.run(t, []tcase{
		{name: "audited by the field", as: d.f.lab1Reader, call: req(study, `StudyInstanceUID == "`+uid+`"`, "StudyDate"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"level": "study", "fields": "study.study_uid", "facet": "study.date"}}},
		{name: "a value that is not a UID", as: d.f.lab1Reader, call: req(study, `StudyInstanceUID == "1.2 345"`, ""), code: connect.CodeInvalidArgument,
			msg: "StudyInstanceUID: the value is not a UID", check: hidesValue("1.2 345"), audit: refused},
		{name: "the second value of a list", as: d.f.lab1Reader, call: req(series, `SeriesInstanceUID in ("1.2.3", "1.2.x9")`, ""), code: connect.CodeInvalidArgument,
			msg: "value 2 is not a UID", check: hidesValue("1.2.x9"), audit: refused},
		{name: "a UID longer than 64 bytes", as: d.f.lab1Reader, call: req(study, `study.study_uid == "1.`+strings.Repeat("2", 70)+`"`, ""),
			code: connect.CodeInvalidArgument, msg: "64 bytes", audit: refused},
		{name: "ModalitiesInStudy at the series level", as: d.f.lab1Reader, call: req(series, `ModalitiesInStudy == "MR"`, ""), code: connect.CodeInvalidArgument,
			msg: "ModalitiesInStudy", audit: refused},
		{name: "a facet of ModalitiesInStudy", as: d.f.lab1Reader, call: req(study, "", "ModalitiesInStudy"), code: connect.CodeInvalidArgument,
			msg: "facet Modality", audit: refused},
	})
	// The refused search's entry says the query was invalid and keeps no value.
	for _, e := range d.f.tenantLog("lab1") {
		for k, v := range e.Details {
			if strings.Contains(v, "1.2 345") || strings.Contains(v, "1.2.x9") {
				t.Errorf("an entry keeps a refused value in %s=%q", k, v)
			}
		}
	}
	if a, b := search(study, "", "StudyDate", "", 0).GetFacet(), search(study, "", "study.date", "", 0).GetFacet(); len(b) == 0 || !proto.Equal(&v1.SearchResponse{Facet: a}, &v1.SearchResponse{Facet: b}) {
		t.Errorf("the facet of StudyDate is %v, of study.date %v", a, b)
	}
	// A page token is bound to the field: the alias's token serves the field.
	first := search(study, `StudyDate present or StudyDate absent`, "", "", 1)
	if first.GetNextPageToken() == "" || len(first.GetStudies()) != 1 {
		t.Fatalf("the first page of every study by StudyDate is %v", first)
	}
	next := search(study, `study.date present or study.date absent`, "", first.GetNextPageToken(), 1)
	if len(next.GetStudies()) != 1 || studyKey(next.GetStudies()[0]) == studyKey(first.GetStudies()[0]) {
		t.Errorf("the token of the search by StudyDate answers %v after %v with study.date, want the next study", next.GetStudies(), first.GetStudies())
	}
}

// TestSearchMaskedUIDOfStudyArchivedAsReceived guards what a key that may not
// see original values learns from a UID: searching by the UID of a study (or
// a series) archived as received answers the same bytes as searching by a
// UID the tenant never held, count and facet included, while it finds the
// de-identified study by its UID, and a plain reader finds the one archived
// as received.
func TestSearchMaskedUIDOfStudyArchivedAsReceived(t *testing.T) {
	t.Parallel()
	f, _, path, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	all := mustCall[*v1.SearchResponse](t, "Search", call(f.as(f.lab1Reader).search.Search, &v1.SearchRequest{Tenant: "lab1", PageSize: 1000}))
	var receivedStudy, receivedSeries, cleanStudy string
	for _, s := range all.GetSeries() {
		if s.GetPatientLabel() == path.Patient && s.GetStudyLabel() == path.Study && s.GetLabel() == path.Series {
			receivedSeries = s.GetSeriesInstanceUid()
		}
	}
	studies := mustCall[*v1.SearchResponse](t, "Search", call(f.as(f.lab1Reader).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, PageSize: 1000}))
	for _, s := range studies.GetStudies() {
		switch {
		case s.GetPatientLabel() == path.Patient && s.GetLabel() == path.Study:
			receivedStudy = s.GetStudyInstanceUid()
		case s.GetPatientLabel() == clean.Patient && s.GetLabel() == clean.Study:
			cleanStudy = s.GetStudyInstanceUid()
		}
	}
	if receivedStudy == "" || receivedSeries == "" || cleanStudy == "" || receivedStudy == cleanStudy {
		t.Fatalf("the fixture's UIDs: study archived as received %q, its series %q, the de-identified study %q", receivedStudy, receivedSeries, cleanStudy)
	}
	answer := func(c caller, level v1.SearchLevel, q, facet string) []byte {
		t.Helper()
		r := mustCall[*v1.SearchResponse](t, "Search "+q, call(f.as(c).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: q, Count: true, Facet: facet}))
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const unknown = "2.25.123456789"
	for _, c := range []struct {
		level          v1.SearchLevel
		field, facet   string
		received, seen string
	}{
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, "StudyInstanceUID", "study.date", receivedStudy, cleanStudy},
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, "study.study_uid", "", receivedStudy, cleanStudy},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, "SeriesInstanceUID", "Modality", receivedSeries, ""},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, "has study (StudyInstanceUID", "Modality", receivedStudy, ""},
	} {
		cond := func(uid string) string {
			q := c.field + ` == "` + uid + `"`
			if strings.HasPrefix(c.field, "has ") {
				q += ")"
			}
			return q
		}
		got, want := answer(masked, c.level, cond(c.received), c.facet), answer(masked, c.level, cond(unknown), c.facet)
		if !slices.Equal(got, want) {
			t.Errorf("a masked key's %s answers %x, for a UID never held %x: want the same bytes", cond(c.received), got, want)
		}
		if slices.Equal(answer(f.lab1Reader, c.level, cond(c.received), c.facet), want) {
			t.Errorf("a plain reader's %s answers what a UID never held does: the test proves nothing", cond(c.received))
		}
		if c.seen != "" {
			r := mustCall[*v1.SearchResponse](t, "Search", call(f.as(masked).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: c.level, Query: cond(c.seen)}))
			if len(r.GetStudies()) != 1 {
				t.Errorf("a masked key's %s finds %v, want the de-identified study", cond(c.seen), r.GetStudies())
			}
		}
	}
}

// TestExportByUIDAndAlias guards the export's names: a condition by
// StudyInstanceUID exports the one study, as a search does, and its entry
// names the field study.study_uid; StudyDate in the fields is the column
// study.date; ModalitiesInStudy exports the studies holding a series of that
// modality; and a value that is not a UID, or ModalitiesInStudy named as a
// column, is refused 400 before any byte, the entry saying the query was
// invalid without its value.
func TestExportByUIDAndAlias(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	reader := d.f.lab1Reader
	st := d.studies[0]
	a := s.export(t, reader, "level=study&fields=StudyDate&q="+urlQuery(`StudyInstanceUID == "`+st.GetStudyInstanceUid()+`"`))
	header, rows := csvRows(t, a)
	if got := exportKeys(header, rows, "study"); !slices.Equal(got, []string{studyKey(st)}) || header[len(header)-1] != "study.date" ||
		rows[0][len(header)-1] != st.GetStudyDate() {
		t.Errorf("the export of one study by its UID holds %v under %v, want %s with its date %q under study.date", rows, header, studyKey(st), st.GetStudyDate())
	}
	if en := entriesOf(d.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader)); len(en) != 1 || en[0].Details["fields"] != "study.study_uid" {
		t.Errorf("the export's entry is %+v, want the fields study.study_uid", en)
	}
	want, _ := searchKeys(t, d.f, reader, v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Modality == "MR")`)
	header, rows = csvRows(t, s.export(t, reader, "level=study&q="+urlQuery(`ModalitiesInStudy == "MR"`)))
	if got := exportKeys(header, rows, "study"); len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("the export of ModalitiesInStudy MR holds %v, a search of the studies with an MR series %v", got, want)
	}
	for _, c := range []struct{ name, query, value string }{
		{"a value that is not a UID", "level=study&q=" + urlQuery(`StudyInstanceUID == "1.2 345"`), "1.2 345"},
		{"ModalitiesInStudy as a column", "level=study&fields=ModalitiesInStudy", ""},
	} {
		a := s.export(t, reader, c.query)
		if a.status != http.StatusBadRequest || len(a.trailer.Values(api.ExportCompleteTrailer)) != 0 {
			t.Errorf("%s: answered %d with trailers %v, want 400 and none", c.name, a.status, a.trailer)
		}
		if c.value != "" && strings.Contains(string(a.body), c.value) {
			t.Errorf("%s: the refusal %s names the value", c.name, a.body)
		}
		en := entriesOf(d.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Outcome != master.OutcomeFailed {
			t.Errorf("%s: the entries are %+v, want one failed", c.name, en)
		} else if c.value != "" && en[0].Details["query"] != "invalid" {
			t.Errorf("%s: the entry's details are %v, want the query invalid", c.name, en[0].Details)
		}
	}
}

// TestCreateJobSendBatchByUID guards a batch send's search by a DICOM
// keyword: StudyInstanceUID at the study level makes the one job of that
// study, its entry naming the field study.study_uid; a value that is not a
// UID is refused, naming the field and not the value.
func TestCreateJobSendBatchByUID(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	batch := func(q string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_SendBatch{SendBatch: &v1.SendBatchJob{Sender: "pacs", Query: q, Level: "study"}}})
		}
	}
	sub, ses := d.study.GetPatientLabel(), d.study.GetLabel()
	f.run(t, []tcase{
		{name: "a value that is not a UID", as: d.operator, call: batch(`StudyInstanceUID == "1.2 345"`), code: connect.CodeInvalidArgument,
			msg: "send_batch.query: query: StudyInstanceUID: the value is not a UID",
			check: func(t *testing.T, o outcome) {
				if strings.Contains(o.err.Error(), "1.2 345") {
					t.Errorf("the refusal %v names the value", o.err)
				}
			},
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"source": "search", "fields": "invalid"}}},
		{name: "a study by its UID", as: d.operator, call: batch(`StudyInstanceUID == "` + d.study.GetStudyInstanceUid() + `"`),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"source": "search", "level": "study", "fields": "study.study_uid",
				"jobs": "1", "targets": sub + "/" + ses}}},
	})
}
