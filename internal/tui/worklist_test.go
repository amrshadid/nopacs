// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// stepJSON is a synthetic step's DICOM JSON (PS3.18 F.2): a made-up
// patient, an MR scheduled on station MR1. It is written with spaces so a
// screen breaks it at them.
const stepJSON = `{"00100010": {"vr": "PN", "Value": [{"Alphabetic": "Doe^Jane"}]}, "00100020": {"vr": "LO", "Value": ["P123"]}, ` +
	`"00401001": {"vr": "SH", "Value": ["RP1"]}, "00400100": {"vr": "SQ", "Value": [{"00080060": {"vr": "CS", "Value": ["MR"]}, ` +
	`"00400001": {"vr": "AE", "Value": ["MR1"]}, "00400002": {"vr": "DA", "Value": ["20261201"]}, "00400003": {"vr": "TM", "Value": ["0930"]}, ` +
	`"00400009": {"vr": "SH", "Value": ["SPS1"]}}]}}`

// worklistSetup is the lab with a scheduled step and a completed one.
func worklistSetup(f *fakeserver.Server) {
	addPeers(f)
	f.AddStep("lab1", &v1.WorklistStep{Id: "st-a1", Status: v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED, Modality: "MR",
		StationAeTitles: []string{"MR1"}, CreateTime: timestamp(-2), UpdateTime: timestamp(-2), RemoveTime: timestamp(24 * 30),
		Attributes: stepJSON, StudyInstanceUid: "2.25.42", ScheduledStartDate: "20261201", ScheduledStartTime: "0930"})
	f.AddStep("lab1", &v1.WorklistStep{Id: "st-b2", Status: v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED, Modality: "CT",
		StationAeTitles: []string{"CT1", "CT2"}, Arrived: true, CreateTime: timestamp(-30), UpdateTime: timestamp(-3), RemoveTime: timestamp(24 * 7),
		Attributes: stepJSON})
}

// openWorklist opens the worklist of lab1 as the local operator.
func openWorklist(r *rig) {
	r.t.Helper()
	r.key("1", "enter", "O")
	r.expect("Worklist of lab1")
}

// TestWorklistShowsStepsWithoutValues guards the worklist at three sizes:
// each step's id, status as a dot and its word, modality and stations, the
// counts by status, and never a value of an order (a name, an identifier, a
// scheduled start); f steps the status shown and the request and the command
// follow it.
func TestWorklistShowsStepsWithoutValues(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, worklistSetup)
		openWorklist(r)
		r.expect("st-a1", "● scheduled", "st-b2", "completed", "1 scheduled, 1 completed", "MR on MR1", "row 1 of 2")
		r.refuse("Doe^Jane", "P123", "20261201", "2.25.42")
		r.key("f")
		r.expect("the worklist shows scheduled only", "st-a1", "$ nopacs worklist list lab1 --status scheduled")
		r.refuse("st-b2")
		var req v1.ListStepsRequest
		lastRequest(t, r, "ListSteps", &req)
		if req.GetStatus() != v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED || req.GetTenant() != "lab1" {
			t.Errorf("the filter asked %v", &req)
		}
	})
}

// TestWorklistTimesWithheldFromAMaskedKey guards what a masked operator is
// shown and offered: the server leaves out when a step was made and leaves,
// and the screen says so; it may schedule, change and cancel, but is never
// offered a step's values.
func TestWorklistTimesWithheldFromAMaskedKey(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, maskedKeySetup(func(f *fakeserver.Server) {
		worklistSetup(f)
		f.SetCallerMasked(true)
	}))
	r.key("enter", "enter", "O")
	r.expect("Worklist of lab1", "st-a1", "withheld: only an operator whose key is not masked")
	helpOf(r, "Worklist of lab1")
	r.expect(helpSchedule, helpCancel)
	r.refuse(helpValues, "show values")
	r.key("x", "v")
	if r.calls("GetStep") != 0 {
		t.Error("a masked key asked for a step's values")
	}
}

