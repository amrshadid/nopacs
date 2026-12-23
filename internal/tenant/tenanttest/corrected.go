// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// everCorrectedOf returns the store as it keeps the instances ever
// corrected.
func (e *cenv) everCorrectedOf() tenant.EverCorrected {
	e.Helper()
	ec, ok := e.p.(tenant.EverCorrected)
	if !ok {
		e.Fatal("the driver's store keeps no record of corrected instances (tenant.EverCorrected)")
	}
	return ec
}

// wantCorrected fails unless EverCorrected answers, of uids, exactly those
// of want.
func (e *cenv) wantCorrected(what string, uids []string, want map[string]bool) {
	e.Helper()
	got, err := e.everCorrectedOf().EverCorrected(e.ctx, uids)
	e.ok("EverCorrected "+what, err)
	for _, u := range uids {
		if (got[u] != "") != want[u] {
			e.Errorf("%s: EverCorrected says %s is corrected %v, want %v", what, u, got[u] != "", want[u])
		}
	}
}

// wantCorrectedBy fails unless EverCorrected answers each of uids as
// first corrected by the correction id.
func (e *cenv) wantCorrectedBy(what, id string, uids ...string) {
	e.Helper()
	got, err := e.everCorrectedOf().EverCorrected(e.ctx, uids)
	e.ok("EverCorrected "+what, err)
	for _, u := range uids {
		if got[u] != id {
			e.Errorf("%s: EverCorrected says %s was first corrected by %q, want %q", what, u, got[u], id)
		}
	}
}

// targetUIDs returns the SOP Instance UIDs of an edit's instances.
func targetUIDs(targets []tenant.EditTarget) []string {
	out := make([]string, len(targets))
	for i, t := range targets {
		out[i] = t.UID
	}
	return out
}

// testEverCorrected guards the record of the instances a correction ever
// replaced the bytes of (tenant.EverCorrected): an instance never corrected
// is not in it; an edit's publish records each of its instances; the
// edit's undo, which puts the first revisions back, keeps them; a lookup
// with no UID or a malformed one is refused. A send job's progress write
// that names the first revision of every instance it sent keeps it only
// for those ever corrected (ListSentRevisions), and the job's report of
// replaced revisions (ListJobRevisions) lists none of them.
func testEverCorrected(e *cenv) {
	a, b := e.setupTwo()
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
	var others []string
	for _, f := range b.files {
		others = append(others, f.SOPInstanceUID)
	}
	if len(a.files) == 0 || len(others) == 0 {
		e.Fatal("the archive holds no instances")
	}

	c, targets, err := e.prepareEdit(target, 500)
	e.ok("PrepareCorrection of an edit", err)
	edited := targetUIDs(targets)
	all := append(append([]string{}, edited...), others...)
	e.wantCorrected("before the edit", all, nil)

	e.commitEdit(c, targets, 600)
	want := map[string]bool{}
	for _, u := range edited {
		want[u] = true
	}
	e.wantCorrected("after the edit", all, want)

	ed := e.editsOf()
	_, err = ed.BeginEditUndo(e.ctx, c.ID, "the description was right", at(700), e.audit(), nil)
	e.ok("BeginEditUndo", err)
	_, err = ed.UndoEdit(e.ctx, tenant.EditUndo{ID: c.ID, Now: at(710), Manifests: map[string]tenant.SHA256{sc.SeriesUID: sum(9710)}})
	e.ok("UndoEdit", err)
	e.wantCorrected("after the undo", all, want)
	e.wantCorrectedBy("after the undo", c.ID, edited...)

	_, err = e.everCorrectedOf().EverCorrected(e.ctx, nil)
	e.wantKind("EverCorrected of no instance", err, fault.Invalid)
	_, err = e.everCorrectedOf().EverCorrected(e.ctx, []string{"not a uid"})
	e.wantKind("EverCorrected of a malformed UID", err, fault.Invalid)

	// A send of the study after the undo: every instance at its first
	// revision, the write naming each.
	e.createSender("orthanc")
	e.createJob("j1", "orthanc", tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}, at(3600))
	e.list("orthanc", at(3600))
	revs := any(e.p).(tenant.JobRevisions)
	for range 2 {
		w := e.claim("orthanc", "w", at(3700))
		_, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(3700))
		e.ok("StartJobUnit", err)
		ins := e.instances(w, "")
		p := progress(w, "", ins, 0, allSent, at(3701))
		p.Revisions = map[string]int{}
		for _, in := range ins {
			p.Revisions[in.SOPInstanceUID] = 1
		}
		_, err = e.p.EndJobSeries(e.ctx, p)
		e.ok("EndJobSeries naming every first revision", err)
	}
	sent, next, err := revs.ListSentRevisions(e.ctx, "j1", master.Page{Limit: 100})
	e.ok("ListSentRevisions", err)
	if next != "" || len(sent) != len(edited) {
		e.Fatalf("ListSentRevisions = %+v next %q, want the %d instances ever corrected alone", sent, next, len(edited))
	}
	for _, r := range sent {
		if !want[r.SOPInstanceUID] || r.Revision != 1 {
			e.Errorf("ListSentRevisions lists %+v, want only instances ever corrected, at revision 1", r)
		}
	}
	replaced, _, err := revs.ListJobRevisions(e.ctx, "j1", master.Page{Limit: 100})
	e.ok("ListJobRevisions", err)
	if len(replaced) != 0 {
		e.Errorf("ListJobRevisions = %+v, want no first revision listed among the replaced ones", replaced)
	}
}

