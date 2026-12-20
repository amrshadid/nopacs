// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// maskRig is lab1 holding six patients archived as received, each with the
// identifying values testkit.IdentifiedFiles writes, a masked reader of
// lab1, and the stand-ins of the export and DICOMweb routes.
type maskRig struct {
	f        *placeFixture
	files    []testkit.IdentifiedFile
	masked   caller
	maskedID string
	exp, web *dataServer
	// dates is each patient's true study date, by its label.
	dates map[string]string
	// times are the times the archive kept of every row (archived and
	// changed), each as its seconds since 1970 and as RFC 3339 to the
	// minute, the forms answers write them in.
	times []string
	// sender is a masked operator of lab1 that sends to the sender
	// "research", which lab1 lists for masked keys; both are made once,
	// by jobAnswers (sendOnce).
	sender   caller
	sendOnce sync.Once
}

// newMaskRig returns the rig with lab1's mask on and boxes ticked.
func newMaskRig(t *testing.T, keep string) *maskRig {
	t.Helper()
	r := &maskRig{f: newPlaceFixture(t)}
	r.files = testkit.IdentifiedFiles(t, filepath.Join("..", "receive", "testdata"), 6)
	raw := make([][]byte, 0, len(r.files))
	for _, x := range r.files {
		raw = append(raw, x.Bytes)
	}
	receiveArchive(t, r.f, raw)
	r.masked, r.maskedID = r.f.maskedKey(r.f.onTenant("lab1", master.RoleReader))
	r.exp, r.web = serveExport(t, r.f.env), serveWeb(t, r.f.env)
	r.dates = map[string]string{}
	for _, s := range r.studies(t, r.f.lab1Reader) {
		r.dates[s.GetPatientLabel()] = s.GetStudyDate()
	}
	if len(r.dates) != 6 {
		t.Fatalf("%d patients archived, want 6", len(r.dates))
	}
	cat := r.f.as(r.f.lab1Reader).catalog
	var stamps []*timestamppb.Timestamp
	for _, p := range mustCall[*v1.ListPatientsResponse](t, "ListPatients", call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"})).GetPatients() {
		stamps = append(stamps, p.GetArchiveTime(), p.GetUpdateTime())
	}
	for _, s := range r.studies(t, r.f.lab1Reader) {
		stamps = append(stamps, s.GetArchiveTime(), s.GetUpdateTime())
	}
	for _, s := range mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries() {
		stamps = append(stamps, s.GetArchiveTime(), s.GetUpdateTime())
	}
	for _, s := range mustCall[*v1.SearchResponse](t, "Search", r.search(r.f.lab1Reader, &v1.SearchRequest{Level: v1.SearchLevel_SEARCH_LEVEL_INSTANCE})).GetInstances() {
		stamps = append(stamps, s.GetArchiveTime())
	}
	for _, ts := range stamps {
		if ts != nil {
			r.times = append(r.times, strconv.FormatInt(ts.GetSeconds(), 10), ts.AsTime().UTC().Format("2006-01-02T15:04"))
		}
	}
	if len(r.times) == 0 {
		t.Fatal("the archive kept no time of a row")
	}
	r.set(t, "on", keep)
	return r
}

// set sets lab1's mask and its boxes.
func (r *maskRig) set(t *testing.T, mask, keep string) {
	t.Helper()
	r.f.setSetting(tenantScope("lab1"), settings.Mask, mask)
	r.f.setSetting(tenantScope("lab1"), settings.MaskKeep, keep)
}

