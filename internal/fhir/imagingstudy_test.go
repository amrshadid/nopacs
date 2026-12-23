// SPDX-License-Identifier: Apache-2.0

package fhir

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testStudy is a study of two series, one of them without a number or a
// modality and with no instance listed.
func testStudy() Study {
	return Study{Tenant: "lab", PatientLabel: "pat-01", StudyLabel: "stu-01", UID: "2.25.1", StudyDate: "20240102",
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
// study's label as a secondary one, status available, each modality
// once in DICOM's code system (OT for a series of none, since
// series.modality is required), the patient as a logical reference to a
// Patient by the patient's label, started as a FHIR date, the totals, each
// series with what it has (a negative number left out), and each instance
// with its SOP class as a URI (a number past unsignedInt left out).
func TestImagingStudyIsFHIR(t *testing.T) {
	b, err := ImagingStudy(testStudy(), true)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"resourceType":"ImagingStudy",` +
		`"identifier":[{"use":"official","system":"urn:dicom:uid","value":"urn:oid:2.25.1"},` +
		`{"use":"secondary","system":"urn:nopacs:lab:study","value":"pat-01/stu-01"}],` +
		`"status":"available",` +
		`"modality":[{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"MR"},{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"OT"}],` +
		`"subject":{"type":"Patient","identifier":{"system":"urn:nopacs:lab:patient","value":"pat-01"}},` +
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
	for _, bad := range []func(*Study){func(s *Study) { s.Tenant = "" }, func(s *Study) { s.StudyLabel = "" }} {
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

// TestRefOf guards the events a study is sent for and the labels it is sent
// at: a completion's study; a correction's study at the labels it has after
// the correction (a relabel's new study label, a move's new patient, the
// old labels after an undo); a published delete as removable; a correction of a whole patient as one that names
// the patient (Patient); never an event
// without labels, one not published or
// undone, or another event; and a study_settled whatever its MPPS says (a
// series that arrives after the completion is mirrored only by it).
func TestRefOf(t *testing.T) {
	changed := func(kind record.Kind, state record.State, study, series, to string) tenant.Event {
		return tenant.Event{Payload: &tenant.CatalogChanged{Kind: kind, State: state, PatientLabel: "p", StudyLabel: study, SeriesLabel: series,
			ToLabel: to, StudyID: "std_1"}}
	}
	settled := func(mpps string) tenant.Event {
		return tenant.Event{Payload: &tenant.StudySettled{PatientLabel: "a", StudyLabel: "b", IngestSummary: tenant.IngestSummary{MPPS: tenant.MPPSSummary{State: mpps}}}}
	}
	cases := []struct {
		name    string
		ev      tenant.Event
		want    string
		ok      bool
		removed bool
	}{
		{"settled", settled("none"), "a/b", true, false},
		{"settled, MPPS in progress", settled("in_progress"), "a/b", true, false},
		{"settled, MPPS completed", settled("completed"), "a/b", true, false},
		{"completed", tenant.Event{Payload: &tenant.StudyCompleted{PatientLabel: "c", StudyLabel: "d"}}, "c/d", true, false},
		{"completed without labels", tenant.Event{Payload: &tenant.StudyCompleted{}}, "", false, false},
		{"another event", tenant.Event{Payload: &tenant.StorageSpaceChanged{}}, "", false, false},
		{"delete", changed(record.KindDelete, record.StateCommitted, "s", "", ""), "p/s", true, true},
		{"delete of a series", changed(record.KindDelete, record.StateCommitted, "s", "x", ""), "p/s", true, true},
		{"delete undone", changed(record.KindDelete, record.StateUndone, "s", "", ""), "p/s", true, false},
		{"study relabel", changed(record.KindRelabel, record.StateCommitted, "s", "", "t"), "p/t", true, false},
		{"study relabel undone", changed(record.KindRelabel, record.StateUndone, "s", "", "t"), "p/s", true, false},
		{"series relabel", changed(record.KindRelabel, record.StateCommitted, "s", "x", "y"), "p/s", true, false},
		{"move", changed(record.KindMove, record.StateCommitted, "s", "", "q"), "q/s", true, false},
		{"move undone", changed(record.KindMove, record.StateUndone, "s", "", "q"), "p/s", true, false},
		{"replace", changed(record.KindReplace, record.StateCommitted, "s", "x", ""), "p/s", true, false},
		{"edit", changed(record.KindEdit, record.StateCommitted, "s", "x", ""), "p/s", true, false},
		{"patient relabel", changed(record.KindRelabel, record.StateCommitted, "", "", "q"), "q/", true, false},
		{"patient relabel undone", changed(record.KindRelabel, record.StateUndone, "", "", "q"), "p/", true, false},
		{"patient merge", changed(record.KindMove, record.StateCommitted, "", "", "q"), "q/", true, false},
		{"patient merge undone", changed(record.KindMove, record.StateUndone, "", "", "q"), "p/", true, false},
		{"patient delete", changed(record.KindDelete, record.StateCommitted, "", "", ""), "p/", true, true},
		{"patient delete undone", changed(record.KindDelete, record.StateUndone, "", "", ""), "p/", true, false},
		{"patient edit", changed(record.KindEdit, record.StateCommitted, "", "", ""), "p/", true, false},
		{"patient replace", changed(record.KindReplace, record.StateCommitted, "", "", ""), "", false, false},
		{"prepared", changed(record.KindDelete, record.StatePrepared, "s", "", ""), "", false, false},
		{"purged", changed(record.KindDelete, record.StatePurged, "s", "", ""), "", false, false},
	}
	for _, c := range cases {
		r, ok := RefOf(c.ev)
		if ok != c.ok || (ok && r.PatientLabel+"/"+r.StudyLabel != c.want) || r.Removable != c.removed || (ok && r.Patient != strings.HasSuffix(c.want, "/")) {
			t.Errorf("%s: %+v %v", c.name, r, ok)
		}
	}
	if r, _ := RefOf(changed(record.KindDelete, record.StateCommitted, "s", "", "")); r.StudyID != "std_1" {
		t.Errorf("the study's id is not carried: %+v", r)
	}
	if StudyUIDCondition("1.2.3") != "urn:dicom:uid|urn:oid:1.2.3" {
		t.Error(StudyUIDCondition("1.2.3"))
	}
}

// TestRemovedIsEnteredInError guards the notification of a study the archive
// no longer holds: status entered-in-error, the study's identifiers, and no
// series or UID.
func TestRemovedIsEnteredInError(t *testing.T) {
	b, err := Removed(Study{Tenant: "lab", PatientLabel: "p", StudyLabel: "s", StudyID: "std_1"})
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Status     string `json:"status"`
		Identifier []struct{ System, Value string }
		Series     []any `json:"series"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if r.Status != "entered-in-error" || len(r.Identifier) != 2 || r.Identifier[0].System != "urn:nopacs:lab:study-id" || len(r.Series) != 0 {
		t.Errorf("resource %s", b)
	}
	if _, err := Removed(Study{Tenant: "lab"}); err == nil {
		t.Error("a study without labels was written")
	}
}

// TestConditionsSurviveARelabel guards the conditional update of a study
// that has its stable id: the condition names the id and the Study Instance
// UID, never the labels, so a relabeled or moved study updates its resource
// instead of making a second one.
func TestConditionsSurviveARelabel(t *testing.T) {
	a := Study{Tenant: "lab", PatientLabel: "p1", StudyLabel: "s1", StudyID: "std_1", UID: "2.25.1"}
	b := a
	b.PatientLabel, b.StudyLabel = "p2", "s2"
	if !slices.Equal(Conditions(a), Conditions(b)) {
		t.Errorf("a relabel changed the conditions: %v, %v", Conditions(a), Conditions(b))
	}
	for _, c := range Conditions(a) {
		if strings.Contains(c, "p1") || strings.Contains(c, "s1") {
			t.Errorf("condition %q names a label", c)
		}
	}
}

// TestStudyWithoutItsUID guards a study whose Study Instance UID was left
// out (a study archived as received): no DICOM identifier, the study's
// label as its only one and the only condition of an update, and the series
// left out counted in the totals; with its UID, the conditions are the UID
// and the tenant's study label, so one tenant's update never takes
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
	if got := Conditions(s); len(got) != 1 || got[0] != "urn:nopacs:lab:study|pat-01/stu-01" {
		t.Errorf("conditions without a UID: %v", got)
	}
	if got := Conditions(testStudy()); len(got) != 2 || got[0] != "urn:dicom:uid|urn:oid:2.25.1" || got[1] != "urn:nopacs:lab:study|pat-01/stu-01" {
		t.Errorf("conditions: %v", got)
	}
}

// TestImagingStudyNamesItsDICOMwebEndpoint guards the study access endpoint:
// with a DICOMweb root set, the resource holds one contained active Endpoint
// of connection type dicom-wado-rs, a payload type (required, 1..*) and the
// exact address, and ImagingStudy.endpoint refers to it as "#dicomweb"; a
// trailing slash on the root makes no double slash; no root leaves the
// resource byte for byte as it was, and no series names an endpoint.
func TestImagingStudyNamesItsDICOMwebEndpoint(t *testing.T) {
	plain, err := ImagingStudy(testStudy(), true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "endpoint") || strings.Contains(string(plain), "contained") {
		t.Errorf("a study with no root names an endpoint: %s", plain)
	}
	for _, base := range []string{"https://archive.example.org/tenants/lab/dicom-web", "https://archive.example.org/tenants/lab/dicom-web/"} {
		s := testStudy()
		s.DICOMwebBase = base
		b, err := ImagingStudy(s, true)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Contained []map[string]any `json:"contained"`
			Endpoint  []map[string]any `json:"endpoint"`
			Series    []map[string]any `json:"series"`
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		wantEP := `{"address":"https://archive.example.org/tenants/lab/dicom-web",` +
			`"connectionType":{"code":"dicom-wado-rs","system":"http://terminology.hl7.org/CodeSystem/endpoint-connection-type"},` +
			`"id":"dicomweb",` +
			`"payloadType":[{"coding":[{"code":"any","system":"http://terminology.hl7.org/CodeSystem/endpoint-payload-type"}]}],` +
			`"resourceType":"Endpoint","status":"active"}`
		ep, _ := json.Marshal(got.Contained)
		if string(ep) != "["+wantEP+"]" {
			t.Errorf("base %q: contained\n%s\nwant [%s]", base, ep, wantEP)
		}
		if len(got.Endpoint) != 1 || got.Endpoint[0]["reference"] != "#dicomweb" {
			t.Errorf("base %q: endpoint %v", base, got.Endpoint)
		}
		for _, se := range got.Series {
			if _, ok := se["endpoint"]; ok {
				t.Errorf("a series names its own endpoint: %v", se)
			}
		}
		// Everything but the endpoint is what the study is without one.
		var with, without map[string]any
		_ = json.Unmarshal(b, &with)
		_ = json.Unmarshal(plain, &without)
		delete(with, "contained")
		delete(with, "endpoint")
		if !reflect.DeepEqual(with, without) {
			t.Errorf("base %q: the endpoint changed another part of the resource", base)
		}
	}
}
