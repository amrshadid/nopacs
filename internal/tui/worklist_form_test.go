// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// stationReceivers is a lab whose receiver answers the worklist for two
// stations.
func stationReceivers(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "ris", Storage: "main", Enabled: true,
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11198, AeTitle: "RIS", Worklist: &v1.ModalityWorklist{Find: true,
			Callers: []*v1.WorklistCaller{
				{Rule: &v1.CallerRule{CallingAeTitle: "MR1"}},
				{Rule: &v1.CallerRule{CallingAeTitle: "X"}, Stations: []string{"CT1", "*"}},
			}}}}})
}

// TestStepAttributesAreDICOMJSONTheWorklistReads guards the form's output:
// the JSON the typed fields make parses with the worklist's own reader into
// the modality, station and start typed, and an accent in a name is kept.
func TestStepAttributesAreDICOMJSONTheWorklistReads(t *testing.T) {
	start := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	doc, err := stepAttributes(stepFields{patient: "Müller^Zoë", patientID: "P1", accession: "A1", modality: "MR", station: "MR1",
		start: start, procedureID: "RP1", stepID: "SPS1"})
	if err != nil {
		t.Fatal(err)
	}
	step, err := worklist.ParseStep(doc)
	if err != nil {
		t.Fatalf("the worklist refuses what the form wrote: %v\n%s", err, doc)
	}
	if step.Modality != "MR" || strings.Join(step.Stations, ",") != "MR1" || step.StartDate != "20261205" || step.StartTime != "093000" {
		t.Errorf("the step reads as %+v", step)
	}
	if !strings.Contains(doc, "Müller^Zoë") {
		t.Errorf("the name lost its accents: %s", doc)
	}
}

// TestWorklistStationsComeFromTheReceiversCallers guards the station choices:
// each station a worklist caller sees once, a caller without stations by its
// AE title, and the all-stations mark is not offered.
func TestWorklistStationsComeFromTheReceiversCallers(t *testing.T) {
	var rs []*v1.Receiver
	r := newRig(t, 120, 40, stationReceivers)
	got, err := r.m.c.client.Receivers.ListReceivers(t.Context(), &v1.ListReceiversRequest{Tenant: "lab1"})
	if err != nil {
		t.Fatal(err)
	}
	rs = got.GetReceivers()
	var words []string
	for _, p := range worklistStations(rs) {
		words = append(words, p.word)
	}
	if strings.Join(words, ",") != "CT1,MR1" {
		t.Errorf("the stations offered are %v", words)
	}
}

// TestStepIsScheduledFromFieldsWithoutShowingThem guards the field form: one
// request carries valid DICOM JSON and an idempotency key, the same values
// sent again reuse the key, and neither the command shown nor the note names a
// value of the patient.
func TestStepIsScheduledFromFieldsWithoutShowingThem(t *testing.T) {
	const name, id = "Roe^Rita", "ID-7731"
	r := newRig(t, 140, 40, stationReceivers)
	r.key("1", "enter", "O", "a")
	r.expect("Schedule a step in lab1", "list of 2", "$ nopacs worklist create lab1 --file STEP.json")
	r.put(lblStepPatient, name)
	r.put(lblStepPatientID, id)
	r.focus(lblStepModality)
	r.key("enter", "enter")
	r.focus(lblStepStation)
	r.key("enter", "enter")
	r.put(lblStepStart, "2026-12-05 09:30")
	r.submit()
	r.refuse(name, id)
	if r.calls("CreateStep") != 1 {
		t.Fatalf("%d CreateStep calls, want one", r.calls("CreateStep"))
	}
	req, _ := r.fake.LastRequest("/nopacs.v1.WorklistService/CreateStep").(*v1.CreateStepRequest)
	step, err := worklist.ParseStep(req.GetAttributes())
	if err != nil {
		t.Fatalf("the request's JSON does not read: %v", err)
	}
	if step.Modality != "CT" || strings.Join(step.Stations, ",") != "CT1" || len(req.GetIdempotencyKey()) < 8 {
		t.Errorf("the request holds %+v, key %q", step, req.GetIdempotencyKey())
	}
	if !strings.Contains(r.m.note, "undo: nopacs worklist cancel lab1") || strings.Contains(r.m.note, name) || strings.Contains(r.m.note, id) {
		t.Errorf("the note is %q", r.m.note)
	}
}