// studies returns every study of lab1 as c lists them.
func (r *maskRig) studies(t *testing.T, c caller) []*v1.Study {
	t.Helper()
	return mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(r.f.as(c).catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies()
}

// search makes one search as c.
func (r *maskRig) search(c caller, req *v1.SearchRequest) outcome {
	req.Tenant = "lab1"
	return call(r.f.as(c).search.Search, req)
}

// answer is one answer of the server to a masked key, as text, and where it
// came from.
type answer struct {
	from, text string
}

// answers returns every answer a masked key c is given by each way the
// server reads the catalog: the catalog's lists and gets, searches of each
// level with a count and facets, searches the mask refuses (their errors),
// exports in both formats with every column a search table holds, and
// QIDO-RS at each level.
func (r *maskRig) answers(t *testing.T, c caller) []answer {
	t.Helper()
	var out []answer
	add := func(from string, o outcome) {
		if o.err != nil {
			out = append(out, answer{from, o.err.Error()})
			return
		}
		out = append(out, answer{from, fmt.Sprint(o.res)})
	}
	cat := r.f.as(c).catalog
	add("ListPatients", call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"}))
	add("ListStudies", call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"}))
	add("ListStudies by date", call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE,
		StudyDateStart: "20010101", StudyDateEnd: "20181231"}))
	add("ListSeries", call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"}))
	add("ListSeries by modality", call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", Modality: "MR"}))
	add("ListSeries by description", call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", SeriesDescriptionPrefix: "Head"}))
	for _, o := range []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE} {
		add("ListStudies "+o.String(), call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", Order: o}))
	}
	for _, o := range []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION} {
		add("ListSeries "+o.String(), call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", Order: o}))
	}
	for _, o := range []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL} {
		add("ListPatients "+o.String(), call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1", Order: o}))
	}
	for _, s := range r.studies(t, r.f.lab1Reader) {
		add("GetPatient", call(cat.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: s.GetPatientLabel()}))
		add("GetStudy", call(cat.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetLabel()}))
		add("ListStudies in visit order", call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", PatientLabel: s.GetPatientLabel(),
			Order: v1.CatalogOrder_CATALOG_ORDER_VISIT}))
	}
	series := mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(r.f.as(r.f.lab1Reader).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries()
	for _, s := range series {
		add("GetSeries", call(cat.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", Id: s.GetId()}))
	}
	for _, lv := range []v1.SearchLevel{v1.SearchLevel_SEARCH_LEVEL_PATIENT, v1.SearchLevel_SEARCH_LEVEL_STUDY,
		v1.SearchLevel_SEARCH_LEVEL_SERIES, v1.SearchLevel_SEARCH_LEVEL_INSTANCE} {
		name := "Search " + lv.String()
		add(name, r.search(c, &v1.SearchRequest{Level: lv, Count: true}))
		add(name+" by modality", r.search(c, &v1.SearchRequest{Level: lv, Query: `Modality == "MR"`, Count: true}))
		add(name+" facet", r.search(c, &v1.SearchRequest{Level: lv, Facet: "Modality"}))
		add(name+" facet of one", r.search(c, &v1.SearchRequest{Level: lv, Facet: "SeriesNumber", Query: `series.label == "` + series[0].GetLabel() + `"`}))
		for _, q := range []string{`PatientName prefix "Quo"`, `PatientID == "MRN-5800417"`, `StudyDescription contains "Quorvanth"`,
			`study.study_uid == "1.2.826.0.1.3680043.8.498.77.1"`, `AccessionNumber like "ACX%"`, `OperatorsName present`} {
			add(name+" "+q, r.search(c, &v1.SearchRequest{Level: lv, Query: q}))
		}
		add(name+" order", r.search(c, &v1.SearchRequest{Level: lv, Order: []*v1.SearchOrder{{Field: "PatientName"}}}))
		add(name+" facet name", r.search(c, &v1.SearchRequest{Level: lv, Facet: "PatientName"}))
	}
	cols := url.QueryEscape("patient.label,study.label,PatientName,PatientID,AccessionNumber,StudyID,StudyDescription,SeriesDescription,ProtocolName," +
		"OperatorsName,StationName,PatientAge,PatientSex,StudyTime,AcquisitionDate,AcquisitionDateTime,study.date,Modality,SeriesNumber")
	for _, lv := range []string{"patient", "study", "series", "instance"} {
		for _, format := range []string{"csv", "jsonl"} {
			a := r.exp.export(t, c, "level="+lv+"&format="+format+"&fields="+cols)
			out = append(out, answer{"export " + lv + " " + format, fmt.Sprint(a.status) + " " + fmt.Sprint(a.header) + " " + string(a.body)})
		}
		a := r.exp.export(t, c, "level="+lv+"&q="+url.QueryEscape(`PatientName prefix "Quo"`))
		out = append(out, answer{"export refused " + lv, fmt.Sprint(a.status) + " " + fmt.Sprint(a.header) + " " + string(a.body)})
	}
	for _, rest := range []string{"studies", "series", "instances", "studies?PatientName=Quo*", "studies?PatientID=MRN-5800417",
		"series?includefield=all", "instances?includefield=all"} {
		a := r.web.get(t, "GET", "/tenants/lab1/dicom-web/"+rest, c, "Accept", "application/dicom+json")
		out = append(out, answer{"QIDO " + rest, fmt.Sprint(a.status) + " " + fmt.Sprint(a.header) + " " + string(a.body)})
	}
	return out
}

// TestMaskAnswersHoldNoIdentifyingValue guards the mask for every set of
// boxes a tenant may tick: no answer a masked key is given (catalog lists
// and gets, searches of each level with counts and facets, the errors of
// searches it refuses, exports in CSV and JSON Lines, QIDO-RS, and its own
// send jobs to a sender the tenant lists for it and what it reads of them) holds a
// name, an identifier, a birth date, an address, an institution's or a
// physician's name, free text or a UID of a patient archived as received;
// a date, an age or a station's name only when the box that keeps it is
// ticked, and a date the modified-dates box moves never as it was received.
// The times the archive kept of a row (archived, changed) are dates: shown
// with full-dates, moved with modified-dates, withheld otherwise, and a
// study's place among its patient's visits is withheld with no date box.
// What the boxes keep is shown: the modality always, the dates, the age and
// the station's name with their box.
func TestMaskAnswersHoldNoIdentifyingValue(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "")
	trueDates := map[string]bool{}
	for _, d := range r.dates {
		trueDates[d] = true
	}
	// A moved date that could be another patient's true one would read as a
	// leak in some runs, by the key's random shift.
	for d := range trueDates {
		earliest, err := engine.ShiftDate(d, profile.DefaultDateShiftDays)
		if err != nil {
			t.Fatal(err)
		}
		for o := range trueDates {
			if o >= earliest && o < d {
				t.Fatalf("the date %s moved by the mask can be another patient's, %s", d, o)
			}
		}
	}
	for _, keep := range []string{"", "descriptors", "full-dates", "modified-dates", "patient-characteristics", "device-identity",
		"descriptors,full-dates,patient-characteristics,device-identity", "descriptors,modified-dates,patient-characteristics,device-identity"} {
		t.Run("keep="+keep, func(t *testing.T) {
			r.set(t, "on", keep)
			boxes := strings.Split(keep, ",")
			has := func(b string) bool { return slices.Contains(boxes, b) }
			secrets := slices.Clone(testkit.IdentifiedSecrets)
			if !has("full-dates") {
				for d := range trueDates {
					secrets = append(secrets, d)
				}
			}
			if !has("full-dates") && !has("modified-dates") {
				secrets = append(secrets, testkit.IdentifiedTime)
			}
			if !has("patient-characteristics") {
				secrets = append(secrets, testkit.IdentifiedAge)
			}
			if !has("device-identity") {
				secrets = append(secrets, testkit.IdentifiedStation)
			}
			if !has("full-dates") {
				secrets = append(secrets, r.times...)
			}
			all := ""
			for _, a := range append(r.answers(t, r.masked), r.jobAnswers(t)...) {
				for _, s := range secrets {
					if strings.Contains(a.text, s) {
						t.Errorf("%s holds %q", a.from, s)
					}
				}
				all += a.text
			}
			shown := map[bool][]string{true: {`modality:"MR"`}}
			shown[has("patient-characteristics")] = append(shown[has("patient-characteristics")], testkit.IdentifiedAge)
			shown[has("device-identity")] = append(shown[has("device-identity")], testkit.IdentifiedStation)
			shown[has("full-dates") || has("modified-dates")] = append(shown[has("full-dates") || has("modified-dates")], testkit.IdentifiedTime)
			for d := range trueDates {
				shown[has("full-dates")] = append(shown[has("full-dates")], d)
			}
			shown[has("full-dates")] = append(shown[has("full-dates")], r.times[0])
			for _, s := range shown[true] {
				if !strings.Contains(all, s) {
					t.Errorf("no answer shows %q, which the boxes keep", s)
				}
			}
			for _, s := range r.studies(t, r.masked) {
				got, want := s.GetStudyDate(), r.dates[s.GetPatientLabel()]
				switch {
				case has("full-dates") && got != want:
					t.Errorf("full dates: %s's date is %q, want %q", s.GetPatientLabel(), got, want)
				case has("modified-dates") && (got == "" || got == want):
					t.Errorf("modified dates: %s's date is %q, received %q", s.GetPatientLabel(), got, want)
				case !has("full-dates") && !has("modified-dates") && got != "":
					t.Errorf("no date box: %s's date is %q", s.GetPatientLabel(), got)
				}
				if !s.GetValuesWithheld() || s.GetStudyInstanceUid() != "" || !slices.Equal(s.GetModalities(), []string{"MR"}) {
					t.Errorf("a masked study: %v", s)
				}
				dated := has("full-dates") || has("modified-dates")
				if (s.GetVisitIndex() != 0) != dated || (s.GetArchiveTime() != nil) != dated || (s.GetUpdateTime() != nil) != dated {
					t.Errorf("a masked study's visit index %d and times %v %v, with a date box %v", s.GetVisitIndex(), s.GetArchiveTime(), s.GetUpdateTime(), dated)
				}
			}
		})
	}
}

// TestMaskRefusesGuessing guards the ways a masked key could guess a value
// the mask withholds: a prefix, an exact value, a pattern, a presence test,
// an order and a facet on a withheld field are each refused as permission
// denied, the message naming the field, why, and the command a key that is
// not masked runs, and the refusal audited as such; with modified-dates a
// condition on a date is refused too; a count or a facet value of fewer
// than 5 patients is answered as fewer than 5, one of 5 or more as is.
func TestMaskRefusesGuessing(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "")
	for _, c := range []struct {
		field string
		req   *v1.SearchRequest
	}{
		{"PatientName", &v1.SearchRequest{Query: `PatientName prefix "Quo"`}},
		{"PatientID", &v1.SearchRequest{Query: `PatientID == "MRN-5800417"`}},
		{"AccessionNumber", &v1.SearchRequest{Query: `AccessionNumber like "ACX%"`}},
		{"OperatorsName", &v1.SearchRequest{Query: `OperatorsName present`}},
		{"study.date", &v1.SearchRequest{Query: `study.date >= 2023-01-01`, Level: v1.SearchLevel_SEARCH_LEVEL_STUDY}},
		{"PatientAge", &v1.SearchRequest{Query: `has series (PatientAge == "047Y")`, Level: v1.SearchLevel_SEARCH_LEVEL_PATIENT}},
		{"PatientID", &v1.SearchRequest{Order: []*v1.SearchOrder{{Field: "PatientID", Descending: true}}}},
		{"StudyDescription", &v1.SearchRequest{Facet: "StudyDescription"}},
		{"study.study_uid", &v1.SearchRequest{Query: `study.study_uid == "1.2.826.0.1.3680043.8.498.77.1"`, Level: v1.SearchLevel_SEARCH_LEVEL_STUDY}},
		{"Manufacturer", &v1.SearchRequest{Query: `Manufacturer == "GE"`}},
		{"series.created", &v1.SearchRequest{Order: []*v1.SearchOrder{{Field: "series.created"}}}},
		{"study.created", &v1.SearchRequest{Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, Order: []*v1.SearchOrder{{Field: "study.created", Descending: true}}}},
	} {
		o := r.search(r.masked, c.req)
		if o.code() != connect.CodePermissionDenied || !strings.Contains(o.message(), c.field) ||
			!strings.Contains(o.message(), "nopacs search lab1") || !strings.Contains(o.message(), "withholds") {
			t.Errorf("%v: %v, want permission denied naming %s and the command", c.req, o.err, c.field)
			continue
		}
		r.f.checkAudit(t, c.field, o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeRefused,
			details: map[string]string{access.DetailMask: access.MaskHiddenField, access.DetailMaskField: c.field, access.DetailMasked: "true"}})
		if o := r.search(r.f.lab1Reader, c.req); o.err != nil {
			t.Errorf("a plain reader's %v: %v", c.req, o.err)
		}
	}
	r.set(t, "on", "modified-dates")
	if o := r.search(r.masked, &v1.SearchRequest{Query: `study.date >= 2023-01-01`, Level: v1.SearchLevel_SEARCH_LEVEL_STUDY}); o.code() != connect.CodePermissionDenied || !strings.Contains(o.message(), "shift") {
		t.Errorf("a date under modified-dates: %v", o.err)
	}
	if o := r.search(r.masked, &v1.SearchRequest{Order: []*v1.SearchOrder{{Field: "AcquisitionDate"}}}); o.code() != connect.CodePermissionDenied {
		t.Errorf("an order by a moved date: %v", o.err)
	}
	if o := r.search(r.masked, &v1.SearchRequest{Order: []*v1.SearchOrder{{Field: "series.created"}}}); o.code() != connect.CodePermissionDenied {
		t.Errorf("an order by a moved archive time: %v", o.err)
	}
	if o := call(r.f.as(r.masked).catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", StartTime: timestamppb.New(time.Unix(0, 0))}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a list by a range of moved archive times: %v", o.err)
	}
	if o := r.search(r.masked, &v1.SearchRequest{Facet: "study.date", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a facet of a moved date: %v", o.err)
	}

	one := r.studies(t, r.f.lab1Reader)[0].GetPatientLabel()
	got := mustCall[*v1.SearchResponse](t, "Search", r.search(r.masked, &v1.SearchRequest{Query: `has patient (patient.label == "` + one + `")`, Count: true, Facet: "Modality"}))
	if got.TotalCount != nil || got.GetTotalFewerThan() != 5 {
		t.Errorf("the count of one patient: %v fewer than %d, want fewer than 5", got.TotalCount, got.GetTotalFewerThan())
	}
	if len(got.GetFacet()) != 1 || got.GetFacet()[0].GetCount() != 0 || got.GetFacet()[0].GetFewerThan() != 5 || got.GetFacet()[0].GetValue() != "MR" {
		t.Errorf("the facet of one patient: %v", got.GetFacet())
	}
	got = mustCall[*v1.SearchResponse](t, "Search", r.search(r.masked, &v1.SearchRequest{Query: `Modality == "MR"`, Count: true, Facet: "SeriesNumber"}))
	if got.GetTotalCount() != 6 || got.GetTotalFewerThan() != 0 {
		t.Errorf("the count of six patients: %v fewer than %d, want 6", got.TotalCount, got.GetTotalFewerThan())
	}
	if len(got.GetFacet()) != 1 || got.GetFacet()[0].GetCount() != 6 || got.GetFacet()[0].GetFewerThan() != 0 {
		t.Errorf("the facet of six patients: %v", got.GetFacet())
	}
	plain := mustCall[*v1.SearchResponse](t, "Search", r.search(r.f.lab1Reader, &v1.SearchRequest{Query: `has patient (patient.label == "` + one + `")`, Count: true}))
	if plain.GetTotalCount() != 1 || plain.GetTotalFewerThan() != 0 {
		t.Errorf("a plain reader's count: %v", plain)
	}
}

