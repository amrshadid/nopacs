// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testEditSubset guards an edit of some instances of a series
// (CorrectionPrepare.EditSubset): without it an edit naming two of a
// series' three instances is refused as the target changed; with it the
// two are prepared and published at their next revision while the third
// stays at its key, and the undo puts both back; an instance the series
// does not hold, or one whose checksum changed, is refused as the target
// changed; and the flag on a patient's edit, or on an edit made for a
// move's identity rewrite, is invalid. A second subset of the series, of
// other instances, is made beside the first; one sharing an instance with
// it, and an edit of the whole series, overlap; one whose id is below the
// first's is refused as unavailable, so the ids give the order of the
// undos; and the first is undone only after the second.
func testEditSubset(e *cenv) {
	e.setupTwo()
	ed := e.editsOf()
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListSeries", err)
	var sc tenant.CatalogSeries
	for _, s := range seriesList.Items {
		if s.Instances == 3 {
			sc = s
			break
		}
	}
	target := tenant.CorrectionTarget{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	path := target.Path()
	all, err := ed.EditTargets(e.ctx, target, 10)
	e.ok("EditTargets", err)
	if len(all) != 3 {
		e.Fatalf("the series holds %d instances, want 3", len(all))
	}
	some := []tenant.EditTarget{all[0], all[2]}
	prepared := func(ts []tenant.EditTarget) []tenant.EditPrepared {
		out := make([]tenant.EditPrepared, len(ts))
		for i, t := range ts {
			out[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
				RestoreLine: []byte(`{"sop_instance_uid":"` + t.UID + `"}`)}
		}
		return out
	}
	prepare := func(s int, t tenant.CorrectionTarget, edits []tenant.EditPrepared, subset bool, move string) (tenant.Correction, error) {
		c, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(s), Kind: record.KindEdit, Target: t,
			Confirm: editConfirm(s), Reason: "profile re-run", Edits: edits, EditSubset: subset, IdentityMove: move, Now: at(s)}, e.audit(), nil)
		return c, err
	}

	if _, err := prepare(500, target, prepared(some), false, ""); !errors.Is(err, tenant.ErrTargetChanged) {
		e.Fatalf("an edit of two of three instances without the subset flag answered %v, want the target changed", err)
	}
	foreign := prepared(some)
	foreign[1].UID = "1.2.826.0.1.3680043.2.1125.99.1"
	if _, err := prepare(501, target, foreign, true, ""); !errors.Is(err, tenant.ErrTargetChanged) {
		e.Fatalf("a subset naming an instance the series does not hold answered %v, want the target changed", err)
	}
	stale := prepared(some)
	stale[0].OldSHA256 = sum(1)
	if _, err := prepare(502, target, stale, true, ""); !errors.Is(err, tenant.ErrTargetChanged) {
		e.Fatalf("a subset with a changed checksum answered %v, want the target changed", err)
	}
	_, err = prepare(503, tenant.CorrectionTarget{Patient: sc.PatientLabel}, prepared(some), true, "")
	e.wantKind("a subset of a patient's edit", err, fault.Invalid)
	_, err = prepare(504, target, prepared(some), true, e.newID(1))
	e.wantKind("a subset made for a move's identity rewrite", err, fault.Invalid)

	c, err := prepare(600, target, prepared(some), true, "")
	e.ok("PrepareCorrection of a subset", err)
	if c.State != record.StatePrepared || len(c.Edits) != 2 || c.Counts.Instances != 2 || c.Counts.Series != 1 {
		e.Fatalf("a prepared subset is %s with %d instances (counts %+v), want prepared with 2", c.State, len(c.Edits), c.Counts)
	}
	c = e.commitEdit(c, some, 700)
	for i, t := range all {
		h, err := e.p.HeldInstance(e.ctx, path, t.UID)
		e.ok("HeldInstance", err)
		want := t.Key
		if i != 1 {
			want, _ = layout.RevisionKey(path, t.UID, 2)
		}
		if h.Key != want {
			e.Fatalf("after the subset's publish instance %d is at %s, want %s", i, h.Key, want)
		}
	}
	// A second subset of the series, of the instance the first left alone,
	// is not held off by the first; one naming an instance of the first is.
	if _, err := prepare(710, target, prepared(all[:1]), true, ""); !errors.Is(err, tenant.ErrOverlap) {
		e.Fatalf("a subset naming an instance of a committed subset answered %v, want an overlap", err)
	}
	if _, err := prepare(711, target, prepared(all), false, ""); !errors.Is(err, tenant.ErrOverlap) {
		e.Fatalf("an edit of the whole series beside a committed subset answered %v, want an overlap", err)
	}
	// A second subset whose id is below the first's (two ids of one
	// millisecond, a clock stepped back, two processes whose clocks differ)
	// is refused as unavailable, not as an overlap, and nothing of it is
	// kept: the undos below rely on the later edit having the larger id.
	early, err := tenant.NewCorrectionID(at(100))
	e.ok("NewCorrectionID", err)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: early, Kind: record.KindEdit, Target: target,
		Confirm: editConfirm(715), Reason: "profile re-run", Edits: prepared(all[1:2]), EditSubset: true, Now: at(715)}, e.audit(), nil)
	if fault.KindOf(err) != fault.Unavailable || errors.Is(err, tenant.ErrOverlap) {
		e.Fatalf("a subset with an id below a committed edit's of its series answered %v, want unavailable", err)
	}
	c2, err := prepare(720, target, prepared(all[1:2]), true, "")
	e.ok("PrepareCorrection of a second subset", err)
	c2 = e.commitEdit(c2, all[1:2], 730)
	if h, err := e.p.HeldInstance(e.ctx, path, all[1].UID); err != nil || h.Key == all[1].Key {
		e.Fatalf("after the second subset the middle instance is at %s (%v), want its next revision", h.Key, err)
	}

	// The undos go in the reverse order: the first waits for the second.
	_, err = ed.BeginEditUndo(e.ctx, c.ID, "the older version was right", at(800), e.audit(), nil)
	if !errors.Is(err, tenant.ErrOverlap) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("the undo of an edit before a later one of its series answered %v, want a precondition naming the later edit", err)
	}
	for i, id := range []string{c2.ID, c.ID} {
		if _, err := ed.BeginEditUndo(e.ctx, id, "the older version was right", at(810+10*i), e.audit(), nil); err != nil {
			e.Fatalf("BeginEditUndo of edit %d: %v", i, err)
		}
		undo := tenant.EditUndo{ID: id, Now: at(815 + 10*i), Manifests: map[string]tenant.SHA256{sc.SeriesUID: sum(9100 + i)}}
		if _, err := ed.UndoEdit(e.ctx, undo); err != nil {
			e.Fatalf("UndoEdit of edit %d: %v", i, err)
		}
	}
	for i, t := range all {
		h, err := e.p.HeldInstance(e.ctx, path, t.UID)
		e.ok("HeldInstance", err)
		if h.Key != t.Key {
			e.Fatalf("after the undos instance %d is at %s, want %s", i, h.Key, t.Key)
		}
	}
}