// RunCorrectedBackfill guards the record of the instances ever corrected
// on a database made before it: an edit published and undone, and another
// published, before the record existed, are found from what the database
// still holds once the migration that adds it runs, as is an edit a
// restore took from its record that says undone, whose row is abandoned;
// an instance never corrected is not. downgrade takes the record away and marks its
// migration not applied.
func RunCorrectedBackfill(t *testing.T, open OpenEvents, downgrade func(tb testing.TB, p tenant.Pipeline)) {
	s := open(t, SuiteTenant)
	e := &cenv{senv: &senv{eenv: &eenv{penv: &penv{env: &env{T: t, s: s, ctx: context.Background()}, p: s}, ev: s}}}
	e.setupTwo()
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListSeries", err)
	var targets []tenant.CorrectionTarget
	for _, sc := range seriesList.Items {
		targets = append(targets, tenant.CorrectionTarget{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label})
	}
	if len(targets) < 3 {
		e.Fatalf("the archive holds %d series, want 3", len(targets))
	}
	undone, undoneTargets, err := e.prepareEdit(targets[0], 500)
	e.ok("PrepareCorrection of the edit undone", err)
	e.commitEdit(undone, undoneTargets, 600)
	sc, err := e.p.CatalogSeries(e.ctx, targets[0].Path())
	e.ok("CatalogSeries", err)
	ed := e.editsOf()
	_, err = ed.BeginEditUndo(e.ctx, undone.ID, "the description was right", at(700), e.audit(), nil)
	e.ok("BeginEditUndo", err)
	_, err = ed.UndoEdit(e.ctx, tenant.EditUndo{ID: undone.ID, Now: at(710), Manifests: map[string]tenant.SHA256{sc.SeriesUID: sum(9710)}})
	e.ok("UndoEdit", err)
	kept, keptTargets, err := e.prepareEdit(targets[1], 800)
	e.ok("PrepareCorrection of the edit kept", err)
	e.commitEdit(kept, keptTargets, 900)
	never, err := e.editsOf().EditTargets(e.ctx, targets[2], tenant.MaxEditInstances)
	e.ok("EditTargets of the series never corrected", err)
	// An edit a restore took from its record that says undone, with no
	// row: made abandoned, it owns no revision.
	rs, ok := s.(tenant.Restoring)
	if !ok {
		e.Fatal("the store does not implement tenant.Restoring")
	}
	adopted := uidOf(3, 990)
	x := &xenv{cenv: e, rs: rs}
	x.adoptAs(record.Correction{ID: e.newID(1000), Kind: record.KindEdit, Level: record.LevelSeries,
		Series: []record.Series{{Patient: "pat-z", Study: "stu-z", Series: "ser-z", StudyUID: uidOf(1, 990), SeriesUID: uidOf(2, 990)}},
		Edits: []record.Replacement{{SOPInstanceUID: adopted, OldRevision: 1, NewRevision: 2, OldSHA256: hexSum(990), NewSHA256: hexSum(991),
			SeriesUID: uidOf(2, 990)}}}, record.StateUndone, 1000)

	downgrade(t, e.p)
	e.ok("Migrate", e.p.Migrate(e.ctx))

	corrected := append(append(targetUIDs(undoneTargets), targetUIDs(keptTargets)...), adopted)
	want := map[string]bool{}
	for _, u := range corrected {
		want[u] = true
	}
	e.wantCorrected("after the upgrade", append(corrected, targetUIDs(never)...), want)
}

