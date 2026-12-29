// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
)

// tagOfKeyword returns the tag of a PS3.6 keyword.
func tagOfKeyword(t *testing.T, keyword string) tag.Tag {
	t.Helper()
	got := tag.GlobalDictionary().GetByKeyword(keyword)
	if got == 0 {
		t.Fatalf("no attribute %s", keyword)
	}
	return got
}

// catalogRows returns every series and study of lab1 as c is answered them
// by each way the catalog answers a row: its Get, its list and, for a study,
// the batched get.
func catalogRows(t *testing.T, f *placeFixture, c caller) (series []*v1.Series, studies []*v1.Study) {
	t.Helper()
	cat := f.as(c).catalog
	listed := mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(cat.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries()
	for _, s := range listed {
		series = append(series, s, mustCall[*v1.GetSeriesResponse](t, "GetSeries", call(cat.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", Id: s.GetId()})).GetSeries())
	}
	var ids []string
	for _, s := range mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies() {
		ids = append(ids, s.GetId())
		studies = append(studies, s, mustCall[*v1.GetStudyResponse](t, "GetStudy", call(cat.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", Id: s.GetId()})).GetStudy())
	}
	studies = append(studies, mustCall[*v1.BatchGetStudiesResponse](t, "BatchGetStudies",
		call(cat.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: ids})).GetStudies()...)
	if len(series) == 0 || len(studies) == 0 {
		t.Fatal("the tenant lists no series or study")
	}
	return series, studies
}

// TestCatalogAnswersTheFilesAttributes guards the attributes a series' row
// answers from its search row, against what the public test file holds (read
// with pydicom): Manufacturer, Image Type in its order, and the acquisition
// numbers, absent, not zero, for one the file does not hold.
func TestCatalogAnswersTheFilesAttributes(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "MR_small.dcm")})
	a.settle(t)
	series, studies := catalogRows(t, f, f.lab1Reader)
	for _, s := range series {
		if s.GetManufacturer() != "TOSHIBA_MEC" || !slices.Equal(s.GetImageType(), []string{"DERIVED", "SECONDARY", "OTHER"}) ||
			s.SliceThickness == nil || s.GetSliceThickness() != 0.8 || s.GetRepetitionTime() != 4000 || s.GetEchoTime() != 240 ||
			s.MagneticFieldStrength != nil || s.GetProtocolName() != "" || s.GetBodyPartExamined() != "" {
			t.Errorf("a plain reader's series: %v", s)
		}
	}
	for _, s := range studies {
		if s.GetStudyDescription() != "" {
			t.Errorf("a study whose file holds no description answers %q", s.GetStudyDescription())
		}
	}
}

// TestMaskedKeyReadsNoNewFileValue guards the attributes a study and a
// series answer from the search tables: with the tenant's mask off a masked
// key is answered none of them for rows archived as received; with it on,
// with no option and with every option ticked, only those the mask keeps,
// and never the protocol name or the descriptions, which hold the patient's
// name. A plain reader is answered them all.
func TestMaskedKeyReadsNoNewFileValue(t *testing.T) {
	t.Parallel()
	r := newMaskRig(t, "")
	plainSeries, plainStudies := catalogRows(t, r.f, r.f.lab1Reader)
	for _, s := range plainSeries {
		if s.GetProtocolName() != "Quorvanth protocol" || s.GetManufacturer() != "GE" {
			t.Fatalf("a plain reader's series lacks the values the test hides: %v", s)
		}
	}
	for _, s := range plainStudies {
		if s.GetStudyDescription() != "Follow-up of Quorvanth" {
			t.Fatalf("a plain reader's study lacks the description the test hides: %v", s)
		}
	}
	for _, c := range []struct{ mask, keep string }{
		{"off", ""}, {"on", ""}, {"on", "descriptors,full-dates,patient-characteristics,device-identity"},
	} {
		r.set(t, c.mask, c.keep)
		series, studies := catalogRows(t, r.f, r.masked)
		var boxes []profile.MaskBox
		for _, b := range strings.Split(c.keep, ",") {
			boxes = append(boxes, profile.MaskBox(b))
		}
		shows := func(keyword string) bool {
			return c.mask == "on" && profile.MaskAttribute(uint32(tagOfKeyword(t, keyword)), boxes) == profile.MaskKept
		}
		for _, s := range series {
			what := fmt.Sprintf("mask %s %q: %v", c.mask, c.keep, s)
			if !s.GetValuesWithheld() || s.GetProtocolName() != "" || strings.Contains(fmt.Sprint(s), "Quorvanth") {
				t.Errorf("a masked key's series holds a withheld value: %s", what)
			}
			for keyword, given := range map[string]bool{
				"BodyPartExamined": s.GetBodyPartExamined() != "", "Manufacturer": s.GetManufacturer() != "",
				"ImageType": len(s.GetImageType()) != 0, "MagneticFieldStrength": s.MagneticFieldStrength != nil,
				"SliceThickness": s.SliceThickness != nil, "RepetitionTime": s.RepetitionTime != nil, "EchoTime": s.EchoTime != nil,
			} {
				if given && !shows(keyword) {
					t.Errorf("a masked key is given %s, which the mask does not show: %s", keyword, what)
				}
			}
		}
		for _, s := range studies {
			if !s.GetValuesWithheld() || s.GetStudyDescription() != "" || strings.Contains(fmt.Sprint(s), "Quorvanth") {
				t.Errorf("mask %s %q: a masked key's study holds a withheld value: %v", c.mask, c.keep, s)
			}
		}
	}
}

// TestBatchGetAnswersAsTheSingleGets guards the reads by many ids: the rows
// in the order of the ids, a repeated id once, each as its Get answers it,
// for a plain key and a masked one (whose patients' counts are withheld
// alike), and an id that names no row left out, one of a deleted patient
// among them.
func TestBatchGetAnswersAsTheSingleGets(t *testing.T) {
	t.Parallel()
	f, _, _, _ := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	for who, c := range map[string]caller{"plain": f.lab1Reader, "masked": masked} {
		cat := f.as(c).catalog
		var patients, studies []string
		for _, s := range mustCall[*v1.ListPatientsResponse](t, "ListPatients", call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"})).GetPatients() {
			patients = append(patients, s.GetId())
		}
		for _, s := range mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(cat.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies() {
			studies = append(studies, s.GetId())
		}
		if len(patients) != 2 || len(studies) != 2 {
			t.Fatalf("%s: %d patients and %d studies, want 2 of each", who, len(patients), len(studies))
		}
		gone := "pat_aaaaaaaaaaaaaaaa"
		p := mustCall[*v1.BatchGetPatientsResponse](t, "BatchGetPatients", call(cat.BatchGetPatients,
			&v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: []string{patients[1], gone, patients[0], patients[1]}})).GetPatients()
		if len(p) != 2 || p[0].GetId() != patients[1] || p[1].GetId() != patients[0] {
			t.Fatalf("%s: the patients by id are %v, want %s then %s", who, p, patients[1], patients[0])
		}
		for _, got := range p {
			want := mustCall[*v1.GetPatientResponse](t, "GetPatient", call(cat.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", Id: got.GetId()})).GetPatient()
			if !proto.Equal(got, want) {
				t.Errorf("%s: BatchGetPatients answers %v, GetPatient %v", who, got, want)
			}
		}
		s := mustCall[*v1.BatchGetStudiesResponse](t, "BatchGetStudies", call(cat.BatchGetStudies,
			&v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: []string{studies[1], "stu_aaaaaaaaaaaaaaaa", studies[0], studies[1]}})).GetStudies()
		if len(s) != 2 || s[0].GetId() != studies[1] || s[1].GetId() != studies[0] {
			t.Fatalf("%s: the studies by id are %v, want %s then %s", who, s, studies[1], studies[0])
		}
		for _, got := range s {
			want := mustCall[*v1.GetStudyResponse](t, "GetStudy", call(cat.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", Id: got.GetId()})).GetStudy()
			if !proto.Equal(got, want) {
				t.Errorf("%s: BatchGetStudies answers %v, GetStudy %v", who, got, want)
			}
		}
		if who == "masked" {
			withheld := 0
			for _, got := range p {
				if got.GetCountsWithheld() {
					withheld++
				}
			}
			if withheld != 1 {
				t.Errorf("a masked key is answered %d patients with counts withheld, want the one of the mixed study", withheld)
			}
		}
	}

	c := newCorrectionArchive(t)
	cat := c.as(c.lab1Reader).catalog
	var ids []string
	for _, s := range mustCall[*v1.ListPatientsResponse](t, "ListPatients", call(cat.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"})).GetPatients() {
		ids = append(ids, s.GetId())
	}
	c.deletePatient(t, c.other)
	got := mustCall[*v1.BatchGetPatientsResponse](t, "BatchGetPatients", call(cat.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: ids})).GetPatients()
	if len(got) != len(ids)-1 || got[0].GetLabel() != c.patient {
		t.Errorf("after a delete the patients by id are %v, want %s alone", got, c.patient)
	}
}

// TestBatchGetBoundsAndRole guards what a batched get refuses: more than 100
// ids, a text that is not an id and an id of another level are invalid, a
// key with no grant on the tenant is denied, and 100 ids are answered.
func TestBatchGetBoundsAndRole(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{corpusFile(t, "MR_small.dcm")}).settle(t)
	cat := f.as(f.lab1Reader).catalog
	ids := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = prefix + "aaaaaaaaaaaaaa" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		}
		return out
	}
	mustCall[*v1.BatchGetPatientsResponse](t, "100 patients", call(cat.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: ids("pat_", 100)}))
	mustCall[*v1.BatchGetStudiesResponse](t, "100 studies", call(cat.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: ids("stu_", 100)}))
	for what, bad := range map[string][]string{"101 ids": ids("pat_", 101), "a label": {"pat-1"}, "a study's id": ids("stu_", 1)} {
		if o := call(cat.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: bad}); o.code() != connect.CodeInvalidArgument {
			t.Errorf("BatchGetPatients of %s: %v", what, o.err)
		}
	}
	for what, bad := range map[string][]string{"101 ids": ids("stu_", 101), "a label": {"stu-1"}, "a patient's id": ids("pat_", 1)} {
		if o := call(cat.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: bad}); o.code() != connect.CodeInvalidArgument {
			t.Errorf("BatchGetStudies of %s: %v", what, o.err)
		}
	}
	key, _ := f.key(f.onTenant("lab2", master.RoleReader))
	stranger := f.as(key).catalog
	if o := call(stranger.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: ids("pat_", 1)}); o.code() != connect.CodePermissionDenied {
		t.Errorf("BatchGetPatients with no grant: %v", o.err)
	}
	if o := call(stranger.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: ids("stu_", 1)}); o.code() != connect.CodePermissionDenied {
		t.Errorf("BatchGetStudies with no grant: %v", o.err)
	}
}