// testEditSubsetAfterALaterPurge guards the order of two subsets' undos
// once the later one can no longer be undone: purged early, or being
// purged, the later subset keeps its instances at its revisions for good,
// so the earlier subset's undo, which puts back the series' values and
// search row from before both, would leave them out of step with those
// files. The earlier undo is refused as a precondition naming the later
// edit, while the later one is purging and after it is purged.
func testEditSubsetAfterALaterPurge(e *cenv) {
	e.setupTwo()
	ed := e.editsOf()
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListSeries", err)
	var sc tenant.CatalogSeries
	for _, s := range seriesList.Items {
		if s.Instances == 3 {
			sc = s
			break
		}
	}
	target := tenant.CorrectionTarget{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	all, err := ed.EditTargets(e.ctx, target, 10)
	e.ok("EditTargets", err)
	if len(all) != 3 {
		e.Fatalf("the series holds %d instances, want 3", len(all))
	}
	subset := func(s int, ts []tenant.EditTarget) tenant.Correction {
		edits := make([]tenant.EditPrepared, len(ts))
		for i, t := range ts {
			edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
				RestoreLine: []byte(`{"sop_instance_uid":"` + t.UID + `"}`)}
		}
		c, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(s), Kind: record.KindEdit, Target: target,
			Confirm: editConfirm(s), Reason: "profile re-run", Edits: edits, EditSubset: true, Now: at(s)}, e.audit(), nil)
		e.ok("PrepareCorrection of a subset", err)
		return e.commitEdit(c, ts, s+10)
	}
	first := subset(600, []tenant.EditTarget{all[0], all[2]})
	later := subset(620, all[1:2])

	audit := e.audit()
	_, err = e.p.StartPurge(e.ctx, later.ID, at(640), &audit, nil)
	e.ok("StartPurge of the later subset before its grace period ends", err)
	refused := func(when string) {
		e.Helper()
		_, err := ed.BeginEditUndo(e.ctx, first.ID, "the older version was right", at(650), e.audit(), nil)
		if !errors.Is(err, tenant.ErrOverlap) || fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "can no longer be undone") {
			e.Fatalf("the undo of an edit before a later one of its series that is %s answered %v, want a precondition saying the later edit can no longer be undone", when, err)
		}
	}
	refused("purging")
	f, err := e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: later.ID, Now: at(660)})
	e.ok("FinishPurge of the later subset", err)
	if f.State != record.StatePurged {
		e.Fatalf("the later subset is %s after its purge, want purged", f.State)
	}
	refused("purged")
}
