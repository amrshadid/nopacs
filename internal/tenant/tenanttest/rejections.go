// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// runRejections runs the tests of rejection notes (tenant.Rejections): a note
// recorded with the commit that archives it, read back by id and in a list,
// its targets by place, the matching and the outcomes the runner records, a
// target that waits for its instance, the one job at a time, the finish, the
// undo and what stops it (a purge), the lookup a re-sent instance is matched
// by, and the bounds a note keeps.
func runRejections(t *testing.T, open OpenEvents) {
	tests := []struct {
		name string
		fn   func(*cenv)
	}{
		{"RejectionRecorded", testRejectionRecorded},
		{"RejectionTargetsPaged", testRejectionTargetsPaged},
		{"RejectionApplies", testRejectionApplies},
		{"RejectionPendingExpires", testRejectionPendingExpires},
		{"RejectionUndo", testRejectionUndo},
		{"RejectionUndoAfterPurge", testRejectionUndoAfterPurge},
		{"RejectionNoteBounds", testRejectionNoteBounds},
		{"RejectionBlocked", testRejectionBlocked},
		{"RejectionDeletesShareSeries", testRejectionDeletesShareSeries},
		{"RejectionPartlyUndone", testRejectionPartlyUndone},
		{"RejectionSeriesNarrowed", testRejectionSeriesNarrowed},
		{"RejectionAudited", testRejectionAudited},
		{"RejectionCallerCertificate", testRejectionCallerCertificate},
		{"RejectionsWaiting", testRejectionsWaiting},
		{"RejectionUntitled", testRejectionUntitled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t, SuiteTenant)
			tt.fn(&cenv{senv: &senv{eenv: &eenv{penv: &penv{env: &env{T: t, s: s, ctx: context.Background()}, p: s}, ev: s}}})
		})
	}
}

// rej returns the store's rejections, failing the test for a store that keeps
// none.
func (e *cenv) rej() tenant.Rejections {
	e.Helper()
	r, ok := e.p.(tenant.Rejections)
	if !ok {
		e.Fatalf("the store %T keeps no rejections", e.p)
	}
	return r
}

// rejectionRef names instance n of series s of study 1 as the archive's
// helper numbers them.
func rejectionRef(s, n int) tenant.RejectionRef {
	return tenant.RejectionRef{StudyUID: uidOf(1, 1), SeriesUID: uidOf(2, 100+s), InstanceUID: uidOf(3, 1000*s+n)}
}

// rejectionWorld is study 1 archived with three series of four instances
// and three notes archived in them, one each: a (series 0, a quality
// rejection naming instances 1 to 3 and one not archived yet), b (series 1,
// a retention rejection naming one instance not archived yet, scope tenant,
// from an API key), c (series 2, a patient-safety note an unlisted caller
// sent, ignored).
type rejectionWorld struct {
	arch    archived
	a, b, c tenant.Rejection
}

// seriesPath returns the labels of series s of study 1.
func seriesPath(s int) label.Path {
	return label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100+s)}
}

// commitNotes commits series s of a again with the notes, as the archive step
// run again does: its instances are confirmed already, so only the notes are
// new. It returns the commit's answer.
func (e *cenv) commitNotes(a archived, s int, notes []tenant.RejectionNote) (tenant.Series, error) {
	e.Helper()
	r := a.r
	seriesUID := uidOf(2, 100+s)
	p := seriesPath(s)
	c := tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesUID, PatientLabel: p.Patient, StudyLabel: p.Study,
		SeriesLabel: p.Series, Storage: "store", ManifestSHA256: sum(s), At: r.StepTime, Notes: notes}
	for _, f := range a.files[s*4 : (s+1)*4] {
		key, err := layout.InstanceKey(p, f.SOPInstanceUID)
		e.ok("InstanceKey", err)
		c.Instances = append(c.Instances, tenant.ConfirmedInstance{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size, Size: f.Size,
			ArchivedSHA256: f.SHA256})
	}
	return e.p.CommitSeries(e.ctx, c)
}

// note returns a note of series s whose own instance is instance 0 of the
// series, with the targets given.
func (e *cenv) note(s, sec int, title tenant.RejectionTitle, targets ...tenant.RejectionRef) tenant.RejectionNote {
	return tenant.RejectionNote{ID: e.newID(sec), SOPInstanceUID: uidOf(3, 1000*s), Title: title,
		Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"},
		Scope:  tenant.ScopeReceiver, BeforeStorage: 30 * time.Minute, Targets: targets}
}

// rejectionWorld makes the world described at rejectionWorld.
func (e *cenv) rejectionWorld() rejectionWorld { return e.rejectionWorldOf(true) }

// rejectionWorldOf is rejectionWorld with the reception ended or, with
// finished false, still archived (so a commit may be made again).
func (e *cenv) rejectionWorldOf(finished bool) rejectionWorld {
	e.Helper()
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 3, 4, 0, at(0), "stu-1")
	na := e.note(0, 10, tenant.TitleQuality, rejectionRef(0, 1), rejectionRef(0, 2), rejectionRef(0, 3), rejectionRef(0, 5000))
	na.Modifiers = []string{"DCM:111207", "DCM:111208"}
	nb := e.note(1, 20, tenant.TitleRetention, tenant.RejectionRef{StudyUID: uidOf(1, 1), SeriesUID: uidOf(2, 101), InstanceUID: uidOf(3, 6000)})
	nb.Caller = tenant.Caller{KeyID: "K1234567890a", Address: "192.0.2.8:40000"}
	nb.Scope, nb.BeforeStorage = tenant.ScopeTenant, time.Hour
	nc := e.note(2, 30, tenant.TitlePatientSafety, rejectionRef(2, 1))
	refused := e.audit()
	nc.Ignored, nc.Audit = tenant.IgnoredCaller, &refused
	for i, n := range []tenant.RejectionNote{na, nb, nc} {
		_, err := e.commitNotes(a, i, []tenant.RejectionNote{n})
		e.ok(fmt.Sprintf("CommitSeries with note %d", i), err)
	}
	if finished {
		e.finish(a)
	}
	read := func(n tenant.RejectionNote) tenant.Rejection {
		r, err := e.rej().Rejection(e.ctx, n.ID)
		e.ok("Rejection", err)
		return r
	}
	return rejectionWorld{arch: a, a: read(na), b: read(nb), c: read(nc)}
}

