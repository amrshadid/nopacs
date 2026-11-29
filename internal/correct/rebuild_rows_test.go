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
// still say it was made, so a replace read by row keeps the session out of
// the catalog; hiding only by the records would show a scan the delete
// withdrew.
func TestReplaceHidesADeleteWhoseRecordIsGone(t *testing.T) {
	r := newRig(t, false)
	r.archive(crashFiles...)
	scans := r.scans()
	s := scans[0]
	del, err := r.deleteNow(r.engine(), tenant.CorrectionTarget{Subject: s.SubjectLabel, Session: s.SessionLabel})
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
	if r.sessionHeld(s.SubjectLabel, s.SessionLabel) {
		t.Fatalf("session %s/%s, deleted by correction %s (%s) whose record is gone, is in the catalog after the activation",
			s.SubjectLabel, s.SessionLabel, del.ID, r.state(del.ID).State)
	}
}

// TestReplaceReadsAnOldRecordAsItsRowSays guards an old, valid record
// written over a newer one: a delete committed, then undone, whose
// committed record is put back; the row says undone, so the replace keeps
// the session in the catalog.
func TestReplaceReadsAnOldRecordAsItsRowSays(t *testing.T) {
	r := newRig(t, false)
	r.archive(crashFiles...)
	scans := r.scans()
	s := scans[0]
	del, err := r.deleteNow(r.engine(), tenant.CorrectionTarget{Subject: s.SubjectLabel, Session: s.SessionLabel})
	if err != nil {
		t.Fatal(err)
	}
	old := r.recordBytes(del.ID)
	if _, err := r.engine().Undo(r.ctx, del.ID, "the wrong session", r.audit(), nil); err != nil {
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
	if !r.sessionHeld(s.SubjectLabel, s.SessionLabel) || len(r.scans()) != len(scans) {
		t.Fatalf("session %s/%s, its delete undone, after the activation: %d scans of %d", s.SubjectLabel, s.SessionLabel,
			len(r.scans()), len(scans))
	}
}
