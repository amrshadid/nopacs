// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// deletesOf returns what RejectionDeletesOf answers of the instances.
func (e *cenv) deletesOf(uids ...string) []tenant.RejectionDelete {
	e.Helper()
	out, err := e.rej().RejectionDeletesOf(e.ctx, uids)
	e.ok("RejectionDeletesOf", err)
	return out
}

// testRejectionBlocked guards the outcome of a target another correction
// still covered when the note's wait ended: it names its blocker, kept as
// the target's correction, and only it does (Precondition otherwise); it
// counts as refused in the rejection's job; and an undo of the rejection
// leaves it blocked, since nothing of it was hidden.
func testRejectionBlocked(e *cenv) {
	w := e.rejectionWorld()
	if _, err := e.rej().StartRejection(e.ctx, w.a.ID, at(300)); err != nil {
		e.Fatalf("StartRejection: %v", err)
	}
	blocker := e.newID(301)
	d := tenant.RejectionDecision{Ord: 1, Outcome: tenant.RejectionBlocked, Path: seriesPath(0)}
	e.wantKind("a blocked target with no blocker", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{d}, at(302)),
		fault.Precondition)
	d.Blocker = "not an id"
	e.wantKind("a blocked target whose blocker is not an id", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{d}, at(302)),
		fault.Precondition)
	held := tenant.RejectionDecision{Ord: 2, Outcome: tenant.RejectionHeld, Path: seriesPath(0), Blocker: blocker}
	e.wantKind("a held target naming a blocker", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{held}, at(302)),
		fault.Precondition)
	d.Blocker = blocker
	e.ok("DecideRejectionTargets blocked", e.rej().DecideRejectionTargets(e.ctx, w.a.ID, []tenant.RejectionDecision{d}, at(303)))
	tg, err := e.rej().RejectionTargets(e.ctx, w.a.ID, 0, 1)
	e.ok("RejectionTargets", err)
	if len(tg) != 1 || tg[0].Outcome != tenant.RejectionBlocked || tg[0].Correction != blocker || tg[0].Path != seriesPath(0) {
		e.Fatalf("a blocked target reads back as %+v, want blocked by %s", tg, blocker)
	}
	if ms, err := e.rej().MatchRejectionTargets(e.ctx, w.a.ID); err != nil || len(ms) != 3 || ms[0].Target.Ord != 2 {
		e.Fatalf("after the block the matches are %+v (%v), want the three other targets", ms, err)
	}
	job, err := e.p.Job(e.ctx, w.a.ID)
	e.ok("Job", err)
	if job.Counts.InstancesRefused != 1 || job.Counts.InstancesSent != 0 {
		e.Fatalf("the job counts %+v after a block, want one refused", job.Counts)
	}
	undone, err := e.rej().UndoneRejection(e.ctx, w.a.ID, at(400), nil, nil)
	e.ok("UndoneRejection", err)
	if undone.Counts[tenant.RejectionBlocked] != 1 || undone.Counts[tenant.RejectionTargetUndone] != 0 {
		e.Fatalf("an undone rejection counts %v, want its blocked target still blocked", undone.Counts)
	}
}

// shareWorld is study 1 archived with three series of four instances and
// two quality notes, r1 in series 1 naming instances 0 and 1 of series 0, r2
// in series 2 naming its instances 2 and 3.
type shareWorld struct {
	r1, r2 tenant.Rejection
}

// shareWorld makes the world described at shareWorld.
func (e *cenv) shareWorld() shareWorld {
	e.Helper()
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 3, 4, 0, at(0), "stu-1")
	n1 := e.note(1, 10, tenant.TitleQuality, rejectionRef(0, 0), rejectionRef(0, 1))
	n2 := e.note(2, 20, tenant.TitleQuality, rejectionRef(0, 2), rejectionRef(0, 3))
	for i, n := range []tenant.RejectionNote{n1, n2} {
		_, err := e.commitNotes(a, i+1, []tenant.RejectionNote{n})
		e.ok("CommitSeries with a note", err)
	}
	e.finish(a)
	read := func(n tenant.RejectionNote) tenant.Rejection {
		r, err := e.rej().Rejection(e.ctx, n.ID)
		e.ok("Rejection", err)
		return r
	}
	return shareWorld{r1: read(n1), r2: read(n2)}
}