// TestWorklistReaderOnlyLooks guards a reader: the steps and the filter, no
// key that changes a step or shows its values.
func TestWorklistReaderOnlyLooks(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, worklistSetup)
	r.key("enter", "enter", "O")
	r.expect("Worklist of lab1", "st-a1")
	helpOf(r, "Worklist of lab1")
	r.expect("status shown")
	r.refuse(helpSchedule, helpCancel, helpValues, "show values")
}

// The help's words for the keys that change a step or show its values.
const (
	helpSchedule = "a form: the step's DICOM JSON"
	helpCancel   = "asks you to type the step's id"
	helpValues   = "reads the step with its values"
)

// TestWorklistValuesBehindAWarning guards the values of one step: shown to
// an operator whose key is not masked, under a warning that they are a
// patient's, with the scheduled start, the Study Instance UID and the DICOM
// JSON, and the command that does the same.
func TestWorklistValuesBehindAWarning(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, worklistSetup)
		openWorklist(r)
		r.key("v")
		r.expect("Values of step st-a1", "$ nopacs worklist show lab1 st-a1")
		r.expectWhole("─ Warning ", "a patient's values", "not de-identified", "20261201 0930", "2.25.42", "Doe^Jane", "P123")
		var req v1.GetStepRequest
		lastRequest(t, r, "GetStep", &req)
		if req.GetId() != "st-a1" || req.GetTenant() != "lab1" {
			t.Errorf("the values asked %v", &req)
		}
	})
}

// TestWorklistScheduleFromAPastedDocument guards a step made from DICOM JSON
// pasted whole, its line breaks kept as spaces: the request carries the
// document, the new step is said (never its Study Instance UID, an order's
// value) and selected, and the form draws within the width at three sizes.
func TestWorklistScheduleFromAPastedDocument(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, worklistSetup)
		openWorklist(r)
		r.key("J")
		r.expect("Schedule a step in lab1", lblStepDoc, lblStepFile, "$ nopacs worklist create lab1 --file STEP.json")
		pasted := strings.ReplaceAll(stepJSON, ", ", ",\n")
		r.send(tea.PasteMsg{Content: pasted})
		r.submit()
		var req v1.CreateStepRequest
		lastRequest(t, r, "CreateStep", &req)
		if req.GetAttributes() != strings.ReplaceAll(pasted, "\n", " ") || req.GetTenant() != "lab1" {
			t.Errorf("the request carried %q", req.GetAttributes())
		}
		r.expect("step st-0001 scheduled: MR on MR1", "Worklist of lab1  [3 rows]")
		r.refuse("Doe^Jane", "2.25.1000", "Study Instance UID")
	})
}

// TestWorklistScheduleFromAFile guards a step read from a file the person
// names, under the command line's rule: the file is sent as it is, a
// document and a file together are refused, and a file past 32 KiB is
// refused before anything is sent.
func TestWorklistScheduleFromAFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "step.json")
	if err := os.WriteFile(good, []byte(stepJSON+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, []byte(strings.Repeat(" ", 33<<10)), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, 120, 40, worklistSetup)
	openWorklist(r)
	r.key("J")
	r.put(lblStepFile, big)
	r.submit()
	r.expect("a step is at most 32 KiB of DICOM JSON")
	r.replace(lblStepFile, good)
	r.focus(lblStepDoc)
	r.typeText("{}")
	r.submit()
	r.expect("give the document or a file, not both")
	if r.calls("CreateStep") != 0 {
		t.Fatal("a refused form was sent")
	}
	r.focus(lblStepDoc)
	r.key("backspace", "backspace")
	r.submit()
	var req v1.CreateStepRequest
	lastRequest(t, r, "CreateStep", &req)
	if req.GetAttributes() != stepJSON+"\n" {
		t.Errorf("the file was sent as %q", req.GetAttributes())
	}
	r.expect("step st-0001 scheduled")
}