// wantRejectionCounts fails unless the rejection holds exactly these counts of
// targets by outcome ("" for undecided).
func (e *cenv) wantRejectionCounts(what string, id string, want map[tenant.RejectionOutcome]int64) tenant.Rejection {
	e.Helper()
	r, err := e.rej().Rejection(e.ctx, id)
	e.ok("Rejection", err)
	got := map[tenant.RejectionOutcome]int64{}
	for o, n := range r.Counts {
		if n > 0 {
			got[o] = n
		}
	}
	if len(got) != len(want) {
		e.Fatalf("%s: the counts are %v, want %v", what, got, want)
	}
	for o, n := range want {
		if got[o] != n {
			e.Fatalf("%s: the counts are %v, want %v", what, got, want)
		}
	}
	return r
}

// rejectionEvents returns the payloads of the rejection events of one type.
func (e *cenv) rejectionEvents(typ tenant.EventType) []*tenant.RejectionChanged {
	e.Helper()
	all, _ := e.readAll("", 1000, typ)
	var out []*tenant.RejectionChanged
	for _, ev := range all {
		if p, ok := ev.Payload.(*tenant.RejectionChanged); ok {
			out = append(out, p)
		}
	}
	return out
}

// rejectionDelete prepares and publishes the delete of one target a
// rejection makes at second s, with the origin the runner gives it.
func (e *cenv) rejectionDelete(r tenant.Rejection, target tenant.CorrectionTarget, ords []int, s int) tenant.Correction {
	e.Helper()
	p, err := e.p.PreviewDelete(e.ctx, target, at(s))
	e.ok("PreviewDelete", err)
	c, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(s), Kind: record.KindDelete, Target: target,
		Reason: "rejected: " + string(r.Title), Confirm: p.Confirm, Now: at(s + 1),
		Rejection: &tenant.RejectionOrigin{ID: r.ID, Ords: ords, ManualPurge: r.Title.ManualPurge()}}, e.audit(), nil)
	e.ok("PrepareCorrection of a rejection's delete", err)
	if !made || c.State != record.StatePrepared || c.RejectionID != r.ID || c.ManualPurge != r.Title.ManualPurge() {
		e.Fatalf("a rejection's delete is %+v (made %v), want prepared with the rejection's id %s", c, made, r.ID)
	}
	return e.commit(c.ID, s+2, nil)
}

// instanceTarget returns the target of one instance of series s.
func instanceTarget(s int, uid string) tenant.CorrectionTarget {
	p := seriesPath(s)
	return tenant.CorrectionTarget{Patient: p.Patient, Study: p.Study, Series: p.Series, Instance: uid}
}

