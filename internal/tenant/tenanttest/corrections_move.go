// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A move files a study under another patient, or merges a patient into
// another (tenant.Moves).

// setupMove archives setupTwo's patient pat-01 and a destination, pat-02,
// with one study stu-9 of one series of two instances (study 9). It
// returns pat-01's two receptions.
func (e *cenv) setupMove() (archived, archived) {
	e.Helper()
	a, b := e.setupTwo()
	e.done(e.archiveStudy(studySpec{receiver: "recv", patient: "pat-02", study: "stu-9", studyUID: 9, at: 300,
		seriesList: []seriesSpec{{label: "ser-a", instances: 2}}}))
	return a, b
}

// done takes a reception archiveStudy left identified to done.
func (e *cenv) done(r tenant.Reception) {
	e.Helper()
	r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Archive, At: r.StepTime.Add(time.Minute)}, nil)
	e.ok("StepReception archive", err)
	e.finish(archived{r: r})
}

// prepareMove previews a move of target under to at second s and prepares
// it with the preview's token a second later.
func (e *cenv) prepareMove(target tenant.CorrectionTarget, to string, s int) (tenant.Correction, bool, error) {
	e.Helper()
	p, err := e.p.PreviewMove(e.ctx, target, to, at(s))
	if err != nil {
		return tenant.Correction{}, false, err
	}
	return e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(s), Kind: record.KindMove, Target: target, ToLabel: to,
		Reason: "filed under the wrong patient", Confirm: p.Confirm, Now: at(s + 1)}, e.audit(), nil)
}

// commitMove publishes a move at second s with a manifest and snapshot of
// each series, and returns the manifests written and the snapshots read.
func (e *cenv) commitMove(c tenant.Correction, s int) (map[string]tenant.SHA256, map[string]tenant.SeriesSnapshot) {
	e.Helper()
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	manifests, snaps := map[string]tenant.SHA256{}, map[string]tenant.SeriesSnapshot{}
	for i, sc := range seriesList {
		manifests[sc.SeriesUID] = sum(900 + i)
		snaps[sc.SeriesUID] = tenant.SeriesSnapshot{Manifest: sum(950 + i), ManifestSize: 100, Metadata: sum(970 + i), MetadataSize: 50}
	}
	got, err := e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(s), Grace: grace, Manifests: manifests,
		Snapshots: snaps})
	e.ok("CommitCorrection of a move", err)
	if got.State != record.StateCommitted {
		e.Fatalf("a published move is %s", got.State)
	}
	return manifests, snaps
}

// moveEvents returns the payloads of the study_moved and patient_merged
// events of the feed, in order.
func (e *cenv) moveEvents() []tenant.EventPayload {
	e.Helper()
	all, _ := e.readAll("", 1000, tenant.EventStudyMoved, tenant.EventPatientMerged)
	out := make([]tenant.EventPayload, 0, len(all))
	for _, ev := range all {
		out = append(out, ev.Payload)
	}
	return out
}

// wantMoveUse fails unless the tenant's use (tenant.Quotas) holds what it
// held before and counts instances objects of bytes bytes awaiting purge:
// a move keeps its old tree until its purge, so it counts until then.
func (e *cenv) wantMoveUse(when string, before tenant.QuotaUse, instances, bytes int64) {
	e.Helper()
	want := before
	want.PurgeInstances, want.PurgeBytes = instances, bytes
	e.wantUse(when, want)
}

// studyCount reads how many studies the catalog gives a patient.
func (e *cenv) studyCount(patient string) int64 {
	e.Helper()
	s, err := e.p.CatalogPatient(e.ctx, patient)
	e.ok("CatalogPatient "+patient, err)
	return s.Studies
}