// TestMaskKeptFieldsAreSearchable guards what the boxes keep as searchable:
// with full-dates a range of study dates and of acquisition dates, with
// patient-characteristics the sex and the age, with device-identity the
// station's name; each masked search finds the same rows a plain reader's
// finds, and is audited as a masked search.
func TestMaskKeptFieldsAreSearchable(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "full-dates,patient-characteristics,device-identity")
	labels := func(res *v1.SearchResponse) []string {
		var out []string
		for _, s := range res.GetStudies() {
			out = append(out, s.GetLabel())
		}
		for _, s := range res.GetSeries() {
			out = append(out, s.GetLabel())
		}
		slices.Sort(out)
		return out
	}
	for _, c := range []*v1.SearchRequest{
		{Query: `study.date between 2001-01-01 and 2005-12-31`, Level: v1.SearchLevel_SEARCH_LEVEL_STUDY},
		{Query: `AcquisitionDate >= 2007-01-01`},
		{Query: `PatientSex == "F" and PatientAge == "047Y"`},
		{Query: `StationName == "` + testkit.IdentifiedStation + `"`, Order: []*v1.SearchOrder{{Field: "AcquisitionDate", Descending: true}}},
	} {
		o := r.search(r.masked, c)
		got := mustCall[*v1.SearchResponse](t, c.GetQuery(), o)
		want := labels(mustCall[*v1.SearchResponse](t, c.GetQuery(), r.search(r.f.lab1Reader, c)))
		if len(want) == 0 || !slices.Equal(labels(got), want) {
			t.Errorf("%s: masked %v, plain %v", c.GetQuery(), labels(got), want)
		}
		r.f.checkAudit(t, c.GetQuery(), o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone,
			details: map[string]string{access.DetailMask: access.MaskSearch}})
	}
}

