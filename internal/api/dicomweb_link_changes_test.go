// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// TestStudyLinkAfterAReplaceARejectionAndAMove guards a link over the changes
// that keep its study: an instance replaced by a corrected file is answered
// as the corrected file; an instance taken away, as a rejection takes its
// targets, is not found while the rest of the study is answered, and is back
// once that is undone; and the study alone moved to another patient is
// answered under that patient, while neither patient's other studies are
// opened by it.
func TestStudyLinkAfterAReplaceARejectionAndAMove(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	a, admin := f.webFixture.a, f.f.as(f.f.lab1Admin)
	res := f.made(t, nil)
	forms := formsOf(res)
	accept := []string{"Accept", `multipart/related; type="application/dicom"; transfer-syntax=*`}
	file := func(rest string) []byte {
		t.Helper()
		var first []byte
		for _, fm := range forms {
			got := f.ask(t, fm, rest, accept...)
			if got.status != http.StatusOK {
				t.Fatalf("%s: %s: %d %q", fm.name, rest, got.status, clipBody(got.body))
			}
			parts := partsOf(t, got, "application/dicom")
			if len(parts) != 1 || (first != nil && !bytes.Equal(first, parts[0].body)) {
				t.Fatalf("%s: %s: %d parts, or another file than by the other form", fm.name, rest, len(parts))
			}
			first = parts[0].body
		}
		return first
	}
	counts := func(when string, instances int, patient string) {
		t.Helper()
		for _, fm := range forms {
			studies := results(t, f.ask(t, fm, "studies"))
			if len(studies) != 1 || value(studies[0], "0020000D") != f.a.studyUID || value(studies[0], "00100020") != patient {
				t.Errorf("%s, %s: the studies are %v, want the link's one of %s", when, fm.name, studies, patient)
			}
			if got := len(results(t, f.ask(t, fm, "instances"))); got != instances {
				t.Errorf("%s, %s: %d instances, want %d", when, fm.name, got, instances)
			}
			if a := f.ask(t, fm, "studies/"+f.b.studyUID+"/metadata"); a.status != http.StatusNotFound {
				t.Errorf("%s, %s: another study: %d", when, fm.name, a.status)
			}
		}
	}
	committed := func(c *v1.Correction) *v1.Correction {
		t.Helper()
		f.f.waitCorrection(t, c.GetId(), func(c *v1.Correction) bool { return c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
		return c
	}

	// A corrected file with the same UIDs takes the place of the first.
	original := corpusFile(t, "MR_small.dcm")
	first := instancePath(f.a.uids)
	if !bytes.Equal(file(first), original) {
		t.Fatal("the link does not answer the file received")
	}
	fixed := bytes.Clone(original)
	fixed[len(fixed)-7] ^= 0x5a
	a.settle(t)
	held := a.sendAgain(t, fixed, v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE)
	replaced := committed(mustCall[*v1.ReplaceResponse](t, "replace", replaceCall(held.GetId())(admin)).GetCorrection())
	if !bytes.Equal(file(first), fixed) {
		t.Error("after a replace the link does not answer the corrected file")
	}
	mustCall[*v1.PurgeCorrectionResponse](t, "purge", purgeCall(replaced.GetId())(admin))
	f.f.waitCorrection(t, replaced.GetId(), purged)

	// One instance of two is taken away, then given back.
	second := uidsOfFile(t, reUID(t, original, '4'))
	before := len(results(t, f.ask(t, forms[0], "instances")))
	a.send(t, "scanner1", reUID(t, original, '4'))
	a.settle(t)
	counts("one more arrived", before+1, f.a.patient)
	labels, err := a.p.CatalogLabels(ctx, second.studyUID, []string{second.seriesUID})
	if err != nil || len(labels.Series) != 1 {
		t.Fatalf("the series' labels: %+v, %v", labels, err)
	}
	s, err := a.p.CatalogStudy(ctx, labels.Study.PatientLabel, labels.Study.StudyLabel)
	if err != nil {
		t.Fatal(err)
	}
	target := &v1.CorrectionTarget{PatientLabel: s.PatientLabel, StudyLabel: s.Label, SeriesLabel: labels.Series[second.seriesUID], InstanceId: second.sop}
	prev := mustCall[*v1.DeleteResponse](t, "preview", deleteCall(target, "rejected for quality", "", true)(admin))
	gone := committed(mustCall[*v1.DeleteResponse](t, "delete", deleteCall(target, "rejected for quality", prev.GetPreview().GetConfirm(), false)(admin)).GetCorrection())
	counts("one taken away", before, f.a.patient)
	for _, fm := range forms {
		if got := f.ask(t, fm, instancePath(second)); got.status != http.StatusNotFound {
			t.Errorf("%s: an instance taken away: %d", fm.name, got.status)
		}
	}
	mustCall[*v1.UndoCorrectionResponse](t, "undo", undoCall(gone.GetId(), "it was good")(admin))
	counts("given back", before+1, f.a.patient)

	// The patient has another study, then the link's own moves to b's.
	other := reUID(t, reUIDOf(t, reUIDOf(t, original, header.StudyUID, '6'), header.SeriesUID, '6'), '5')
	a.send(t, "scanner1", other)
	a.settle(t)
	counts("another study of the patient", before+1, f.a.patient)
	move := &v1.MoveRequest{PatientLabel: s.PatientLabel, StudyLabel: s.Label, ToPatientLabel: f.b.patient, Reason: "filed under the wrong patient", ValidateOnly: true}
	confirm := mustCall[*v1.MoveResponse](t, "preview", moveCall(move)(admin)).GetPreview().GetConfirm()
	committed(mustCall[*v1.MoveResponse](t, "move", moveCall(&v1.MoveRequest{PatientLabel: s.PatientLabel, StudyLabel: s.Label, ToPatientLabel: f.b.patient,
		Reason: "filed under the wrong patient", Confirm: confirm})(admin)).GetCorrection())
	counts("moved", before+1, f.b.patient)
	if !bytes.Equal(file(first), fixed) {
		t.Error("after the move the link does not answer the file")
	}
	for _, fm := range forms {
		if got := f.ask(t, fm, "studies/"+uidsOfFile(t, other).studyUID+"/metadata"); got.status != http.StatusNotFound {
			t.Errorf("%s: the study the patient keeps: %d", fm.name, got.status)
		}
	}
}