// testRejectionRecorded guards what a commit writes of a note: every field
// of the rejection reads back by its id (title, modifiers in order, the
// archived UIDs, receiver, reception, caller by AE title or by key, scope,
// the wait's end, the study label, the note's place in the catalog), its
// targets are all undecided, the list answers newest first across pages with
// no id twice, an ignored note is recorded as ignored with its reason, each
// note has its event without a UID, an id no rejection has is NotFound, and a
// note committed again changes nothing.
func testRejectionRecorded(e *cenv) {
	w := e.rejectionWorldOf(false)
	a, b, c := w.a, w.b, w.c
	if a.Title != tenant.TitleQuality || !slices.Equal(a.Modifiers, []string{"DCM:111207", "DCM:111208"}) ||
		a.NoteInstanceUID != uidOf(3, 0) || a.NoteSeriesUID != uidOf(2, 100) || a.NoteStudyUID != uidOf(1, 1) ||
		a.Receiver != "recv" || a.ReceptionID != w.arch.r.ID || a.Caller.CallingAETitle != "SCANNER1" ||
		a.Caller.Address != "192.0.2.7:51234" || a.Caller.KeyID != "" || a.Scope != tenant.ScopeReceiver ||
		a.State != tenant.RejectionApplying || a.IgnoredReason != "" || a.JobID != "" || a.NoteCorrection != "" ||
		a.StudyLabel != "stu-1" || a.NotePath != seriesPath(0) || len(a.Corrections) != 0 {
		e.Fatalf("rejection a reads back as %+v", a)
	}
	if a.Received.IsZero() || !a.Received.Equal(w.arch.r.StepTime) || !a.Changed.Equal(a.Received) || !a.PendingUntil.Equal(a.Received.Add(30*time.Minute)) {
		e.Fatalf("rejection a's times are %v, %v and %v; want received at the commit, a wait of 30 minutes", a.Received, a.Changed, a.PendingUntil)
	}
	if a.Total() != 4 || a.Counts[tenant.RejectionUndecided] != 4 {
		e.Fatalf("rejection a counts %v, want four targets undecided", a.Counts)
	}
	if b.Title != tenant.TitleRetention || b.Scope != tenant.ScopeTenant || b.Caller.KeyID != "K1234567890a" || b.Caller.CallingAETitle != "" ||
		b.Caller.Address != "192.0.2.8:40000" || len(b.Modifiers) != 0 || !b.PendingUntil.Equal(b.Received.Add(time.Hour)) || b.Total() != 1 {
		e.Fatalf("rejection b reads back as %+v", b)
	}
	if c.State != tenant.RejectionIgnored || c.IgnoredReason != tenant.IgnoredCaller || c.Title != tenant.TitlePatientSafety || c.Total() != 1 {
		e.Fatalf("an ignored note reads back as %+v, want state ignored with its reason", c)
	}

	listed := allPages(e.penv, 1, func(pg master.Page) ([]tenant.Rejection, string, error) { return e.rej().ListRejections(e.ctx, pg) })
	if len(listed) != 3 || listed[0].ID != c.ID || listed[1].ID != b.ID || listed[2].ID != a.ID {
		var ids []string
		for _, r := range listed {
			ids = append(ids, r.ID)
		}
		e.Fatalf("the list is %v, want newest first: %s, %s, %s", ids, c.ID, b.ID, a.ID)
	}
	if listed[2].Total() != 4 || listed[2].NotePath != seriesPath(0) || listed[0].IgnoredReason != tenant.IgnoredCaller {
		e.Fatalf("a listed rejection is %+v, want counts, place and reason as a read gives", listed[2])
	}
	whole, next, err := e.rej().ListRejections(e.ctx, master.Page{Limit: 10})
	e.ok("ListRejections", err)
	if len(whole) != 3 || next != "" {
		e.Fatalf("a page of ten holds %d rejections with cursor %q, want 3 and none", len(whole), next)
	}
	_, _, err = e.rej().ListRejections(e.ctx, master.Page{Limit: 0})
	e.wantKind("ListRejections, limit 0", err, fault.Invalid)
	_, _, err = e.rej().ListRejections(e.ctx, master.Page{Limit: 5, Cursor: "%%%not-a-cursor"})
	e.wantKind("ListRejections, garbage cursor", err, fault.Invalid)
	_, err = e.rej().Rejection(e.ctx, e.newID(900))
	e.wantKind("Rejection, an id no rejection has", err, fault.NotFound)
	_, err = e.rej().Rejection(e.ctx, "not-an-id")
	e.wantKind("Rejection, an id of another form", err, fault.NotFound)

	got := e.rejectionEvents(tenant.EventRejectionReceived)
	if len(got) != 2 || got[0].Rejection != a.ID || got[1].Rejection != b.ID || got[0].Title != tenant.TitleQuality ||
		got[0].Receiver != "recv" || got[0].StudyLabel != "stu-1" || got[0].State != tenant.RejectionApplying || len(got[0].Counts) != 0 {
		e.Fatalf("the received events are %+v, want one each for the notes of a and b, in order, with no counts of undecided targets", got)
	}
	ign := e.rejectionEvents(tenant.EventRejectionIgnored)
	if len(ign) != 1 || ign[0].Rejection != c.ID || ign[0].State != tenant.RejectionIgnored || ign[0].Ignored != tenant.IgnoredCaller {
		e.Fatalf("the ignored events are %+v, want one for c with its reason", ign)
	}

	// The archive step run again records nothing twice.
	_, err = e.commitNotes(w.arch, 0, []tenant.RejectionNote{{ID: e.newID(40), SOPInstanceUID: uidOf(3, 0), Title: tenant.TitleWorklist,
		Caller: tenant.Caller{CallingAETitle: "OTHER"}, Scope: tenant.ScopeTenant, Targets: []tenant.RejectionRef{rejectionRef(0, 2)}}})
	e.ok("CommitSeries with the same note instance again", err)
	again, err := e.rej().Rejection(e.ctx, a.ID)
	e.ok("Rejection", err)
	if again.Title != tenant.TitleQuality || again.Total() != 4 || !again.Changed.Equal(a.Changed) {
		e.Fatalf("a note's instance committed again rewrote its rejection: %+v", again)
	}
	if all, _, err := e.rej().ListRejections(e.ctx, master.Page{Limit: 10}); err != nil || len(all) != 3 {
		e.Fatalf("after a second commit the list holds %d rejections (%v), want 3", len(all), err)
	}
	if n := len(e.rejectionEvents(tenant.EventRejectionReceived)); n != 2 {
		e.Fatalf("a second commit made %d received events in all, want 2", n)
	}
}

// testRejectionTargetsPaged guards the targets' reads: in the note's order
// from place 1 with the archive's UIDs, an undecided outcome and no
// correction; a page after a place; the bounds of a page; an id no rejection
// has NotFound.
func testRejectionTargetsPaged(e *cenv) {
	w := e.rejectionWorld()
	all, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 0, 1000)
	e.ok("RejectionTargets", err)
	if len(all) != 4 {
		e.Fatalf("%d targets, want 4", len(all))
	}
	for i, tgt := range all {
		want := rejectionRef(0, i+1)
		if i == 3 {
			want = rejectionRef(0, 5000)
		}
		if tgt.Ord != i+1 || tgt.Ref != want || tgt.Outcome != tenant.RejectionUndecided || tgt.Correction != "" || tgt.Path != (label.Path{}) {
			e.Fatalf("target %d is %+v, want place %d, %+v, undecided", i, tgt, i+1, want)
		}
	}
	rest, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 2, 1)
	e.ok("RejectionTargets after 2", err)
	if len(rest) != 1 || rest[0].Ord != 3 || rest[0].Ref != rejectionRef(0, 3) {
		e.Fatalf("the page after place 2 of one is %+v, want place 3", rest)
	}
	if none, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 4, 10); err != nil || len(none) != 0 {
		e.Fatalf("the page after the last place is %+v (%v), want none", none, err)
	}
	_, err = e.rej().RejectionTargets(e.ctx, w.a.ID, 0, 0)
	e.wantKind("RejectionTargets, limit 0", err, fault.Invalid)
	_, err = e.rej().RejectionTargets(e.ctx, w.a.ID, 0, tenant.MaxRejectionTargetPage+1)
	e.wantKind("RejectionTargets, limit 1001", err, fault.Invalid)
	_, err = e.rej().RejectionTargets(e.ctx, w.a.ID, -1, 10)
	e.wantKind("RejectionTargets, place -1", err, fault.Invalid)
	_, err = e.rej().RejectionTargets(e.ctx, e.newID(900), 0, 10)
	e.wantKind("RejectionTargets, an id no rejection has", err, fault.NotFound)
}