// testEverCorrectedLasts guards how long the record of an instance ever
// corrected lasts, and what it names: a replace's publish records its
// instance with the replace's id; the replace's purge, a delete of the
// instance's study, that delete's purge, and the instance received again
// after its arrivals are allowed all keep it, still naming the replace; a
// lookup of more than MaxCorrectedProbe UIDs is refused.
func testEverCorrectedLasts(e *cenv) {
	_, b := e.setupTwo()
	in := b.files[0]
	q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineDifferentFile, Receiver: "recv", ReceptionID: b.r.ID,
		Size: 777, SHA256: sum(4242), KeptSHA256: sum(4243), SOPClassUID: in.SOPClassUID, SOPInstanceUID: in.SOPInstanceUID,
		StudyUID: in.StudyUID, SeriesUID: in.SeriesUID, TransferSyntaxUID: in.TransferSyntaxUID, Incoming: "quarantine/q1",
		ContentKept: true, Quarantined: at(400)}
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	replace, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(500), Kind: record.KindReplace, Quarantine: q.ID,
		NewSHA256: sum(5000), NewSize: 780, RestoreLine: []byte(`{"line":1}`), Reason: "corrected re-send", Now: at(500)}, e.audit(), nil)
	e.ok("PrepareCorrection of a replace", err)
	e.wantCorrected("a replace prepared", []string{in.SOPInstanceUID}, nil)
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: replace.ID, Now: at(600), Grace: grace,
		Manifests: map[string]tenant.SHA256{in.SeriesUID: sum(6000)}, Replaced: &tenant.InstanceProvenance{}})
	e.ok("CommitCorrection of a replace", err)
	e.wantCorrectedBy("after the replace", replace.ID, in.SOPInstanceUID)
	e.wantCorrected("an instance of the study never corrected", []string{b.files[1].SOPInstanceUID}, nil)

	e.purgeNow(replace.ID, 700)
	e.wantCorrectedBy("after the replace's purge", replace.ID, in.SOPInstanceUID)

	del := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 800)
	e.commit(del.ID, 810, nil)
	e.wantCorrectedBy("after a delete of its study", replace.ID, in.SOPInstanceUID)
	e.purgeNow(del.ID, 900)
	e.wantCorrectedBy("after the delete's purge", replace.ID, in.SOPInstanceUID)

	for _, h := range e.wantState(del.ID, record.StatePurged).Holds {
		_, err := e.p.AllowArrivals(e.ctx, del.ID, h, "consent given again", at(950), e.audit(), nil)
		e.ok("AllowArrivals", err)
	}
	again := e.archive("recv", 2, 1, 2, 10000, at(1000), "stu-2")
	e.finish(again)
	if again.files[0].SOPInstanceUID != in.SOPInstanceUID {
		e.Fatalf("the study received again holds %s first, want %s", again.files[0].SOPInstanceUID, in.SOPInstanceUID)
	}
	e.wantCorrectedBy("after the instance is received again", replace.ID, in.SOPInstanceUID)

	many := make([]string, tenant.MaxCorrectedProbe+1)
	for i := range many {
		many[i] = uidOf(3, 50000+i)
	}
	_, err = e.everCorrectedOf().EverCorrected(e.ctx, many)
	e.wantKind("EverCorrected of more than MaxCorrectedProbe UIDs", err, fault.Invalid)
}