// testRejectionDeletesShareSeries guards two rejections that each name part
// of one series: each instance's delete stands beside the others', and the
// delete of the last instance the series shows, a delete of the series,
// stands beside the committed instance deletes rejections made, which a
// person's delete of it does not; while it stands an undo or a purge of an
// instance's delete beside it is refused, naming it; once it is undone the
// series shows its last instance again and the instance's delete undoes.
func testRejectionDeletesShareSeries(e *cenv) {
	w := e.shareWorld()
	d0 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 0)), []int{1}, 100)
	d1 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 1)), []int{2}, 110)
	d2 := e.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 2)), []int{1}, 120)
	for _, c := range []tenant.Correction{d0, d1, d2} {
		if c.Level != record.LevelInstance {
			e.Fatalf("a rejection's delete of an instance a series still shows others of is at level %s", c.Level)
		}
	}
	last := instanceTarget(0, uidOf(3, 3))
	p, err := e.p.PreviewDelete(e.ctx, last, at(130))
	e.ok("PreviewDelete", err)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(130), Kind: record.KindDelete, Target: last,
		Reason: "consent withdrawn", Confirm: p.Confirm, Now: at(131)}, e.audit(), nil)
	if !errors.Is(err, tenant.ErrOverlap) {
		e.Fatalf("a person's delete of the series' last instance beside the rejections' deletes: %v, want the overlap refusal", err)
	}
	series := e.rejectionDelete(w.r2, last, []int{2}, 140)
	if series.Level != record.LevelSeries {
		e.Fatalf("the delete of the last instance the series shows is at level %s, want a delete of the series", series.Level)
	}
	if _, err := e.p.CatalogSeries(e.ctx, seriesPath(0)); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("the series every instance of which a rejection hid is read as %v, want NotFound", err)
	}

	_, err = e.p.UndoCorrection(e.ctx, d0.ID, "the wrong instance", at(150), e.audit(), nil)
	if fault.KindOf(err) != fault.Precondition || !errors.Is(err, tenant.ErrOverlap) || !strings.Contains(err.Error(), series.ID) {
		e.Fatalf("an undo of an instance's delete while the series' delete stands: %v, want a refusal naming %s", err, series.ID)
	}
	purge := &master.AuditEntry{ID: e.id("a"), Time: at(151), Method: "PurgeCorrection", Outcome: master.OutcomeDone}
	_, err = e.p.StartPurge(e.ctx, d0.ID, at(151), purge, nil)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), series.ID) {
		e.Fatalf("a person's purge of an instance's delete while the series' delete stands: %v, want a refusal naming %s", err, series.ID)
	}
	e.wantState(d0.ID, record.StateCommitted)

	_, err = e.p.UndoCorrection(e.ctx, series.ID, "the wrong series", at(160), e.audit(), nil)
	e.ok("UndoCorrection of the series' delete", err)
	shown, err := e.p.CatalogSeries(e.ctx, seriesPath(0))
	e.ok("CatalogSeries after the undo", err)
	if shown.Instances != 1 {
		e.Fatalf("after the series' delete is undone the series shows %d instances, want its last one", shown.Instances)
	}
	_, err = e.p.UndoCorrection(e.ctx, d0.ID, "the wrong instance", at(170), e.audit(), nil)
	e.ok("UndoCorrection of an instance's delete once the series shows", err)
	if shown, err = e.p.CatalogSeries(e.ctx, seriesPath(0)); err != nil || shown.Instances != 2 {
		e.Fatalf("after the instance's delete is undone the series shows %d instances (%v), want 2", shown.Instances, err)
	}
}

// testRejectionPartlyUndone guards a rejection some of whose deletes are
// undone: each target whose delete was undone reads undone and is no longer
// found by RejectionDeletesOf, while the rejection stays applied with its
// other target hidden; once its last delete is undone it is undone itself,
// with its event; an ignored rejection is answered as it is.
func testRejectionPartlyUndone(e *cenv) {
	w := e.rejectionWorld()
	first, second := e.applyRejectionA(w)
	audit := e.audit()
	_, err := e.rej().FinishRejection(e.ctx, w.a.ID, "", at(400), &audit)
	e.ok("FinishRejection", err)
	_, err = e.p.UndoCorrection(e.ctx, first.ID, "withdrawn", at(500), e.audit(), nil)
	e.ok("UndoCorrection", err)
	part, err := e.rej().UndoneRejectionTargets(e.ctx, w.a.ID, at(510))
	e.ok("UndoneRejectionTargets", err)
	if part.State != tenant.RejectionApplied || part.Counts[tenant.RejectionTargetUndone] != 1 || part.Counts[tenant.RejectionTargetApplied] != 1 ||
		!part.Changed.Equal(at(510)) {
		e.Fatalf("a rejection one of whose two deletes is undone is %+v, want applied with one target undone", part)
	}
	if got := e.deletesOf(uidOf(3, 1), uidOf(3, 5000)); len(got) != 1 || got[0].Correction != second.ID {
		e.Fatalf("after one delete is undone RejectionDeletesOf = %+v, want only %s", got, second.ID)
	}
	if n := len(e.rejectionEvents(tenant.EventRejectionWithdrawn)); n != 0 {
		e.Fatalf("a rejection partly undone made %d withdrawn events, want none", n)
	}
	_, err = e.p.UndoCorrection(e.ctx, second.ID, "withdrawn", at(520), e.audit(), nil)
	e.ok("UndoCorrection", err)
	whole, err := e.rej().UndoneRejectionTargets(e.ctx, w.a.ID, at(530))
	e.ok("UndoneRejectionTargets", err)
	if whole.State != tenant.RejectionUndone || whole.Counts[tenant.RejectionTargetUndone] != 2 || whole.Counts[tenant.RejectionHeld] != 1 {
		e.Fatalf("a rejection whose every delete is undone is %+v, want undone", whole)
	}
	if ev := e.rejectionEvents(tenant.EventRejectionWithdrawn); len(ev) != 1 || ev[0].Rejection != w.a.ID {
		e.Fatalf("the withdrawn events are %+v, want one for a", ev)
	}
	ign, err := e.rej().UndoneRejectionTargets(e.ctx, w.c.ID, at(540))
	if err != nil || ign.State != tenant.RejectionIgnored {
		e.Fatalf("UndoneRejectionTargets of an ignored rejection = %+v (%v), want it as it is", ign, err)
	}
	_, err = e.rej().UndoneRejectionTargets(e.ctx, e.newID(900), at(540))
	e.wantKind("UndoneRejectionTargets of an id no rejection has", err, fault.NotFound)
}