// applyRejectionA works rejection a as the runner does and returns the
// deletes it made, the first of an instance archived and the second of the
// instance that was not archived when the note came: the job started (once,
// and refused to a second rejection), the targets matched, one held, one of
// another study, one pending and then archived, two deleted and settled as
// applied, and the rejection finished.
func (e *cenv) applyRejectionA(w rejectionWorld) (first, second tenant.Correction) {
	e.Helper()
	todo, err := e.rej().RejectionsToApply(e.ctx, 10)
	e.ok("RejectionsToApply", err)
	if len(todo) != 2 || todo[0].ID != w.a.ID || todo[1].ID != w.b.ID {
		e.Fatalf("the rejections to apply are %d, want a then b (the ignored c is none)", len(todo))
	}
	_, err = e.rej().RejectionsToApply(e.ctx, 0)
	e.wantKind("RejectionsToApply, limit 0", err, fault.Invalid)
	started, err := e.rej().StartRejection(e.ctx, w.a.ID, at(300))
	e.ok("StartRejection", err)
	if started.JobID != w.a.ID || started.State != tenant.RejectionApplying {
		e.Fatalf("a started rejection is %+v, want its job named by its id", started)
	}
	job, err := e.p.Job(e.ctx, w.a.ID)
	e.ok("Job", err)
	if job.Kind != tenant.JobRejection || job.State.Ended() || job.Counts.Instances != 4 {
		e.Fatalf("the rejection's job is %+v, want a rejection job running over 4 targets", job)
	}
	again, err := e.rej().StartRejection(e.ctx, w.a.ID, at(301))
	e.ok("StartRejection again", err)
	if again.JobID != w.a.ID {
		e.Fatalf("a start run again answers job %q, want %q", again.JobID, w.a.ID)
	}
	_, err = e.rej().StartRejection(e.ctx, w.b.ID, at(302))
	e.wantKind("StartRejection of a second rejection while the first's job runs", err, fault.Precondition)
	if _, err := e.rej().StartRejection(e.ctx, e.newID(900), at(302)); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("StartRejection of an id no rejection has: %v", err)
	}
	if ign, err := e.rej().StartRejection(e.ctx, w.c.ID, at(302)); err != nil || ign.State != tenant.RejectionIgnored || ign.JobID != "" {
		e.Fatalf("StartRejection of an ignored rejection answers %+v (%v), want it as it is, with no job", ign, err)
	}

	ms, err := e.rej().MatchRejectionTargets(e.ctx, w.a.ID)
	e.ok("MatchRejectionTargets", err)
	if len(ms) != 4 {
		e.Fatalf("%d matches, want 4", len(ms))
	}
	for i, m := range ms[:3] {
		if m.Target.Ord != i+1 || !m.Found || m.StudyUID != uidOf(1, 1) || m.SeriesUID != uidOf(2, 100) || m.Path != seriesPath(0) ||
			m.Receiver != "recv" || m.SeriesInstances != 4 {
			e.Fatalf("match %d is %+v, want the instance found in series 0 through recv, which holds 4", i, m)
		}
	}
	if ms[3].Found || ms[3].Target.Ord != 4 || ms[3].Target.Ref != rejectionRef(0, 5000) {
		e.Fatalf("the match of an instance not archived is %+v, want not found", ms[3])
	}

	dec := func(ord int, o tenant.RejectionOutcome) tenant.RejectionDecision {
		d := tenant.RejectionDecision{Ord: ord, Outcome: o, Path: seriesPath(0)}
		if o == tenant.RejectionPending {
			d.Path = label.Path{} // an instance not archived has no series yet
		}
		return d
	}
	e.ok("DecideRejectionTargets", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{dec(4, tenant.RejectionPending),
		dec(2, tenant.RejectionHeld), dec(3, tenant.RejectionOtherStudy)}, at(310)))
	e.wantKind("DecideRejectionTargets, no outcome", e.rej().DecideRejectionTargets(e.ctx, w.a.ID,
		[]tenant.RejectionDecision{{Ord: 1}}, at(311)), fault.Precondition)
	e.wantKind("DecideRejectionTargets, undone by hand", e.rej().DecideRejectionTargets(e.ctx, w.a.ID,
		[]tenant.RejectionDecision{dec(1, tenant.RejectionTargetUndone)}, at(311)), fault.Precondition)
	// A target decided keeps its first outcome.
	e.ok("DecideRejectionTargets again", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{dec(2, tenant.RejectionTargetApplied),
		dec(4, tenant.RejectionPending)}, at(312)))
	e.wantRejectionCounts("after the decisions", w.a.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionUndecided: 1, tenant.RejectionPending: 1,
		tenant.RejectionHeld: 1, tenant.RejectionOtherStudy: 1})
	if n, err := e.rej().PendingRejectionTargets(e.ctx); err != nil || n != 1 {
		e.Fatalf("PendingRejectionTargets = %d (%v), want 1", n, err)
	}
	tg, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 1, 3)
	e.ok("RejectionTargets", err)
	if tg[0].Outcome != tenant.RejectionHeld || tg[0].Path != seriesPath(0) || tg[1].Outcome != tenant.RejectionOtherStudy ||
		tg[2].Outcome != tenant.RejectionPending || tg[2].Path != (label.Path{}) {
		e.Fatalf("the decided targets read back as %+v", tg)
	}

	// Instance 1 is hidden by a delete the note made; its target is settled
	// from that delete's state.
	first = e.rejectionDelete(w.a, instanceTarget(0, uidOf(3, 1)), []int{1}, 320)
	if !first.PurgeAfter.Equal(tenant.ManualPurgeAfter) {
		e.Fatalf("a quality rejection's delete is purgeable after %v, want only a person's purge (%v)", first.PurgeAfter, tenant.ManualPurgeAfter)
	}
	if left, err := e.rej().MatchRejectionTargets(e.ctx, w.a.ID); err != nil || len(left) != 1 || left[0].Target.Ord != 4 || left[0].Found {
		e.Fatalf("after the first delete the matches are %+v (%v), want only the target not archived", left, err)
	}
	if n, err := e.rej().SettleRejectionTargets(e.ctx, w.a.ID, at(330)); err != nil || n != 1 {
		e.Fatalf("SettleRejectionTargets = %d (%v), want 1", n, err)
	}
	if n, err := e.rej().SettleRejectionTargets(e.ctx, w.a.ID, at(331)); err != nil || n != 0 {
		e.Fatalf("SettleRejectionTargets again = %d (%v), want 0", n, err)
	}
	r := e.wantRejectionCounts("after the first delete", w.a.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionTargetApplied: 1,
		tenant.RejectionPending: 1, tenant.RejectionHeld: 1, tenant.RejectionOtherStudy: 1})
	if !slices.Equal(r.Corrections, []string{first.ID}) {
		e.Fatalf("the rejection's corrections are %v, want [%s]", r.Corrections, first.ID)
	}
	if t1, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 0, 1); err != nil || t1[0].Outcome != tenant.RejectionTargetApplied ||
		t1[0].Correction != first.ID || t1[0].Path != seriesPath(0) {
		e.Fatalf("target 1 reads back as %+v (%v), want applied by %s", t1, err, first.ID)
	}

	// The instance a target waited for arrives: it is matched as found, and
	// the delete that hides it settles the target as applied.
	e.finish(e.archive("recv", 1, 1, 1, 5000, at(200), "stu-1"))
	ms, err = e.rej().MatchRejectionTargets(e.ctx, w.a.ID)
	e.ok("MatchRejectionTargets after the arrival", err)
	if len(ms) != 1 || !ms[0].Found || ms[0].Target.Ord != 4 || ms[0].Target.Outcome != tenant.RejectionPending || ms[0].Path != seriesPath(0) ||
		ms[0].SeriesInstances != 4 {
		e.Fatalf("after the arrival the matches are %+v, want the pending target found in a series that shows 4 (3 left and the arrival)", ms)
	}
	second = e.rejectionDelete(w.a, instanceTarget(0, uidOf(3, 5000)), []int{4}, 340)
	if n, err := e.rej().SettleRejectionTargets(e.ctx, w.a.ID, at(350)); err != nil || n != 1 {
		e.Fatalf("SettleRejectionTargets after the second delete = %d (%v), want 1", n, err)
	}
	r = e.wantRejectionCounts("after the arrival", w.a.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionTargetApplied: 2, tenant.RejectionHeld: 1,
		tenant.RejectionOtherStudy: 1})
	if !slices.Equal(r.Corrections, []string{first.ID, second.ID}) {
		e.Fatalf("the rejection's corrections are %v, want [%s %s]", r.Corrections, first.ID, second.ID)
	}
	if n, err := e.rej().PendingRejectionTargets(e.ctx); err != nil || n != 0 {
		e.Fatalf("PendingRejectionTargets after the arrival = %d (%v), want 0", n, err)
	}
	return first, second
}

