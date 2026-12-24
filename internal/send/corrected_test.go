// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// editSeries edits every instance of the series label of stu-1: each new
// revision, its file changed in its last byte, is put on the storage at its
// revision key, and the edit is prepared and published. It returns the
// edit's id.
func (f *fixture) editSeries(series string) string {
	f.t.Helper()
	now := f.clock.Now()
	ed, ok := f.p.(tenant.Edits)
	if !ok {
		f.t.Fatal("the store keeps no edits")
	}
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series}
	path := label.Path{Patient: "pat-01", Study: "stu-1", Series: series}
	targets, err := ed.EditTargets(f.ctx, target, tenant.MaxEditInstances)
	if err != nil {
		f.t.Fatal("EditTargets:", err)
	}
	prepared := make([]tenant.EditPrepared, len(targets))
	cc := tenant.CorrectionCommit{Now: now, Grace: grace, Manifests: map[string]tenant.SHA256{}, Values: map[string]tenant.EditValues{}}
	for i, t := range targets {
		prepared[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
			RestoreLine: []byte(`{"sop_instance_uid":"` + t.UID + `"}`)}
		file := changed(f.files[t.UID])
		key, err := layout.RevisionKey(path, t.UID, t.Revision+1)
		if err != nil {
			f.t.Fatal("RevisionKey:", err)
		}
		if _, err := f.store.Put(f.ctx, key, bytes.NewReader(file)); err != nil {
			f.t.Fatal("Put of the new revision:", err)
		}
		cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sha256.Sum256(file), Size: int64(len(file)),
			Line: []byte(`{"new":"` + t.UID + `"}`)})
		cc.Manifests[t.SeriesUID] = sha256.Sum256([]byte("edited " + t.SeriesUID))
		cc.Values[t.SeriesUID] = tenant.EditValues{SeriesDescription: "Edited", SetDescription: true}
	}
	id, err := tenant.NewCorrectionID(now)
	if err != nil {
		f.t.Fatal("NewCorrectionID:", err)
	}
	confirm := "c1." + strconv.FormatInt(now.UnixMicro(), 10) + "." + strings.Repeat("e", 64)
	c, _, err := f.p.PrepareCorrection(f.ctx, tenant.CorrectionPrepare{ID: id, Kind: record.KindEdit, Target: target,
		Confirm: confirm, Reason: "series named wrongly", Edits: prepared, Now: now}, f.audit(), nil)
	if err != nil {
		f.t.Fatal("PrepareCorrection of an edit:", err)
	}
	cc.ID = c.ID
	if _, err := f.p.CommitCorrection(f.ctx, cc); err != nil {
		f.t.Fatal("CommitCorrection of an edit:", err)
	}
	return c.ID
}

// undoEdit undoes the edit id: every instance it edited is at its first
// revision's file again.
func (f *fixture) undoEdit(id, seriesUID string) {
	f.t.Helper()
	ed := f.p.(tenant.Edits)
	now := f.clock.Now()
	if _, err := ed.BeginEditUndo(f.ctx, id, "the series was named rightly", now, f.audit(), nil); err != nil {
		f.t.Fatal("BeginEditUndo:", err)
	}
	if _, err := ed.UndoEdit(f.ctx, tenant.EditUndo{ID: id, Now: now,
		Manifests: map[string]tenant.SHA256{seriesUID: sha256.Sum256([]byte("restored " + seriesUID))}}); err != nil {
		f.t.Fatal("UndoEdit:", err)
	}
}