// TestWorklistChangeAndCancel guards the changes of a step: c replaces its
// attributes by its id, a step that ended is changed no more, and x asks for
// the id to be typed before it cancels the step.
func TestWorklistChangeAndCancel(t *testing.T) {
	r := newRig(t, 120, 40, worklistSetup)
	openWorklist(r)
	r.key("c")
	r.expect("Change step st-a1", "replaces the step's attributes whole", "$ nopacs worklist update lab1 st-a1 --file STEP.json")
	r.send(tea.PasteMsg{Content: stepJSON})
	r.submit()
	var up v1.UpdateStepRequest
	lastRequest(t, r, "UpdateStep", &up)
	if up.GetId() != "st-a1" || up.GetAttributes() != stepJSON {
		t.Errorf("the change asked %v", up.GetId())
	}
	r.expect("step st-a1 changed: MR on MR1")
	r.key("x")
	r.expect("Cancel step st-a1", "$ nopacs worklist cancel lab1 st-a1")
	r.key("enter")
	r.expect("type st-a1 exactly")
	if r.calls("CancelStep") != 0 {
		t.Fatal("a cancel was sent before its id was typed")
	}
	r.typeText("st-a1")
	r.key("enter")
	r.expect("step st-a1 is canceled", "● canceled")
	r.key("down", "c")
	r.expect("step st-b2 is completed: it is changed no more")
}

// TestWorklistSaysTheLatestEvents guards the lines of the worklist's events
// in its pane, in the command line's words: an MPPS completed, then the
// study it completed, newest first; an event of another kind says nothing.
func TestWorklistSaysTheLatestEvents(t *testing.T) {
	r := newRig(t, 140, 40, worklistSetup)
	openWorklist(r)
	// The reads events cause are held back on a timer; the test never waits
	// for one.
	r.m.c.after = func(int) tea.Cmd { return nil }
	id := r.m.top().sid()
	mpps := &v1.Event{Type: v1.EventType_EVENT_TYPE_MPPS_COMPLETED, Cursor: "c1", Time: timestamp(-1), Payload: &v1.Event_MppsCompleted{
		MppsCompleted: &v1.MppsChanged{Receiver: "scanner1", Mpps: "mp-1", Caller: &v1.Caller{CallingAeTitle: "MR1", Address: "10.20.0.5"},
			Instances: 6, Series: 2, PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra"}}}
	done := &v1.Event{Type: v1.EventType_EVENT_TYPE_STUDY_COMPLETED, Cursor: "c2", Time: timestamp(-1), Payload: &v1.Event_StudyCompleted{
		StudyCompleted: &v1.StudyCompleted{Receiver: "scanner1", Mpps: "mp-1", PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", Expected: 6, Archived: 6}}}
	other := &v1.Event{Type: v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH, Cursor: "c3", Payload: &v1.Event_WebhookHealth{WebhookHealth: &v1.WebhookHealthChanged{Webhook: "w"}}}
	for _, e := range []*v1.Event{mpps, done, other} {
		r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: e.GetCursor(), ev: e}})
	}
	r.expect("Latest", "study pat-u7ltdkd4/stu-k9w0p4ra complete by MPPS mp-1", "Before", "receiver scanner1: MPPS mp-1 completed")
	r.refuse("webhook w")
}

// TestStudyArrivalsShowTheMPPS guards the MPPS summary on a study's
// arrivals: the study's latest MPPS, completed with how many of its instances
// arrived, and the event that says the study is whole.
func TestStudyArrivalsShowTheMPPS(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		receptionSetup(f)
		f.SetIngestMpps("lab1", "rc-done", &v1.MppsSummary{State: v1.MppsState_MPPS_STATE_COMPLETED, Expected: 6, Arrived: 6})
	})
	r.key("1", "enter", "c", "enter", "i")
	r.expect("How pat-u7ltdkd4/stu-k9w0p4ra arrived")
	r.expectRow("MPPS", "completed: 6 of 6 instance(s) it names")
	r.expectWhole("the event study-completed")
}

// TestWorklistSettingsHaveTheirArea guards the tenant's settings: the
// worklist's and the MPPS's stand under their own heading.
func TestWorklistSettingsHaveTheirArea(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("1", "enter", "s")
	selectSetting(t, r, "worklist.keep")
	r.expect("Worklist")
	selectSetting(t, r, "mpps.keep")
	r.expect("Worklist")
}