// testRejectionApplies guards a rejection's life from start to finish at the
// port, as applyRejectionA works it, and then: finishing ends the job and
// writes the entry given, with its event; finishing again answers the
// rejection as it is and writes no second entry; a rejection decided is no
// longer to apply; and a withdrawal finds the delete of each applied target
// by RejectionDeletesOf (never a held, undecided or ignored one).
func testRejectionApplies(e *cenv) {
	w := e.rejectionWorld()
	first, second := e.applyRejectionA(w)
	audit := e.audit()
	audit.Method = "dimse.Rejection"
	fin, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(400), &audit)
	e.ok("FinishRejection", err)
	if fin.State != tenant.RejectionApplied || !fin.Changed.Equal(at(400)) || fin.JobID != w.a.ID {
		e.Fatalf("a finished rejection is %+v, want applied at 400", fin)
	}
	if !e.auditIDs()[audit.ID] {
		e.Fatal("FinishRejection wrote no audit entry")
	}
	job, err := e.p.Job(e.ctx, w.a.ID)
	e.ok("Job", err)
	if !job.State.Ended() || job.Counts.InstancesSent != 2 || job.Counts.InstancesRefused != 2 {
		e.Fatalf("the finished job is %+v, want ended with 2 hidden and 2 refused", job)
	}
	ev := e.rejectionEvents(tenant.EventRejectionApplied)
	if len(ev) != 1 || ev[0].Rejection != w.a.ID || ev[0].State != tenant.RejectionApplied || ev[0].Counts[tenant.RejectionTargetApplied] != 2 ||
		ev[0].Counts[tenant.RejectionHeld] != 1 || ev[0].Counts[tenant.RejectionOtherStudy] != 1 || len(ev[0].Counts) != 3 {
		e.Fatalf("the applied events are %+v, want one with 2 applied, 1 held and 1 other_study", ev)
	}
	second2 := e.audit()
	same, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(500), &second2)
	e.ok("FinishRejection again", err)
	if same.State != tenant.RejectionApplied || !same.Changed.Equal(at(400)) || e.auditIDs()[second2.ID] {
		e.Fatalf("a finish run again answers %+v and wrote an entry %v; want the rejection as it is and none", same, e.auditIDs()[second2.ID])
	}
	if n := len(e.rejectionEvents(tenant.EventRejectionApplied)); n != 1 {
		e.Fatalf("a finish run again made an event: %d in all, want 1", n)
	}
	todo, err := e.rej().RejectionsToApply(e.ctx, 10)
	e.ok("RejectionsToApply", err)
	if len(todo) != 1 || todo[0].ID != w.b.ID {
		e.Fatalf("after a is applied the rejections to apply are %d, want only b", len(todo))
	}

	// What a withdrawal note finds of the instances it names: the delete
	// of each applied target, newest first, never one held or undecided.
	want := []tenant.RejectionDelete{
		{Rejection: w.a.ID, Receiver: "recv", StudyUID: uidOf(1, 1), InstanceUID: uidOf(3, 5000), Correction: second.ID, Covers: 1},
		{Rejection: w.a.ID, Receiver: "recv", StudyUID: uidOf(1, 1), InstanceUID: uidOf(3, 1), Correction: first.ID, Covers: 1}}
	if got := e.deletesOf(uidOf(3, 1), uidOf(3, 5000), uidOf(3, 2)); !slices.Equal(got, want) {
		e.Fatalf("the deletes of three instances a names are %+v, want %+v", got, want)
	}
	if got := e.deletesOf(uidOf(3, 6000), uidOf(3, 2001), uidOf(3, 7), uidOf(3, 0)); len(got) != 0 {
		e.Fatalf("the deletes of an instance b names undecided, one only an ignored note names, one no note names and a note's own are %+v, want none", got)
	}
	if got := e.deletesOf(); got != nil {
		e.Fatalf("RejectionDeletesOf nothing = %v, want none", got)
	}
	many := make([]string, tenant.MaxDeletedProbe+1)
	for i := range many {
		many[i] = uidOf(3, 20000+i)
	}
	_, err = e.rej().RejectionDeletesOf(e.ctx, many)
	e.wantKind("RejectionDeletesOf, more than the probe holds", err, fault.Invalid)
	// A delete the note made is a delete: what it hid is deleted for a reader
	// of the catalog's deleted rows too.
	if m := e.matches(tenant.DeletedProbe{Patient: "pat-01", StudyUID: uidOf(1, 1), Instances: []string{uidOf(3, 1), uidOf(3, 5000), uidOf(3, 2)}}); m.Patient != "" ||
		m.Of(uidOf(2, 100), uidOf(3, 1)) != first.ID || m.Of(uidOf(2, 100), uidOf(3, 5000)) != second.ID || m.Of(uidOf(2, 100), uidOf(3, 2)) != "" {
		e.Fatalf("the deleted rows match %+v, want the two instances the note hid, by their deletes, and not the held one", m)
	}
}