// TestMaskShiftIsTheKeys guards the modified-dates box: each masked key is
// shown every patient's date moved by a shift of its own, the same on every
// read, never the date received, and two keys are not shown the same dates.
func TestMaskShiftIsTheKeys(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "modified-dates")
	other, _ := r.f.maskedKey(r.f.onTenant("lab1", master.RoleReader))
	read := func(c caller) map[string]string {
		out := map[string]string{}
		for _, s := range r.studies(t, c) {
			out[s.GetPatientLabel()] = s.GetStudyDate()
		}
		return out
	}
	first, again, second := read(r.masked), read(r.masked), read(other)
	same := 0
	for p, d := range r.dates {
		if first[p] == "" || first[p] == d || second[p] == "" || second[p] == d {
			t.Errorf("%s: dates %q and %q, received %q", p, first[p], second[p], d)
		}
		if first[p] != again[p] {
			t.Errorf("%s: one key read %q, then %q", p, first[p], again[p])
		}
		if first[p] == second[p] {
			same++
		}
	}
	if same == len(r.dates) {
		t.Errorf("two keys were shown the same dates: %v", first)
	}
}

// TestMaskNoticeOnEveryMaskedAnswer guards the notice: every answer of the
// catalog and of the search to a masked key under the mask carries it,
// naming what changed; an export carries it in its header and QIDO-RS in a
// Warning; a plain reader's answers, and a masked key's with the mask off,
// carry none.
func TestMaskNoticeOnEveryMaskedAnswer(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "full-dates")
	type noticed interface{ GetMaskNotice() *v1.MaskNotice }
	reads := func(c caller) map[string]outcome {
		cat := r.f.as(c).catalog
		s := r.studies(t, r.f.lab1Reader)[0]
		return map[string]outcome{
			"ListPatients": call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"}),
			"GetPatient":   call(cat.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: s.GetPatientLabel()}),
			"ListStudies":  call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"}),
			"GetStudy":     call(cat.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", Id: s.GetId()}),
			"ListSeries":   call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"}),
			"GetSeries":    call(cat.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetLabel(), SeriesLabel: "1"}),
			"Search":       r.search(c, &v1.SearchRequest{Count: true}),
		}
	}
	check := func(who string, c caller, want bool) {
		for name, o := range reads(c) {
			if name == "GetSeries" && o.code() == connect.CodeNotFound {
				continue
			}
			res, ok := o.res.(noticed)
			if o.err != nil || !ok {
				t.Errorf("%s %s: %v", who, name, o.err)
				continue
			}
			n := res.GetMaskNotice()
			if (n != nil) != want {
				t.Errorf("%s %s: notice %v, want one %v", who, name, n, want)
			}
			if want && (len(n.GetChanges()) == 0 || !slices.Equal(n.GetKept(), []string{"full-dates"}) || !strings.Contains(n.GetText(), "not masked")) {
				t.Errorf("%s %s: notice %v", who, name, n)
			}
		}
		e := r.exp.export(t, c, "level=study")
		if (e.header.Get(api.ExportMaskHeader) != "") != want {
			t.Errorf("%s export: header %q", who, e.header.Get(api.ExportMaskHeader))
		}
		q := r.web.get(t, "GET", "/tenants/lab1/dicom-web/studies", c, "Accept", "application/dicom+json")
		if strings.Contains(strings.Join(q.header.Values("Warning"), " "), "masked") != want {
			t.Errorf("%s QIDO: warnings %q", who, q.header.Values("Warning"))
		}
	}
	check("masked", r.masked, true)
	check("plain", r.f.lab1Reader, false)
	r.set(t, "off", "")
	check("masked, mask off", r.masked, false)
}