// TestAnUndoneEditThePeerHoldsIsRefused guards a send of an instance whose
// edit was undone: the undo puts the first revision's file back under the
// same SOP Instance UID, so a peer that took the edited copy and answers
// the send of the restored one Duplicate SOP Instance (0111H, PS3.7 Annex
// C) may still hold the edited copy. The instance is refused with the
// phrase that says so, and the job ends partial, not done; an instance of
// the study never corrected that the peer holds is still a warning. Over
// DIMSE and over STOW-RS, whose Failure Reason carries the same status
// (PS3.18 10.5.3).
func TestAnUndoneEditThePeerHoldsIsRefused(t *testing.T) {
	check := func(t *testing.T, f *fixture, j tenant.Job, edited []string, other string) {
		t.Helper()
		if c := j.Counts; j.State != tenant.JobPartial || c.InstancesRefused != 2 || c.InstancesWarned != 1 {
			t.Fatalf("the send after the undo ended %s %+v, want partial with the 2 restored instances refused and 1 warned", j.State, c)
		}
		got := map[string]tenant.JobFailure{}
		for _, fl := range f.failures(j.ID) {
			got[fl.SOPInstanceUID] = fl
		}
		for _, u := range edited {
			if fl := got[u]; fl.Code != tenant.FailurePeerRefused || fl.PeerStatus != 0x0111 || fl.Detail != detailHeldEarlier {
				t.Errorf("a restored instance the peer holds: %+v, want peer_refused with 0111 and %q", fl, detailHeldEarlier)
			}
		}
		if fl := got[other]; fl.Code != tenant.FailurePeerWarning || fl.PeerStatus != 0x0111 || fl.Detail != detailHeldByPeer {
			t.Errorf("an instance never corrected the peer holds: %+v, want peer_warning with 0111 and %q", fl, detailHeldByPeer)
		}
	}
	setup := func(t *testing.T, f *fixture) (edited []string, other string) {
		t.Helper()
		all := generated(t, 3, 256)
		mr, ct := all[:2], all[2:]
		f.archive("stu-1", seriesFiles{"mr", mr}, seriesFiles{"ct", ct})
		return sortedUIDs(t, mr), uidOf(t, ct[0])
	}
	t.Run("dimse", func(t *testing.T) {
		f := newFixture(t)
		edited, other := setup(t, f)
		id := f.editSeries("mr")
		// The peer stores each instance the first time and answers 0111 after.
		f.addDIMSE("peer", startPeer(t, &dimsePeer{answer: func(_ string, n int) uint16 {
			if n == 0 {
				return 0
			}
			return 0x0111
		}}))
		s := f.start(f.config())
		first := f.createJob("peer", "stu-1")
		if j := f.waitJob(s, first.ID, 30*time.Second, ended); j.State != tenant.JobDone || j.Counts.InstancesSent != 3 {
			t.Fatalf("the send of the edited study ended %s %+v, want done with 3 sent", j.State, j.Counts)
		}
		f.undoEdit(id, f.seriesUID["mr"])
		again := f.createJob("peer", "stu-1")
		check(t, f, f.waitJob(s, again.ID, 30*time.Second, ended), edited, other)
	})
	t.Run("stow", func(t *testing.T) {
		f := newFixture(t)
		f.inst.plain = true
		edited, other := setup(t, f)
		id := f.editSeries("mr")
		f.undoEdit(id, f.seriesUID["mr"])
		peer := &webPeer{answer: func(got []string, _ map[string]int) (int, []byte) {
			failed := map[string]uint16{}
			for _, u := range got {
				failed[u] = 0x0111
			}
			return http.StatusConflict, storeAnswer(nil, nil, failed)
		}}
		f.addStow("pacs", startWebPeer(t, peer), func(s *tenant.Sender) { s.STOW.Authentication, s.STOW.SealedCredential = tenant.StowAuthNone, nil })
		job := f.createJob("pacs", "stu-1")
		check(t, f, f.waitJob(f.start(f.config()), job.ID, 30*time.Second, ended), edited, other)
	})
}