// testRejectionPendingExpires guards the wait of a target not archived yet:
// the target stays pending (and counted so) until the rejection's
// PendingUntil, and only then is not_found, with the rejection's event, the
// job's refusal, and the pending count back to zero; a note's rejection
// whose target never arrives is then finished; and the job of one rejection
// ended lets the next start.
func testRejectionPendingExpires(e *cenv) {
	w := e.rejectionWorld()
	e.applyRejectionA(w)
	audit := e.audit()
	_, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(400), &audit)
	e.ok("FinishRejection of a", err)

	b, err := e.rej().StartRejection(e.ctx, w.b.ID, at(410))
	e.ok("StartRejection of b after a's job ended", err)
	if b.JobID != w.b.ID {
		e.Fatalf("b started with job %q, want %q", b.JobID, w.b.ID)
	}
	ms, err := e.rej().MatchRejectionTargets(e.ctx, w.b.ID)
	e.ok("MatchRejectionTargets", err)
	if len(ms) != 1 || ms[0].Found {
		e.Fatalf("b's matches are %+v, want its one instance not found", ms)
	}
	e.ok("DecideRejectionTargets", e.rej().DecideRejectionTargets(e.ctx, w.b.ID,
		[]tenant.RejectionDecision{{Ord: 1, Outcome: tenant.RejectionPending}}, at(411)))
	if n, err := e.rej().PendingRejectionTargets(e.ctx); err != nil || n != 1 {
		e.Fatalf("PendingRejectionTargets = %d (%v), want 1", n, err)
	}
	if gone, err := e.rej().ExpireRejectionTargets(e.ctx, w.b.PendingUntil.Add(-time.Second)); err != nil || len(gone) != 0 {
		e.Fatalf("expiring a second before the wait ends gave %+v (%v), want none", gone, err)
	}
	e.wantRejectionCounts("before the wait ends", w.b.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionPending: 1})
	gone, err := e.rej().ExpireRejectionTargets(e.ctx, w.b.PendingUntil)
	e.ok("ExpireRejectionTargets", err)
	if len(gone) != 1 || gone[0].ID != w.b.ID || gone[0].Counts[tenant.RejectionNotFound] != 1 || gone[0].Counts[tenant.RejectionPending] != 0 ||
		!gone[0].Changed.Equal(w.b.PendingUntil) {
		e.Fatalf("expiring at the wait's end gave %+v, want b with its target not_found", gone)
	}
	e.wantRejectionCounts("after the wait", w.b.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionNotFound: 1})
	ev := e.rejectionEvents(tenant.EventRejectionExpired)
	if len(ev) != 1 || ev[0].Rejection != w.b.ID || ev[0].Counts[tenant.RejectionNotFound] != 1 || ev[0].State != tenant.RejectionApplying {
		e.Fatalf("the expired events are %+v, want one for b", ev)
	}
	if again, err := e.rej().ExpireRejectionTargets(e.ctx, w.b.PendingUntil.Add(time.Hour)); err != nil || len(again) != 0 {
		e.Fatalf("expiring again gave %+v (%v), want none", again, err)
	}
	if n, err := e.rej().PendingRejectionTargets(e.ctx); err != nil || n != 0 {
		e.Fatalf("PendingRejectionTargets after the wait = %d (%v), want 0", n, err)
	}
	job, err := e.p.Job(e.ctx, w.b.ID)
	e.ok("Job", err)
	if job.Counts.InstancesRefused != 1 {
		e.Fatalf("b's job counts %+v, want one refused", job.Counts)
	}
	fin, err := e.rej().FinishRejection(e.ctx, w.b.ID, "", at(500), nil)
	e.ok("FinishRejection of b", err)
	if fin.State != tenant.RejectionApplied {
		e.Fatalf("b finished as %s, want applied", fin.State)
	}
	// A rejection finished as ignored (its policy gone) ends its job as failed
	// with the reason.
	if ended, err := e.p.Job(e.ctx, w.b.ID); err != nil || !ended.State.Ended() {
		e.Fatalf("b's job after the finish is %+v (%v), want ended", ended, err)
	}
}

