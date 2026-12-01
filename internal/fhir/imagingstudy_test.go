package fhir

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// testStudy is a study of two series, one of them without a number or a
// modality and with no instance listed.
func testStudy() Study {
	return Study{Tenant: "lab", SubjectLabel: "sub-01", SessionLabel: "ses-01", UID: "2.25.1", StudyDate: "20240102",
		Series: []Series{
			{UID: "2.25.1.1", Number: 3, HasNumber: true, Modality: "MR", Description: "t1 mprage", Instances: 2, Listed: []Instance{
				{UID: "2.25.1.1.1", SOPClass: "1.2.840.10008.5.1.4.1.1.4", Number: 1, HasNumber: true},
				{UID: "2.25.1.1.2", SOPClass: "1.2.840.10008.5.1.4.1.1.4", Number: 1 << 31, HasNumber: true}}},
			{UID: "2.25.1.2", Number: -1, HasNumber: true, Instances: 5},
			{UID: "2.25.1.3", Modality: "MR", Instances: 1},
		}}
}

// TestImagingStudyIsFHIR guards the resource's form, compared whole: the
// Study Instance UID as the official identifier in urn:dicom:uid, the
// session's label as a secondary one, status available, each modality
// once in DICOM's code system (OT for a series of none, since
// series.modality is required), the subject as a logical reference to a
// Patient by the subject's label, started as a FHIR date, the totals, each
// series with what it has (a negative number left out), and each instance
// with its SOP class as a URI (a number past unsignedInt left out).
func TestImagingStudyIsFHIR(t *testing.T) {
	b, err := ImagingStudy(testStudy(), true)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"resourceType":"ImagingStudy",` +
		`"identifier":[{"use":"official","system":"urn:dicom:uid","value":"urn:oid:2.25.1"},` +
		`{"use":"secondary","system":"urn:nopacs:lab:session","value":"sub-01/ses-01"}],` +
		`"status":"available",` +
		`"modality":[{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"MR"},{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"OT"}],` +
		`"subject":{"type":"Patient","identifier":{"system":"urn:nopacs:lab:subject","value":"sub-01"}},` +
		`"started":"2024-01-02","numberOfSeries":3,"numberOfInstances":8,` +
		`"series":[{"uid":"2.25.1.1","number":3,"modality":{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"MR"},` +
		`"description":"t1 mprage","numberOfInstances":2,"instance":[` +
		`{"uid":"2.25.1.1.1","sopClass":{"system":"urn:ietf:rfc:3986","code":"urn:oid:1.2.840.10008.5.1.4.1.1.4"},"number":1},` +
		`{"uid":"2.25.1.1.2","sopClass":{"system":"urn:ietf:rfc:3986","code":"urn:oid:1.2.840.10008.5.1.4.1.1.4"}}]},` +
		`{"uid":"2.25.1.2","modality":{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"OT"},"numberOfInstances":5},` +
		`{"uid":"2.25.1.3","modality":{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"MR"},"numberOfInstances":1}]}`
	if string(b) != want {
		t.Errorf("resource\n%s\nwant\n%s", b, want)
	}
	if !json.Valid(b) {
		t.Error("not JSON")
	}
}

// TestImagingStudyWithoutInstancesOrDate guards the two shorter forms: no
// instance listed when asked, and no started for a study date that is not
// a date that exists (another form, 30 February, year 0, a letter).
func TestImagingStudyWithoutInstancesOrDate(t *testing.T) {
	for _, date := range []string{"2024-01-02", "20230230", "00000101", "2024010a"} {
		s := testStudy()
		s.StudyDate = date
		b, err := ImagingStudy(s, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"instance"`) || strings.Contains(string(b), `"started"`) {
			t.Errorf("study date %q: resource %s", date, b)
		}
		if !strings.Contains(string(b), `"numberOfInstances":8`) {
			t.Errorf("the totals are lost without instances: %s", b)
		}
	}
	for _, bad := range []func(*Study){func(s *Study) { s.Tenant = "" }, func(s *Study) { s.SessionLabel = "" }} {
		s := testStudy()
		bad(&s)
		if _, err := ImagingStudy(s, true); !errors.Is(err, errNoStudy) {
			t.Errorf("a study without its parts: %v", err)
		}
	}
}

// TestBodyLeavesInstancesOutPastTheBound guards fhir.Body: the whole
// resource within the bound; the resource without instances past it; too
// large when even that passes.
func TestBodyLeavesInstancesOutPastTheBound(t *testing.T) {
	whole, _ := ImagingStudy(testStudy(), true)
	short, _ := ImagingStudy(testStudy(), false)
	if b, err := Body(testStudy(), len(whole)); err != nil || string(b) != string(whole) {
		t.Errorf("within the bound: %v", err)
	}
	if b, err := Body(testStudy(), len(whole)-1); err != nil || string(b) != string(short) {
		t.Errorf("past the bound: %s, %v", b, err)
	}
	if _, err := Body(testStudy(), len(short)-1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("past the bound even without instances: %v", err)
	}
}

// TestSessionOf guards the events a study is written for: a settled
// reception's and a completed MPPS's session, never one without labels or
// another event.
func TestSessionOf(t *testing.T) {
	cases := []struct {
		ev   tenant.Event
		ok   bool
		want string
	}{
		{tenant.Event{Payload: &tenant.SessionSettled{SubjectLabel: "a", SessionLabel: "b"}}, true, "a/b"},
		{tenant.Event{Payload: &tenant.SessionCompleted{SubjectLabel: "c", SessionLabel: "d"}}, true, "c/d"},
		{tenant.Event{Payload: &tenant.SessionCompleted{}}, false, "/"},
		{tenant.Event{Payload: &tenant.StorageSpaceChanged{}}, false, "/"},
	}
	for i, c := range cases {
		s, ss, ok := SessionOf(c.ev)
		if ok != c.ok || (ok && s+"/"+ss != c.want) {
			t.Errorf("case %d: %q %q %v", i, s, ss, ok)
		}
	}
	if StudyCondition("1.2.3") != "urn:dicom:uid|urn:oid:1.2.3" {
		t.Error(StudyCondition("1.2.3"))
	}
}

// TestStudyWithoutItsUID guards a study whose Study Instance UID was left
// out (a session archived as received): no DICOM identifier, the session's
// label as its only one and the only condition of an update, and the scans
// left out counted in the totals; with its UID, the conditions are the UID
// and the tenant's session label, so one tenant's update never takes
// another tenant's resource of the same UID.
func TestStudyWithoutItsUID(t *testing.T) {
	s := testStudy()
	s.UID, s.SeriesLeftOut, s.InstancesLeftOut = "", 2, 40
	b, err := ImagingStudy(s, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "urn:dicom:uid") || !strings.Contains(string(b), `"numberOfSeries":5,"numberOfInstances":48`) {
		t.Errorf("resource %s", b)
	}
	if got := Conditions(s); len(got) != 1 || got[0] != "urn:nopacs:lab:session|sub-01/ses-01" {
		t.Errorf("conditions without a UID: %v", got)
	}
	if got := Conditions(testStudy()); len(got) != 2 || got[0] != "urn:dicom:uid|urn:oid:2.25.1" || got[1] != "urn:nopacs:lab:session|sub-01/ses-01" {
		t.Errorf("conditions: %v", got)
	}
}