// TestARestoredRevisionTheJobSentIsAWarning guards the other half of the
// rule for an instance whose edit was undone: a job that sent the restored
// first revision records it (an instance never corrected is not recorded),
// so a restarted unit, or a retry of the job, that the peer answers
// Duplicate SOP Instance (0111H, PS3.7 Annex C) for that revision knows the
// peer holds it, and counts it a warning; an instance never corrected is
// still a warning, and a job of another sender knows nothing of it.
func TestARestoredRevisionTheJobSentIsAWarning(t *testing.T) {
	f := newFixture(t)
	all := generated(t, 3, 256)
	mr, ct := all[:2], all[2:]
	f.archive("stu-1", seriesFiles{"mr", mr}, seriesFiles{"ct", ct})
	edited, other := sortedUIDs(t, mr), uidOf(t, ct[0])
	f.undoEdit(f.editSeries("mr"), f.seriesUID["mr"])
	f.addDIMSE("peer", startPeer(t, &dimsePeer{}))
	job := f.createJob("peer", "stu-1")
	j := f.waitJob(f.start(f.config()), job.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone {
		t.Fatalf("the send of the restored study ended %s %+v, want done", j.State, j.Counts)
	}
	revs, _, err := f.p.(tenant.JobRevisions).ListSentRevisions(f.ctx, j.ID, master.Page{Limit: 10})
	if err != nil || len(revs) != 2 || revs[0] != (tenant.JobRevision{SOPInstanceUID: edited[0], Revision: 1}) ||
		revs[1] != (tenant.JobRevision{SOPInstanceUID: edited[1], Revision: 1}) {
		t.Fatalf("the job's record of what it sent: %+v (%v), want the 2 restored instances at revision 1 and nothing else", revs, err)
	}
	if replaced, _, err := f.p.(tenant.JobRevisions).ListJobRevisions(f.ctx, j.ID, master.Page{Limit: 10}); err != nil || len(replaced) != 0 {
		t.Errorf("the job's report of replaced revisions sent: %+v (%v), want none (only revision 2 or later is listed)", replaced, err)
	}
	dup := warned(statusDuplicate)
	for _, run := range []tenant.Job{j, func() tenant.Job { r := j; r.ID, r.RetryOf = "retry-not-run", j.ID; return r }()} {
		u := &unitRun{p: f.p, job: run, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
		if got := u.judgeHeld(dup, edited[0], 1); got.kind != resultWarned || got.detail != detailHeldByPeer {
			t.Errorf("job %s: the repeat of the restored revision it sent: %+v, want a warning with %q", run.ID, got, detailHeldByPeer)
		}
		if got := u.judgeHeld(dup, other, 1); got.kind != resultWarned || got.detail != detailHeldByPeer {
			t.Errorf("job %s: an instance never corrected: %+v, want a warning with %q", run.ID, got, detailHeldByPeer)
		}
	}
	another := j
	another.ID, another.RetryOf, another.Sender = "retry-of-another", j.ID, "another"
	u := &unitRun{p: f.p, job: another, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
	if got := u.judgeHeld(dup, edited[0], 1); got.kind != resultRefused || got.detail != detailHeldEarlier {
		t.Errorf("a job of another sender: %+v, want the restored instance refused with %q", got, detailHeldEarlier)
	}
}

// failingCorrected is a tenant's store whose record of corrected instances
// cannot be read; calls counts the reads asked of it.
type failingCorrected struct {
	tenant.Pipeline
	calls int
}

// EverCorrected fails, as a database that does not answer.
func (s *failingCorrected) EverCorrected(context.Context, []string) (map[string]string, error) {
	s.calls++
	return nil, fault.New(fault.Unavailable, "the database does not answer")
}

// TestAnUnreadCorrectedStateIsRefused guards the fail-closed reading of
// whether an instance was ever corrected: when the read fails, a Duplicate
// SOP Instance answer (0111H, PS3.7 Annex C) to the first revision of the
// instances it asked about is refused with the phrase that says the peer's
// copy may be another revision, never counted held; and the failed read
// is not asked again for each instance of the request (each read waits up
// to the operation timeout).
func TestAnUnreadCorrectedStateIsRefused(t *testing.T) {
	f := newFixture(t)
	store := &failingCorrected{Pipeline: f.p}
	u := &unitRun{p: store, job: tenant.Job{ID: "job-not-there"}, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
	uids := []string{"2.25.71", "2.25.72"}
	u.readCorrected(uids)
	for _, uid := range uids {
		if got := u.judgeHeld(warned(statusDuplicate), uid, 1); got.kind != resultRefused || got.status != statusDuplicate ||
			got.detail != detailHeldEarlier {
			t.Errorf("instance %s, its state unread: %+v, want refused with 0111 and %q", uid, got, detailHeldEarlier)
		}
	}
	if store.calls != 1 {
		t.Errorf("the failed read was asked %d times, want once for the request", store.calls)
	}
}
