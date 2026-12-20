// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testEventsKeepReceiverProfile guards what an event of a reception or of a
// file quarantined says of its receiver: whether it de-identified when the
// event was written. A receiver that archives as received, then
// de-identifies, then archives as received again gives each event the
// answer of its own time, in a reception open across the change too, and a
// later change rewrites none; a record made of a file kept as received
// never says de-identified, whatever its receiver does since; and a decision
// says what its record does. The answer is the receiver's, not the files': a
// reception named while its files were kept as received, and failed once the
// receiver de-identifies, says de-identified of labels made of those files'
// own values, and its events name them with no id, which is all that tells a
// reader it cannot judge them by the answer alone.
func testEventsKeepReceiverProfile(e *cenv) {
	e.createReceiver("a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	profile := func(p tenant.ProfileRef, s int) {
		e.Helper()
		_, err := e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "a", Profile: p}, []tenant.ReceiverField{tenant.FieldDeidentification}, at(s), e.audit(), nil)
		e.ok("UpdateReceiver", err)
	}
	// unplaced reads, of the events written after start, the labels named with
	// no id of a row by those that say the receiver de-identified.
	unplaced := func(start string) []string {
		e.Helper()
		all, _ := e.readAll(start, 100)
		var out []string
		for _, ev := range all {
			switch p := ev.Payload.(type) {
			case *tenant.ReceptionStepReached:
				if p.Deidentified && p.StudyLabel != "" && p.PatientID == "" && p.StudyID == "" {
					out = append(out, p.StudyLabel)
				}
			case *tenant.StudySettled:
				if p.Deidentified && p.StudyLabel != "" && p.PatientID == "" && p.StudyID == "" {
					out = append(out, p.StudyLabel)
				}
			}
		}
		return out
	}
	// told reads the answers of the events written after start, in order.
	told := func(start string) []bool {
		e.Helper()
		all, _ := e.readAll(start, 100)
		var out []bool
		for _, ev := range all {
			switch p := ev.Payload.(type) {
			case *tenant.ReceptionStepReached:
				out = append(out, p.Deidentified)
			case *tenant.ReceptionProgressed:
				out = append(out, p.Deidentified)
			case *tenant.StudySettled:
				out = append(out, p.Deidentified)
			case *tenant.FileQuarantined:
				out = append(out, p.Deidentified)
			case *tenant.QuarantineDecided:
				out = append(out, p.Deidentified)
			}
		}
		return out
	}
	start := e.now()
	r := e.openReception("a", 1, at(10))                                                     // received as it is
	_, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{file(r, 1, 1)}, at(20), nil) // its progress
	e.ok("AddReceivedFiles", err)
	asReceived, protected := e.heldFile("a", 100, 21), e.heldFile("a", 100, 22)
	protected.Deidentified = true
	hold := func(files ...tenant.QuarantinedFile) {
		e.Helper()
		_, err := e.p.HoldFiles(e.ctx, files, nil)
		e.ok("HoldFiles", err)
	}
	hold(asReceived, protected) // neither: the receiver does not de-identify
	want := []bool{false, false, false, false}
	if got := told(start); !slices.Equal(got, want) {
		e.Fatalf("at a receiver that archives as received the events say %v, want %v", got, want)
	}
	named := e.stepTo(e.openReception("a", 3, at(23)), reception.Identified, "store") // opened, complete and identified
	want = append(want, false, false, false)
	if got := told(start); !slices.Equal(got, want) {
		e.Fatalf("with a study named as received the events say %v, want %v", got, want)
	}

	profile(v.Ref(), 30)
	third := e.now()
	e.failReception(named)
	if got, labels := told(third), unplaced(third); !slices.Equal(got, []bool{true, true}) || !slices.Equal(labels, []string{named.StudyLabel, named.StudyLabel}) {
		e.Errorf("a study named as received and failed since says %v of %v with no id, want its step and its settling, true of %s", got, labels, named.StudyLabel)
	}
	want = append(want, true, true)
	second := e.now()
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{file(r, 1, 2)}, at(40), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, reception.Identified, "store")
	_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Fail, At: at(200), Failure: "storage unreachable"}, nil)
	e.ok("StepReception fail", err)
	late := e.heldFile("a", 100, 210)
	arrived := e.heldFile("a", 100, 211)
	arrived.Deidentified = true
	hold(late, arrived)
	for _, q := range []tenant.QuarantinedFile{late, arrived} {
		_, err = e.p.RejectQuarantined(e.ctx, q.ID, "not wanted", at(220), e.audit(), nil)
		e.ok("RejectQuarantined", err)
	}
	// The progress, the steps to complete, identified and failed, and the
	// study settled; the file kept as received and the one protected; and
	// the decision on each.
	want2 := []bool{true, true, true, true, true, false, true, false, true}
	if got := told(second); !slices.Equal(got, want2) {
		e.Errorf("once the receiver de-identifies the events say %v, want %v", got, want2)
	}

	profile(tenant.ProfileRef{}, 300)
	last := e.now()
	e.openReception("a", 2, at(310))
	if got := told(last); !slices.Equal(got, []bool{false}) {
		e.Errorf("once the receiver archives as received again the event says %v, want false", got)
	}
	if got := told(start); !slices.Equal(got, slices.Concat(want, want2, []bool{false})) {
		e.Errorf("the events of the whole feed say %v after the changes, want each as it was written", got)
	}
}

// testSeenByMaskedOfRowsGone guards the read of the rows a masked caller
// may see for rows a correction took out of the catalog: the patient, the
// study and the series of a delete, and a patient merged into another, are
// not seen from its publish on, though all were de-identified; a study moved
// keeps its id and stays seen; and the rows are seen again once the
// correction is undone.
func testSeenByMaskedOfRowsGone(e *cenv) {
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	for i, patient := range []string{"pat-x", "pat-y", "pat-z"} {
		e.done(e.archiveStudy(studySpec{receiver: "recv-a", patient: patient, study: "stu-of-" + patient, studyUID: i + 1, at: 10 + 100*i, profile: v.Ref(),
			seriesList: []seriesSpec{{label: "ser-a", modality: "MR", instances: 1}}}))
	}
	study := func(patient string) tenant.CatalogStudy {
		e.Helper()
		s, err := e.p.CatalogStudy(e.ctx, patient, "stu-of-"+patient)
		e.ok("CatalogStudy "+patient, err)
		return s
	}
	x, y := study("pat-x"), study("pat-y")
	wantSeen := func(when string, ids []string, want bool) {
		e.Helper()
		seen, err := e.p.SeenByMasked(e.ctx, ids)
		e.ok("SeenByMasked", err)
		for _, id := range ids {
			if seen[id] != want {
				e.Errorf("%s the row %s is seen: %v, want %v", when, id, seen[id], want)
			}
		}
	}
	deleted, merged := []string{x.PatientID, x.ID}, []string{y.PatientID}
	wantSeen("before any correction", slices.Concat(deleted, merged, []string{y.ID}), true)

	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-x"}, 500)
	e.commit(c.ID, 510, nil)
	wantSeen("after its delete", deleted, false)
	_, err := e.p.UndoCorrection(e.ctx, c.ID, "by mistake", at(520), e.audit(), nil)
	e.ok("UndoCorrection", err)
	wantSeen("after the delete's undo", deleted, true)

	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-y"}, "pat-z", 610)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 620)
	wantSeen("after its merge", merged, false)
	wantSeen("after its patient's merge", []string{y.ID}, true)
}