// testMoveStudy guards a study's move: the preview's counts and token;
// nothing changes while prepared, though the study's old labels and its
// labels under the destination are held for arrivals and the destination's
// own are not; the publish files the study and its series under the
// destination at once, with their manifests, the keys of later revisions,
// both patients' counts and its events; a lookup by the old labels answers
// where it went; the undo files it back as it was, the old manifests named
// again, and its copies are swept.
func testMoveStudy(e *cenv) {
	e.setupMove()
	before := e.totals()
	use, err := e.quotaOf().QuotaUse(e.ctx)
	e.ok("QuotaUse", err)
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	p, err := e.p.PreviewMove(e.ctx, target, "pat-02", at(500))
	e.ok("PreviewMove", err)
	if p.Counts.Studies != 1 || p.Counts.Series != 2 || p.Counts.Instances != 6 || len(p.Studies) != 1 || p.Studies[0] != "stu-1" ||
		len(p.Storages) != 1 || len(p.Holds) != 0 || len(p.Clashes) != 0 || p.Confirm == "" {
		e.Fatalf("a move's preview is %+v", p)
	}
	c, made, err := e.prepareMove(target, "pat-02", 500)
	e.ok("PrepareCorrection of a move", err)
	if !made || c.Kind != record.KindMove || c.Level != record.LevelStudy || c.ToLabel != "pat-02" || c.Counts.Series != 2 ||
		c.Counts.ObjectsSuperseded != 6+4 {
		e.Fatalf("a new move is %+v", c)
	}
	again, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(502), Kind: record.KindMove, Target: target,
		ToLabel: "pat-02", Reason: "filed under the wrong patient", Confirm: p.Confirm, Now: at(502)}, e.audit(), nil)
	e.ok("PrepareCorrection with the same token", err)
	if made || again.ID != c.ID {
		e.Fatalf("the same move asked again answers %s, made %v", again.ID, made)
	}
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	for _, s := range seriesList {
		if s.Path.Patient != "pat-01" || s.NewPath != (label.Path{Patient: "pat-02", Study: s.Path.Study, Series: s.Path.Series}) {
			e.Fatalf("a move's series is %+v", s)
		}
	}
	for _, h := range []struct {
		p    label.Path
		held bool
	}{{label.Path{Patient: "pat-01", Study: "stu-1", Series: "x"}, true}, {label.Path{Patient: "PAT-02", Study: "STU-1", Series: "x"}, true},
		{label.Path{Patient: "pat-02", Study: "stu-9", Series: "x"}, false}, {label.Path{Patient: "pat-01", Study: "stu-2", Series: "x"}, false}} {
		got, err := e.p.HeldByCorrection(e.ctx, h.p, uidOf(1, 77), uidOf(2, 77))
		e.ok("HeldByCorrection", err)
		if (got.Correction == c.ID) != h.held {
			e.Fatalf("%v is held by %+v while the move is prepared; held want %v", h.p, got, h.held)
		}
	}
	if e.studyCount("pat-02") != 1 {
		e.Fatal("a prepared move changed the destination")
	}
	moved, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	manifests, snaps := e.commitMove(c, 600)
	// The study keeps its visit number under its new patient, and the
	// patient's next study counts past every number its studies hold.
	after, err := e.p.CatalogStudy(e.ctx, "pat-02", "stu-1")
	e.ok("CatalogStudy under the destination", err)
	if moved.VisitNumber < 1 || after.VisitNumber != moved.VisitNumber {
		e.Fatalf("the moved study holds visit %d, before the move %d", after.VisitNumber, moved.VisitNumber)
	}
	top := int64(0)
	for _, s := range allPages(e.penv, 100, func(pg master.Page) ([]tenant.CatalogStudy, string, error) {
		page, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-02"}, pg)
		return page.Items, page.Next, err
	}) {
		top = max(top, s.VisitNumber)
	}
	if n, err := e.p.ReserveVisit(e.ctx, "pat-02", uidOf(1, 990)); err != nil || n != top+1 {
		e.Fatalf("the destination's next study reserved %d, %v; want %d", n, err, top+1)
	}
	e.wantMoveUse("after a study's move", use, c.Counts.Instances, c.Counts.Bytes)
	if _, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1"); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("after the publish the study is still under its old patient: %v", err)
	}
	if e.studyCount("pat-01") != 1 || e.studyCount("pat-02") != 2 {
		e.Fatalf("after the publish the patients hold %d and %d studies", e.studyCount("pat-01"), e.studyCount("pat-02"))
	}
	if got := e.totals(); got != before {
		e.Fatalf("a move changed the totals to %+v", got)
	}
	for _, s := range seriesList {
		sc, err := e.p.CatalogSeries(e.ctx, s.NewPath)
		e.ok("CatalogSeries under the destination", err)
		if sc.ManifestSHA256 != manifests[s.SeriesUID] || sc.PatientLabel != "pat-02" {
			e.Fatalf("after the publish the series is %+v", sc)
		}
		held := allPages(e.penv, 1000, func(pg master.Page) ([]tenant.SeriesInstance, string, error) {
			return e.p.ListHeldInstances(e.ctx, s.NewPath, pg)
		})
		want, _ := layout.InstanceKey(s.NewPath, held[0].SOPInstanceUID)
		if int64(len(held)) != s.Instances || held[0].Key != want {
			e.Fatalf("under the destination the series lists %d instances, the first at %q, want %d at %q", len(held), held[0].Key, s.Instances, want)
		}
	}
	e.wantTotalsRecounted("after a study's move")
	got, found, err := e.p.RelabeledTo(e.ctx, seriesList[0].Path)
	e.ok("RelabeledTo", err)
	if !found || got.Correction != c.ID || got.To != seriesList[0].NewPath {
		e.Fatalf("a lookup by the moved series' old labels answers %+v, %v", got, found)
	}
	if got, found, err = e.p.RelabeledTo(e.ctx, label.Path{Patient: "pat-01", Study: "stu-1"}); err != nil || !found ||
		got.To != (label.Path{Patient: "pat-02", Study: "stu-1"}) {
		e.Fatalf("a lookup by the moved study's old labels answers %+v, %v, %v", got, found, err)
	}
	ev := e.moveEvents()
	if m, ok := ev[0].(*tenant.StudyMoved); len(ev) != 1 || !ok || m.Correction != c.ID || m.FromPatient != "pat-01" || m.ToPatient != "pat-02" ||
		m.StudyLabel != "stu-1" || m.Series != 2 || m.Instances != 6 || m.State != record.StateCommitted {
		e.Fatalf("the move's events are %+v", ev)
	}
	if ch := e.changedEvents(); len(ch) != 1 || ch[0].Kind != record.KindMove || ch[0].ToLabel != "pat-02" {
		e.Fatalf("the move's catalog_changed events are %+v", ch)
	}
	u, err := e.p.UndoCorrection(e.ctx, c.ID, "it was the right patient", at(700), e.audit(), nil)
	e.ok("UndoCorrection of a move", err)
	if u.State != record.StateUndone || u.Swept || u.Counts.ObjectsOwned != 0 {
		e.Fatalf("an undone move is %+v", u)
	}
	e.wantMoveUse("after a move's undo", use, 0, 0)
	for _, s := range seriesList {
		sc, err := e.p.CatalogSeries(e.ctx, s.Path)
		e.ok("CatalogSeries under the old labels", err)
		if sc.ManifestSHA256 != snaps[s.SeriesUID].Manifest {
			e.Fatalf("after the undo the series names manifest %x, want the old one %x", sc.ManifestSHA256, snaps[s.SeriesUID].Manifest)
		}
	}
	if e.studyCount("pat-01") != 2 || e.studyCount("pat-02") != 1 || e.totals() != before {
		e.Fatal("the undo did not file the study back as it was")
	}
	e.wantTotalsRecounted("after a move's undo")
	if _, found, err := e.p.RelabeledTo(e.ctx, seriesList[0].Path); err != nil || found {
		e.Fatalf("after the undo a lookup by the old labels answers found %v, %v", found, err)
	}
	if ev := e.moveEvents(); len(ev) != 2 || ev[1].(*tenant.StudyMoved).State != record.StateUndone {
		e.Fatalf("the undo's events are %+v", ev)
	}
	pending, err := e.p.PendingCorrections(e.ctx, "", 100)
	e.ok("PendingCorrections", err)
	if len(pending) != 1 || pending[0].ID != c.ID {
		e.Fatalf("an undone move whose copies are not swept is not pending: %+v", pending)
	}
	e.ok("MarkSwept", e.p.MarkSwept(e.ctx, c.ID))
	if pending, _ = e.p.PendingCorrections(e.ctx, "", 100); len(pending) != 0 && pending[0].ID == c.ID && pending[0].RecordsState == pending[0].State {
		e.Fatalf("a swept undone move is still pending: %+v", pending)
	}
	again, err = e.p.UndoCorrection(e.ctx, c.ID, "it was the right patient", at(710), e.audit(), nil)
	e.ok("UndoCorrection asked again", err)
	if again.State != record.StateUndone {
		e.Fatalf("an undo asked again answers %s", again.State)
	}
}