// TestMaskExactLookup guards mask.exact-lookup: when the tenant allows it,
// a masked key may look one patient up by its whole identifier alone,
// answered with labels only and audited as such; a folded, partial or
// combined lookup is still refused, and with the setting off the exact one
// is refused too.
func TestMaskExactLookup(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "full-dates")
	lookup := &v1.SearchRequest{Query: `PatientID == "MRN-5800417"`}
	if o := r.search(r.masked, lookup); o.code() != connect.CodePermissionDenied {
		t.Errorf("an exact lookup with the setting off: %v", o.err)
	}
	r.f.setSetting(tenantScope("lab1"), settings.MaskExactLookup, "true")
	o := r.search(r.masked, lookup)
	got := mustCall[*v1.SearchResponse](t, "lookup", o)
	if len(got.GetSeries()) != 1 {
		t.Fatalf("the lookup found %d series, want 1", len(got.GetSeries()))
	}
	// The same lookup through an export answers labels only too.
	e := r.exp.export(t, r.masked, "level=series&format=jsonl&q="+url.QueryEscape(`PatientID == "MRN-5800417"`)+
		"&fields="+url.QueryEscape("series.label,Modality,SeriesNumber,study.date"))
	if e.status != 200 || !strings.Contains(string(e.body), got.GetSeries()[0].GetLabel()) {
		t.Errorf("an exact lookup through an export: %d %s", e.status, e.body)
	}
	for _, v := range []string{`"MR"`, `"3"`, r.files[0].StudyDate, r.times[1]} {
		if strings.Contains(string(e.body), v) {
			t.Errorf("an exact lookup through an export holds %s: %s", v, e.body)
		}
	}
	s := got.GetSeries()[0]
	if s.GetLabel() == "" || s.GetModality() != "" || s.SeriesNumber != nil || s.GetSeriesInstanceUid() != "" || !s.GetValuesWithheld() {
		t.Errorf("the lookup's row holds more than labels: %v", s)
	}
	r.f.checkAudit(t, "lookup", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone,
		details: map[string]string{access.DetailMask: access.MaskExactLookup}})
	none := mustCall[*v1.SearchResponse](t, "lookup", r.search(r.masked, &v1.SearchRequest{Query: `PatientID == "MRN-0000000"`}))
	if len(none.GetSeries()) != 0 {
		t.Errorf("a lookup of no patient: %v", none)
	}
	for _, q := range []*v1.SearchRequest{
		{Query: `PatientID = "mrn-5800417"`},
		{Query: `PatientID prefix "MRN-58"`},
		{Query: `PatientID == "MRN-5800417" and Modality == "MR"`},
		{Query: `PatientID == "MRN-5800417"`, Count: true},
		{Query: `PatientID == "MRN-5800417"`, Facet: "Modality"},
	} {
		if o := r.search(r.masked, q); o.code() != connect.CodePermissionDenied {
			t.Errorf("%v: %v, want refused", q, o.err)
		}
	}
}

