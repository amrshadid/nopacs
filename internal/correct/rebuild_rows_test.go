// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"io"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/rebuild"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// recordBytes reads a correction's record object as it is stored.
func (r *rig) recordBytes(id string) []byte {
	r.t.Helper()
	key, err := (record.Correction{ID: id}).Key()
	if err != nil {
		r.t.Fatal(err)
	}
	rc, err := r.storage.Read(r.ctx, key, 0, -1)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// TestReplaceHidesADeleteWhoseRecordIsGone guards a committed delete whose
// record was removed from the storage: the rows of the tenant's database
// still say it was made, so a replace read by row keeps the study out of
// the catalog; hiding only by the records would show a series the delete
// withdrew.
func TestReplaceHidesADeleteWhoseRecordIsGone(t *testing.T) {
	onBoth(t, testReplaceHidesADeleteWhoseRecordIsGone)
}

func testReplaceHidesADeleteWhoseRecordIsGone(t *testing.T, pg bool) {
	r := newRig(t, pg)
	r.archive(crashFiles...)
	seriesList := r.seriesList()
	s := seriesList[0]
	del, err := r.deleteNow(r.engine(), tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel})
	if err != nil {
		t.Fatal(err)
	}
	key, err := (record.Correction{ID: del.ID}).Key()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.storage.Delete(r.ctx, key); err != nil {
		t.Fatal(err)
	}
	j := r.createReplace(t)
	got := r.runRebuildWith(t, j, r.storage, nil, rebuild.ByRow)
	if got.Rebuild == nil || !got.Rebuild.Activated {
		t.Fatalf("the replace ended %s (%s), want activated", got.State, got.Reason)
	}
	if r.studyHeld(s.PatientLabel, s.StudyLabel) {
		t.Fatalf("study %s/%s, deleted by correction %s (%s) whose record is gone, is in the catalog after the activation",
			s.PatientLabel, s.StudyLabel, del.ID, r.state(del.ID).State)
	}
}

// TestReplaceReadsAnOldRecordAsItsRowSays guards an old, valid record
// written over a newer one: a delete committed, then undone, whose
// committed record is put back; the row says undone, so the replace keeps
// the study in the catalog.
func TestReplaceReadsAnOldRecordAsItsRowSays(t *testing.T) {
	onBoth(t, testReplaceReadsAnOldRecordAsItsRowSays)
}

func testReplaceReadsAnOldRecordAsItsRowSays(t *testing.T, pg bool) {
	r := newRig(t, pg)
	r.archive(crashFiles...)
	seriesList := r.seriesList()
	s := seriesList[0]
	del, err := r.deleteNow(r.engine(), tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel})
	if err != nil {
		t.Fatal(err)
	}
	old := r.recordBytes(del.ID)
	if _, err := r.engine().Undo(r.ctx, del.ID, "the wrong study", r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	key, err := (record.Correction{ID: del.ID}).Key()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.storage.Put(r.ctx, key, bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	if rec := r.correctionRecord(del.ID); rec.State != record.StateCommitted {
		t.Fatalf("the record says %s, want the old committed one", rec.State)
	}
	j := r.createReplace(t)
	got := r.runRebuildWith(t, j, r.storage, nil, rebuild.ByRow)
	if got.Rebuild == nil || !got.Rebuild.Activated {
		t.Fatalf("the replace ended %s (%s), want activated", got.State, got.Reason)
	}
	if !r.studyHeld(s.PatientLabel, s.StudyLabel) || len(r.seriesList()) != len(seriesList) {
		t.Fatalf("study %s/%s, its delete undone, after the activation: %d series of %d", s.PatientLabel, s.StudyLabel,
			len(r.seriesList()), len(seriesList))
	}
}