// testRejectionUndo guards the undo: refused while one of the rejection's
// deletes still stands (the delete's own undo comes first), then every
// target whose delete was undone is undone, the ones refused stay as they
// were and a pending one that never arrived is not_found; the hidden rows
// are back; the withdrawn event is written; an undo asked again answers the
// rejection as it is; an ignored rejection and an id no rejection has are
// refused with their kinds; a rejection never started is undone too.
func testRejectionUndo(e *cenv) {
	w := e.rejectionWorld()
	before := e.totals()
	first, second := e.applyRejectionA(w)
	audit := e.audit()
	_, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(400), &audit)
	e.ok("FinishRejection", err)
	if got := e.totals(); got.Instances != before.Instances+1-2 {
		e.Fatalf("after the two deletes the catalog totals %+v, want two instances fewer than %+v with the one that arrived", got, before)
	}

	_, err = e.rej().UndoneRejection(e.ctx, w.a.ID, at(500), nil, nil)
	e.wantKind("UndoneRejection with deletes standing", err, fault.Precondition)
	e.wantRejectionCounts("after a refused undo", w.a.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionTargetApplied: 2, tenant.RejectionHeld: 1,
		tenant.RejectionOtherStudy: 1})
	for i, id := range []string{first.ID, second.ID} {
		_, err := e.p.UndoCorrection(e.ctx, id, "the wrong rejection", at(600+i), e.audit(), nil)
		e.ok("UndoCorrection", err)
	}
	undone, err := e.rej().UndoneRejection(e.ctx, w.a.ID, at(700), nil, nil)
	e.ok("UndoneRejection", err)
	if undone.State != tenant.RejectionUndone || !undone.Changed.Equal(at(700)) || undone.Counts[tenant.RejectionTargetUndone] != 2 ||
		undone.Counts[tenant.RejectionHeld] != 1 || undone.Counts[tenant.RejectionOtherStudy] != 1 || undone.Counts[tenant.RejectionTargetApplied] != 0 ||
		!slices.Equal(undone.Corrections, []string{first.ID, second.ID}) {
		e.Fatalf("an undone rejection is %+v", undone)
	}
	tg, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 0, 10)
	e.ok("RejectionTargets", err)
	want := []tenant.RejectionOutcome{tenant.RejectionTargetUndone, tenant.RejectionHeld, tenant.RejectionOtherStudy, tenant.RejectionTargetUndone}
	for i, tgt := range tg {
		if tgt.Outcome != want[i] {
			e.Fatalf("after the undo target %d is %s, want %s", tgt.Ord, tgt.Outcome, want[i])
		}
	}
	if got := e.totals(); got.Instances != before.Instances+1 {
		e.Fatalf("after the undo the catalog totals %+v, want the instances shown again, one more than %+v", got, before)
	}
	ev := e.rejectionEvents(tenant.EventRejectionWithdrawn)
	if len(ev) != 1 || ev[0].Rejection != w.a.ID || ev[0].State != tenant.RejectionUndone || ev[0].Counts[tenant.RejectionTargetUndone] != 2 {
		e.Fatalf("the withdrawn events are %+v, want one for a", ev)
	}
	again, err := e.rej().UndoneRejection(e.ctx, w.a.ID, at(800), nil, nil)
	e.ok("UndoneRejection again", err)
	if again.State != tenant.RejectionUndone || !again.Changed.Equal(at(700)) || len(e.rejectionEvents(tenant.EventRejectionWithdrawn)) != 1 {
		e.Fatalf("an undo asked again answers %+v, want the rejection as it was undone, with no second event", again)
	}
	if got := e.deletesOf(uidOf(3, 1), uidOf(3, 5000)); len(got) != 0 {
		e.Fatalf("an undone rejection's deletes are found by RejectionDeletesOf: %+v", got)
	}
	if todo, err := e.rej().RejectionsToApply(e.ctx, 10); err != nil || len(todo) != 1 || todo[0].ID != w.b.ID {
		e.Fatalf("after the undo %d rejections are to apply (%v), want only b", len(todo), err)
	}

	_, err = e.rej().UndoneRejection(e.ctx, w.c.ID, at(800), nil, nil)
	e.wantKind("UndoneRejection of an ignored rejection", err, fault.Precondition)
	_, err = e.rej().UndoneRejection(e.ctx, e.newID(900), at(800), nil, nil)
	e.wantKind("UndoneRejection of an id no rejection has", err, fault.NotFound)
	b, err := e.rej().UndoneRejection(e.ctx, w.b.ID, at(810), nil, nil)
	e.ok("UndoneRejection of a rejection never started", err)
	if b.State != tenant.RejectionUndone || b.Counts[tenant.RejectionNotFound] != 1 || b.Counts[tenant.RejectionUndecided] != 0 || b.JobID != "" {
		e.Fatalf("an undone rejection never started is %+v, want its undecided target not_found and no job", b)
	}
}

// testRejectionUndoAfterPurge guards that what a person purged cannot be
// undone: a quality rejection's delete waits for a person's purge, and once
// purged neither its own undo nor the rejection's is allowed (Precondition),
// and the rejection stays applied.
func testRejectionUndoAfterPurge(e *cenv) {
	w := e.rejectionWorld()
	first, second := e.applyRejectionA(w)
	audit := e.audit()
	_, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(400), &audit)
	e.ok("FinishRejection", err)

	// Not before a person asks: the delete is not due, whatever the clock.
	century := at(0).Add(100 * 365 * 24 * time.Hour)
	due, err := e.p.DueCorrections(e.ctx, century, 10)
	e.ok("DueCorrections", err)
	for _, o := range due {
		if o.ID == first.ID || o.ID == second.ID {
			e.Fatalf("a quality rejection's delete is due for purge at a clock a century on: %+v", o)
		}
	}
	_, err = e.p.StartPurge(e.ctx, first.ID, century, nil, nil)
	e.wantKind("the server's purge of a rejection's delete", err, fault.Precondition)
	c := first
	series := seriesPath(0)
	in := w.arch.files[1]
	_, err = e.p.StartPurge(e.ctx, c.ID, at(900), &master.AuditEntry{ID: e.id("a"), Time: at(900), Method: "PurgeCorrection", Outcome: master.OutcomeDone}, nil)
	e.ok("StartPurge by a person", err)
	e.ok("RecordPurgedObject", e.p.RecordPurgedObject(e.ctx, tenant.PurgedObject{ID: c.ID, Storage: "store", Key: c.InstanceKey,
		Size: c.InstanceSize, SHA256: in.SHA256, Disposition: tenant.DispositionRemoved, Now: at(901)}))
	read, err := e.p.CatalogSeries(e.ctx, series)
	e.ok("CatalogSeries", err)
	f, err := e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: at(902), Manifest: sum(88), ManifestBefore: read.ManifestSHA256})
	e.ok("FinishPurge", err)
	if f.State != record.StatePurged {
		e.Fatalf("the purged delete is %s", f.State)
	}

	_, err = e.rej().UndoneRejection(e.ctx, w.a.ID, at(950), nil, nil)
	e.wantKind("UndoneRejection after a purge", err, fault.Precondition)
	_, err = e.p.UndoCorrection(e.ctx, first.ID, "too late", at(951), e.audit(), nil)
	e.wantKind("UndoCorrection of a purged delete", err, fault.Precondition)
	r := e.wantRejectionCounts("after the refused undos", w.a.ID, map[tenant.RejectionOutcome]int64{tenant.RejectionTargetApplied: 2, tenant.RejectionHeld: 1,
		tenant.RejectionOtherStudy: 1})
	if r.State != tenant.RejectionApplied || !slices.Equal(r.Corrections, []string{first.ID, second.ID}) {
		e.Fatalf("after the refused undos the rejection is %+v, want applied, with both deletes", r)
	}
	// What was purged is still found as rejected: it stays deleted.
	if got := e.deletesOf(uidOf(3, 1)); len(got) != 1 || got[0].Correction != first.ID || got[0].Rejection != w.a.ID {
		e.Fatalf("after the purge RejectionDeletesOf = %+v, want %s's delete %s", got, w.a.ID, first.ID)
	}
}