// TestMaskBoundsSearches guards mask.searches-per-hour: a masked key's
// searches with a condition past the bound are refused as resource
// exhausted, naming the setting; a search with no condition is not
// counted, and a plain reader is not bounded.
func TestMaskBoundsSearches(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "")
	r.f.setSetting(tenantScope("lab1"), settings.MaskSearchesPerHour, "2")
	q := &v1.SearchRequest{Query: `Modality == "MR"`}
	for i := range 2 {
		if o := r.search(r.masked, q); o.err != nil {
			t.Fatalf("search %d: %v", i+1, o.err)
		}
	}
	if o := r.search(r.masked, q); o.code() != connect.CodeResourceExhausted || !strings.Contains(o.message(), "mask.searches-per-hour") {
		t.Errorf("the third search: %v", o.err)
	}
	if o := r.search(r.masked, &v1.SearchRequest{}); o.err != nil {
		t.Errorf("a search with no condition: %v", o.err)
	}
	for range 3 {
		if o := r.search(r.f.lab1Reader, q); o.err != nil {
			t.Errorf("a plain reader: %v", o.err)
		}
	}
}

// TestMaskBoxesAreTheProfiles guards the setting's boxes against the
// engine's: each box a tenant may tick is an option of PS3.15 Table E.1-1
// the engine reads, in the same order.
func TestMaskBoxesAreTheProfiles(t *testing.T) {
	t.Parallel()
	var names []string
	for _, b := range profile.MaskBoxes() {
		names = append(names, string(b))
	}
	if !slices.Equal(names, settings.MaskBoxes) {
		t.Errorf("settings boxes %v, profile boxes %v", settings.MaskBoxes, names)
	}
}