// testBatchGetPatients guards who is refused BatchGetPatients: no key, no
// grant, a grant on another tenant and a tenant that does not exist.
func testBatchGetPatients(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "BatchGetPatients", func(c clients, tenant string) outcome {
		return call(c.catalog.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: tenant})
	})
}

// testBatchGetStudies guards who is refused BatchGetStudies, as
// testBatchGetPatients does for patients.
func testBatchGetStudies(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "BatchGetStudies", func(c clients, tenant string) outcome {
		return call(c.catalog.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: tenant})
	})
}

// batchEntries returns the audit entries of a batched get in lab1's log,
// after the writer has written what it holds.
func batchEntries(t *testing.T, f *placeFixture, method string) []*v1.AuditEntry {
	t.Helper()
	f.flush()
	entries := mustCall[*v1.ListAuditEntriesResponse](t, "ListAuditEntries", call(f.as(f.lab1Admin).audit.ListAuditEntries,
		&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")})).GetEntries()
	return slices.DeleteFunc(entries, func(e *v1.AuditEntry) bool {
		return !strings.HasSuffix(e.GetMethod(), "CatalogService/"+method)
	})
}

// TestBatchGetRecordsTheIdsItRead guards the entry of a batched get, which
// has no object: it names each id asked once, in order, and their number; a
// value that is not an id is recorded as "invalid", never as typed; the most
// ids one call takes are all named, over numbered details; and a call past
// that records their number alone.
func TestBatchGetRecordsTheIdsItRead(t *testing.T) {
	t.Parallel()
	f := newCatalogData(t).f
	cat := f.as(f.lab1Reader).catalog
	ids := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s_aaaaaaaaaaaaaa%c%c", prefix, 'a'+i/26, 'a'+i%26)
		}
		return out
	}
	// read returns the ids an entry names, from its one detail or its
	// numbered ones.
	read := func(e *v1.AuditEntry) []string {
		d := e.GetDetails()
		var out []string
		if d["ids"] != "" {
			out = strings.Split(d["ids"], ",")
		}
		for i := 1; d[fmt.Sprintf("ids_%d", i)] != ""; i++ {
			out = append(out, strings.Split(d[fmt.Sprintf("ids_%d", i)], ",")...)
		}
		return out
	}
	check := func(method string, asked []string, count string, want []string) {
		t.Helper()
		entries := batchEntries(t, f, method)
		if len(entries) == 0 {
			t.Fatalf("%s of %d ids: no entry", method, len(asked))
		}
		for _, e := range entries {
			if slices.Equal(read(e), want) && e.GetDetails()["count"] == count && e.GetObject() == "" {
				return
			}
		}
		t.Errorf("%s of %d ids is audited as %v, want count %s and the ids %v", method, len(asked), entries, count, want)
	}
	for method, prefix := range map[string]string{"BatchGetStudies": "stu", "BatchGetPatients": "pat"} {
		send := func(asked []string) {
			if method == "BatchGetStudies" {
				call(cat.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: "lab1", Ids: asked})
				return
			}
			call(cat.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: "lab1", Ids: asked})
		}
		two := ids(prefix, 2)
		asked := []string{two[1], two[0], two[1], "Smith^John"}
		send(asked)
		check(method, asked, "3", []string{two[1], two[0], "invalid"})
		for _, e := range batchEntries(t, f, method) {
			for k, v := range e.GetDetails() {
				if strings.Contains(v, "Smith") {
					t.Errorf("%s records what was typed for an id: %s=%q", method, k, v)
				}
			}
		}
		most := ids(prefix, 100)
		send(most)
		check(method, most, "100", most)
		past := ids(prefix, 101)
		send(past)
		check(method, past, "101", nil)
	}
}