// testMergePatients guards a merge: every study filed under the
// destination at once, the emptied patient gone from the catalog with the
// totals, its label held for arrivals until the merge ends and answering
// where its data went; its purge ends it; and, for a second merge, the undo
// makes the patient again with its studies.
func testMergePatients(e *cenv) {
	e.setupMove()
	before := e.totals()
	use, err := e.quotaOf().QuotaUse(e.ctx)
	e.ok("QuotaUse", err)
	target := tenant.CorrectionTarget{Patient: "pat-01"}
	c, made, err := e.prepareMove(target, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	if !made || c.Level != record.LevelPatient || c.Counts.Studies != 2 || c.Counts.Series != 3 || c.Counts.Patients != 1 {
		e.Fatalf("a new merge is %+v", c)
	}
	e.commitMove(c, 600)
	e.wantMoveUse("after a merge", use, c.Counts.Instances, c.Counts.Bytes)
	if _, err := e.p.CatalogPatient(e.ctx, "pat-01"); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("after a merge the merged patient is still found: %v", err)
	}
	if e.studyCount("pat-02") != 3 {
		e.Fatalf("after a merge the destination holds %d studies", e.studyCount("pat-02"))
	}
	if got := e.totals(); got.Patients != before.Patients-1 || got.Studies != before.Studies || got.Instances != before.Instances {
		e.Fatalf("after a merge the totals are %+v, before %+v", got, before)
	}
	e.wantTotalsRecounted("after a merge")
	h, err := e.p.HeldByCorrection(e.ctx, label.Path{Patient: "PAT-01", Study: "stu-new", Series: "x"}, uidOf(1, 77), uidOf(2, 77))
	e.ok("HeldByCorrection", err)
	if h.Correction != c.ID || h.Level != record.LevelPatient {
		e.Fatalf("the merged patient's label is held by %+v, want the merge at the patient", h)
	}
	if got, found, err := e.p.RelabeledTo(e.ctx, label.Path{Patient: "pat-01", Study: "stu-2"}); err != nil || !found ||
		got.To != (label.Path{Patient: "pat-02", Study: "stu-2"}) {
		e.Fatalf("a lookup by a merged study's old labels answers %+v, %v, %v", got, found, err)
	}
	if ev := e.moveEvents(); len(ev) != 1 {
		e.Fatalf("the merge's events are %+v", ev)
	} else if m, ok := ev[0].(*tenant.PatientMerged); !ok || m.FromPatient != "pat-01" || m.ToPatient != "pat-02" || m.Studies != 2 ||
		m.Series != 3 || m.Instances != 8 {
		e.Fatalf("the merge's event is %+v", ev[0])
	}
	_, err = e.p.StartPurge(e.ctx, c.ID, at(700), &master.AuditEntry{ID: e.id("a"), Time: at(700), Method: "PurgeCorrection",
		Outcome: master.OutcomeDone}, nil)
	e.ok("StartPurge of a merge", err)
	targets, err := e.p.PurgeTargets(e.ctx, c.ID, tenant.MaxPurgeTargets)
	e.ok("PurgeTargets", err)
	for _, t := range targets {
		if t.Path.Patient != "pat-01" || t.Shared {
			e.Fatalf("a merge's purge owns %+v; it owns the old tree only", t)
		}
	}
	if len(targets) != 8+3*2 {
		e.Fatalf("a merge's purge owns %d objects, want %d", len(targets), 8+3*2)
	}
	f, err := e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: at(800)})
	e.ok("FinishPurge of a merge", err)
	if f.State != record.StatePurged {
		e.Fatalf("a purged merge is %s", f.State)
	}
	e.wantMoveUse("after a merge's purge", use, 0, 0)
	if h, err := e.p.HeldByCorrection(e.ctx, label.Path{Patient: "pat-01", Study: "s", Series: "x"}, uidOf(1, 78), uidOf(2, 78)); err != nil ||
		h.Correction != "" {
		e.Fatalf("a purged merge still holds its patient's label: %+v, %v", h, err)
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "r", at(900), e.audit(), nil)
	e.wantKind("an undo of a purged merge", err, fault.Precondition)
}