// TestMaskCatalogOrdersFollowOnlyShownValues guards the order of the
// catalog's lists under the mask: a list sorted by a value the mask
// withholds (a study date, a series description, a patient's visit order
// with no date box) lists the rows archived as received in label order,
// every one of them, never in the order of their true values; one sorted by
// a value it shows (the study date with full-dates, the visit order with
// modified-dates, which a shift of one patient keeps) is the plain order.
// A facet's values whose counts are blurred follow the others in order of
// value, not of count.
func TestMaskCatalogOrdersFollowOnlyShownValues(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "")
	plainStudies := r.studies(t, r.f.lab1Reader)
	// The patient whose label sorts last is given three more studies, so a
	// visit order differs from label order, and a facet of modalities holds
	// two values of one patient each whose counts sort them apart from
	// their names: PT on two series, CT on one.
	last := plainStudies[0].GetPatientLabel()
	for _, s := range plainStudies {
		last = max(last, s.GetPatientLabel())
	}
	var i int
	for n, x := range r.files {
		for _, s := range plainStudies {
			if s.GetPatientLabel() == last && s.GetStudyDate() == x.StudyDate {
				i = n
			}
		}
	}
	a := startArchive(t, r.f, nil, false)
	dir := filepath.Join("..", "receive", "testdata")
	a.send(t, "scanner1", testkit.IdentifiedVisit(t, dir, i, 2, "20200315", "PT").Bytes,
		testkit.IdentifiedVisit(t, dir, i, 3, "20250910", "PT").Bytes, testkit.IdentifiedVisit(t, dir, i, 4, "20210101", "CT").Bytes)

	ids := func(c caller, req *v1.ListStudiesRequest) (out []string) {
		req.Tenant = "lab1"
		for _, s := range mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(r.f.as(c).catalog.ListStudies, req)).GetStudies() {
			out = append(out, s.GetLabel())
		}
		return out
	}
	series := func(c caller, req *v1.ListSeriesRequest) (out []string) {
		req.Tenant = "lab1"
		for _, s := range mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(r.f.as(c).catalog.ListSeries, req)).GetSeries() {
			out = append(out, s.GetPatientLabel()+"/"+s.GetStudyLabel()+"/"+s.GetLabel())
		}
		return out
	}
	byLabel := func(in []string) []string {
		out := slices.Clone(in)
		slices.Sort(out)
		return out
	}
	studyLabels := func(req *v1.ListStudiesRequest) []string {
		req.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL
		return ids(r.f.lab1Reader, req)
	}
	visit := &v1.ListStudiesRequest{PatientLabel: last, Order: v1.CatalogOrder_CATALOG_ORDER_VISIT}
	byDate := &v1.ListStudiesRequest{Order: v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE}
	byDescription := &v1.ListSeriesRequest{Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION}
	plainVisit, plainDate, plainDescription := ids(r.f.lab1Reader, visit), ids(r.f.lab1Reader, byDate), series(r.f.lab1Reader, byDescription)
	labelsOfPatient, labelsAll := studyLabels(&v1.ListStudiesRequest{PatientLabel: last}), studyLabels(&v1.ListStudiesRequest{})
	if len(plainVisit) != 4 || slices.Equal(plainVisit, labelsOfPatient) || slices.Equal(plainDescription, byLabel(plainDescription)) {
		t.Fatalf("the orders do not tell the true values from labels: visit %v, labels %v, descriptions %v", plainVisit, labelsOfPatient, plainDescription)
	}
	for _, c := range []struct {
		keep                     string
		visit, date, description []string
	}{
		{"", labelsOfPatient, labelsAll, byLabel(plainDescription)},
		{"modified-dates", plainVisit, labelsAll, byLabel(plainDescription)},
		{"full-dates", plainVisit, plainDate, byLabel(plainDescription)},
		{"descriptors", labelsOfPatient, labelsAll, byLabel(plainDescription)},
	} {
		r.set(t, "on", c.keep)
		if got := ids(r.masked, visit); !slices.Equal(got, c.visit) {
			t.Errorf("keep %q, visit order: %v, want %v (true order %v)", c.keep, got, c.visit, plainVisit)
		}
		if got := ids(r.masked, byDate); !slices.Equal(got, c.date) {
			t.Errorf("keep %q, study date order: %v, want %v (true order %v)", c.keep, got, c.date, plainDate)
		}
		if got := series(r.masked, byDescription); !slices.Equal(got, c.description) {
			t.Errorf("keep %q, description order: %v, want %v (true order %v)", c.keep, got, c.description, plainDescription)
		}
	}

	r.set(t, "on", "")
	facet := func(c caller) (out []string) {
		res := mustCall[*v1.SearchResponse](t, "Search", r.search(c, &v1.SearchRequest{Facet: "Modality"}))
		for _, f := range res.GetFacet() {
			out = append(out, f.GetValue())
		}
		return out
	}
	plainFacet, maskedFacet := facet(r.f.lab1Reader), facet(r.masked)
	if !slices.Equal(plainFacet, []string{"MR", "PT", "CT"}) || !slices.Equal(maskedFacet, []string{"MR", "CT", "PT"}) {
		t.Errorf("a blurred facet is in the order %v, want by value; plain %v", maskedFacet, plainFacet)
	}
}