// testRejectionNoteBounds guards what a commit refuses of a note, each
// refused whole (nothing recorded, no event): an id that is not a lowercase
// ULID, a note instance the commit does not confirm, an unknown title, a
// scope that is neither, a wait over a day or below none, more than 16
// modifiers, an instance named twice, a UID that is not one, and more than
// rejection's bound of targets; and that exactly the bound is taken, read
// back in full and in pages.
func testRejectionNoteBounds(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 1, 4, 0, at(0), "stu-1")
	refused := func(what string, change func(*tenant.RejectionNote)) {
		e.Helper()
		n := e.note(0, 10, tenant.TitleQuality, rejectionRef(0, 1))
		change(&n)
		_, err := e.commitNotes(a, 0, []tenant.RejectionNote{n})
		e.wantKind(what, err, fault.Invalid)
		if all, _, err := e.rej().ListRejections(e.ctx, master.Page{Limit: 10}); err != nil || len(all) != 0 {
			e.Fatalf("%s: the list holds %d rejections (%v), want none recorded", what, len(all), err)
		}
		if got := e.rejectionEvents(tenant.EventRejectionReceived); len(got) != 0 {
			e.Fatalf("%s: %d received events, want none", what, len(got))
		}
	}
	refused("an id in capitals", func(n *tenant.RejectionNote) { n.ID = "01KC0000000000000000000000" })
	refused("an id that is not one", func(n *tenant.RejectionNote) { n.ID = "x" })
	refused("a note instance the commit does not confirm", func(n *tenant.RejectionNote) { n.SOPInstanceUID = uidOf(3, 4242) })
	refused("an unknown title", func(n *tenant.RejectionNote) { n.Title = "113002" })
	refused("no title", func(n *tenant.RejectionNote) { n.Title = "" })
	refused("an unknown scope", func(n *tenant.RejectionNote) { n.Scope = "world" })
	refused("a wait of 25 hours", func(n *tenant.RejectionNote) { n.BeforeStorage = 25 * time.Hour })
	refused("a negative wait", func(n *tenant.RejectionNote) { n.BeforeStorage = -time.Second })
	refused("17 modifiers", func(n *tenant.RejectionNote) { n.Modifiers = make([]string, tenant.MaxRejectionModifiers+1) })
	refused("an instance named twice", func(n *tenant.RejectionNote) { n.Targets = append(n.Targets, n.Targets[0]) })
	refused("a UID that is not one", func(n *tenant.RejectionNote) { n.Targets[0].InstanceUID = "1..2" })
	refused("a caller with a bad address", func(n *tenant.RejectionNote) { n.Caller.Address = "not an address" })
	refused("one target over the bound", func(n *tenant.RejectionNote) {
		n.Targets = make([]tenant.RejectionRef, tenant.MaxRejectionTargets+1)
		for i := range n.Targets {
			n.Targets[i] = tenant.RejectionRef{StudyUID: uidOf(1, 1), SeriesUID: uidOf(2, 100), InstanceUID: uidOf(3, 100000+i)}
		}
	})

	n := e.note(0, 20, tenant.TitleRetention)
	n.Targets = make([]tenant.RejectionRef, tenant.MaxRejectionTargets)
	for i := range n.Targets {
		n.Targets[i] = tenant.RejectionRef{StudyUID: uidOf(1, 1), SeriesUID: uidOf(2, 100), InstanceUID: uidOf(3, 100000+i)}
	}
	_, err := e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.ok("CommitSeries with the most targets", err)
	r, err := e.rej().Rejection(e.ctx, n.ID)
	e.ok("Rejection", err)
	if r.Total() != tenant.MaxRejectionTargets || r.Counts[tenant.RejectionUndecided] != tenant.MaxRejectionTargets {
		e.Fatalf("the rejection counts %v, want %d targets undecided", r.Counts, tenant.MaxRejectionTargets)
	}
	last, err := e.rej().RejectionTargets(e.ctx, n.ID, tenant.MaxRejectionTargets-1, tenant.MaxRejectionTargetPage)
	e.ok("RejectionTargets", err)
	if len(last) != 1 || last[0].Ord != tenant.MaxRejectionTargets || last[0].Ref != n.Targets[tenant.MaxRejectionTargets-1] {
		e.Fatalf("the last page is %+v, want place %d alone", last, tenant.MaxRejectionTargets)
	}
	page, err := e.rej().RejectionTargets(e.ctx, n.ID, 500, tenant.MaxRejectionTargetPage)
	e.ok("RejectionTargets", err)
	if len(page) != tenant.MaxRejectionTargetPage || page[0].Ord != 501 || page[len(page)-1].Ord != 1500 {
		e.Fatalf("a full page after place 500 runs from %d to %d (%d targets), want 501 to 1500", page[0].Ord, page[len(page)-1].Ord, len(page))
	}
}