// testMergeUndo guards a merge's undo: the merged patient made again under
// its label with every study it had, the totals as before.
func testMergeUndo(e *cenv) {
	e.setupMove()
	before := e.totals()
	use, err := e.quotaOf().QuotaUse(e.ctx)
	e.ok("QuotaUse", err)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 600)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "two patients after all", at(700), e.audit(), nil)
	e.ok("UndoCorrection of a merge", err)
	e.wantMoveUse("after a merge's undo", use, 0, 0)
	if e.studyCount("pat-01") != 2 || e.studyCount("pat-02") != 1 || e.totals() != before {
		e.Fatalf("after a merge's undo the patients hold %d and %d studies, totals %+v (before %+v)", e.studyCount("pat-01"),
			e.studyCount("pat-02"), e.totals(), before)
	}
	e.wantTotalsRecounted("after a merge's undo")
	if ev := e.moveEvents(); len(ev) != 2 || ev[1].(*tenant.PatientMerged).State != record.StateUndone {
		e.Fatalf("the merge's events are %+v", ev)
	}
}

// testMoveRefusals guards what a move refuses: a destination that is the
// source or that the tenant lacks; a study that is its patient's last; a
// study label the destination holds (Conflict); a hold on the
// destination or the source (HELD); a token whose preview no longer
// answers the same (data arrived); a destination another correction
// covers; a hold placed while it copied, at its publish; and that an edit
// of what a committed move moved is allowed, after which the move's undo
// is refused.
func testMoveRefusals(e *cenv) {
	e.setupMove()
	_, err := e.p.PreviewMove(e.ctx, tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "PAT-01", at(500))
	e.wantKind("a move to the same patient", err, fault.Invalid)
	_, err = e.p.PreviewMove(e.ctx, tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-77", at(500))
	e.wantKind("a move to a patient the tenant lacks", err, fault.NotFound)
	_, err = e.p.PreviewMove(e.ctx, tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9"}, "pat-01", at(500))
	e.wantKind("a move of a patient's last study", err, fault.Precondition)
	// A destination holding a study of the label moved, in another case.
	e.done(e.archiveStudy(studySpec{receiver: "recv", patient: "pat-02", study: "STU-2", studyUID: 8, at: 400,
		seriesList: []seriesSpec{{label: "ser-b", instances: 1}}}))
	p, err := e.p.PreviewMove(e.ctx, tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, "pat-02", at(500))
	e.ok("PreviewMove of a clash", err)
	if len(p.Clashes) != 1 || p.Clashes[0] != "stu-2" {
		e.Fatalf("a clash's preview is %+v", p)
	}
	_, _, err = e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, "pat-02", 500)
	e.wantKind("a move whose study label the destination holds", err, fault.Conflict)
	_, _, err = e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.wantKind("a merge whose study label the destination holds", err, fault.Conflict)
	// A token whose preview answers otherwise: a series arrived since.
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	p, err = e.p.PreviewMove(e.ctx, target, "pat-02", at(510))
	e.ok("PreviewMove", err)
	late := e.archive("recv", 1, 1, 1, 50000, at(520), "stu-1")
	e.finish(late)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(530), Kind: record.KindMove, Target: target, ToLabel: "pat-02",
		Reason: "filed under the wrong patient", Confirm: p.Confirm, Now: at(530)}, e.audit(), nil)
	e.wantKind("a move with a stale token", err, fault.Precondition)
	// A hold on the destination, then on the source.
	for i, ht := range []tenant.HoldTarget{{Patient: "pat-02"}, {Patient: "pat-01", Study: "stu-1"}} {
		h, _, err := e.p.PlaceHold(e.ctx, tenant.HoldPlace{ID: e.newID(540 + i), Target: ht, Reason: "audit", Written: []string{"store"},
			Now: at(540 + i)}, e.audit(), nil)
		e.ok("PlaceHold", err)
		p, err := e.p.PreviewMove(e.ctx, target, "pat-02", at(550))
		e.ok("PreviewMove under a hold", err)
		if len(p.Holds) != 1 || p.Holds[0] != h.ID {
			e.Fatalf("a move's preview under a hold is %+v", p)
		}
		_, _, err = e.prepareMove(target, "pat-02", 550)
		var held *tenant.HeldRefusal
		if fault.KindOf(err) != fault.Precondition || !errors.As(err, &held) || held.Hold != h.ID {
			e.Fatalf("a move under a hold answers %v, want HELD by %s", err, h.ID)
		}
		_, err = e.p.ReleaseHold(e.ctx, tenant.HoldRelease{ID: h.ID, Reason: "done", Now: at(560 + i)}, e.audit(), nil)
		e.ok("ReleaseHold", err)
	}
	// A destination another correction covers: a relabel of it prepared.
	r, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9"}, "stu-99", 600)
	e.ok("PrepareCorrection of a relabel", err)
	_, _, err = e.prepareMove(target, "pat-02", 610)
	e.wantKind("a move into a patient being corrected", err, fault.Precondition)
	_, err = e.p.AbandonCorrection(e.ctx, r.ID, "stopped", at(620))
	e.ok("AbandonCorrection", err)
	// A hold placed while it copied refuses its publish.
	c, _, err := e.prepareMove(target, "pat-02", 630)
	e.ok("PrepareCorrection of a move", err)
	h, _, err := e.p.PlaceHold(e.ctx, tenant.HoldPlace{ID: e.newID(640), Target: tenant.HoldTarget{Patient: "pat-02"}, Reason: "audit",
		Written: []string{"store"}, Now: at(640)}, e.audit(), nil)
	e.ok("PlaceHold", err)
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(650), Grace: grace})
	e.wantKind("a move's publish under a hold placed while it copied", err, fault.Precondition)
	_, err = e.p.ReleaseHold(e.ctx, tenant.HoldRelease{ID: h.ID, Reason: "done", Now: at(655)}, e.audit(), nil)
	e.ok("ReleaseHold", err)
	e.commitMove(c, 660)
	// An edit of what it moved is allowed while it is committed; its undo
	// is then refused.
	ed, _, err := e.prepareEdit(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-1"}, 670)
	e.ok("PrepareCorrection of an edit of a moved study", err)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "r", at(680), e.audit(), nil)
	e.wantKind("an undo of a move whose series an edit touched since", err, fault.Precondition)
	_, err = e.p.AbandonCorrection(e.ctx, ed.ID, "stopped", at(690))
	e.ok("AbandonCorrection of the edit", err)
	// Data arrived in what it moved since its publish: its undo is refused.
	e.archiveUnder("pat-02", "stu-1", 1, 100, 60000, 700)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "r", at(710), e.audit(), nil)
	e.wantKind("an undo of a move whose series took an instance since", err, fault.Precondition)
}

// archiveUnder archives one instance (uidOf(3, n)) of the series uidOf(2,
// series) of the study uidOf(1, study) under the patient and study
// labels given, at second s, as setupTwo's receptions do, and finishes the
// reception.
func (e *cenv) archiveUnder(patient, study string, studyUID, seriesUID, n, s int) {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, "recv", uidOf(1, studyUID), e.id("rc"), at(s))
	e.ok("OpenReception", err)
	f := file(r, studyUID, n)
	f.SeriesUID = uidOf(2, seriesUID)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{f}, at(s), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(s + 1)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(s + 2),
		PatientLabel: patient, StudyLabel: study, Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	_, err = e.p.ClaimInstances(e.ctx, r.ID, []tenant.InstanceClaim{claimOf(f)}, at(s+3), nil)
	e.ok("ClaimInstances", err)
	p := label.Path{Patient: patient, Study: study, Series: "ser-" + f.SeriesUID}
	key, err := layout.InstanceKey(p, f.SOPInstanceUID)
	e.ok("InstanceKey", err)
	_, err = e.p.CommitSeries(e.ctx, tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: f.SeriesUID, PatientLabel: patient,
		StudyLabel: study, SeriesLabel: p.Series, Storage: "store", ManifestSHA256: sum(n), At: at(s + 3),
		Instances: []tenant.ConfirmedInstance{{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size, Size: f.Size, ArchivedSHA256: f.SHA256}}})
	e.ok("CommitSeries", err)
	e.done(r)
}
