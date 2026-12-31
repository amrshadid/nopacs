// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The labels prepared records and corrections would both have, and what the
// purge of a delete leaves of the records.

// wantHeldByPrepared fails unless err is the Conflict of a label of the level
// that a waiting record holds, naming no label and saying what to do.
func (e *penv) wantHeldByPrepared(what, level string, err error) {
	e.Helper()
	e.wantKind(what, err, fault.Conflict)
	var c *tenant.LabelConflict
	if !errors.As(err, &c) || c.Label != level || c.Fault != tenant.FaultHeldByPrepared {
		e.Errorf("%s: the refusal is %v, want the %s's label held by a prepared record", what, err, level)
		return
	}
	m := fault.Message(err)
	if !strings.Contains(m, "remove it") || strings.Contains(strings.ToLower(m), "stu-") || strings.Contains(strings.ToLower(m), "pat-") {
		e.Errorf("%s: the refusal says %q, want what to do and no label", what, m)
	}
}

// removePrepared removes the waiting study.
func (e *penv) removePrepared(id string) {
	e.Helper()
	_, err := e.p.RemovePreparedStudy(e.ctx, id, e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
}

// testPreparedLabelNotRelabeled guards the labels of waiting records against a
// relabel: a study is not given that of a study waiting under its patient, nor
// a patient that of a waiting patient, whatever the case of the letters; the
// records still wait. The label under another patient, and the label once its
// record is removed, are free.
func testPreparedLabelNotRelabeled(e *cenv) {
	e.setupMove()
	study := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	waits := e.prepare(newPreparedStudy("pat-01", "stu-7", 50, 400))
	e.prepare(newPreparedStudy("pat-02", "stu-8", 51, 401))
	alone, err := e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-05", 402), e.audit(), nil)
	e.ok("CreatePreparedPatient", err)
	for i, to := range []string{"stu-7", "STU-7"} {
		_, _, err := e.prepareRelabel(study, to, 500+i)
		e.wantHeldByPrepared("a study relabeled to "+to, "study", err)
	}
	for i, to := range []string{"pat-05", "PAT-05"} {
		_, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, to, 510+i)
		e.wantHeldByPrepared("a patient relabeled to "+to, "patient", err)
	}
	if n := e.reconcile(520); n != 0 {
		e.Errorf("after the refusals the look changed %d records, want none", n)
	}
	e.wantStudyState("after the refusals", waits.ID, tenant.PreparedWaiting)

	c, _, err := e.prepareRelabel(study, "stu-8", 530)
	e.ok("a relabel to a label waiting under another patient", err)
	e.commit(c.ID, 531, nil)
	e.purgeNow(c.ID, 532)
	e.removePrepared(waits.ID)
	c, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-8"}, "stu-7", 540)
	e.ok("a relabel to the label of a record removed", err)
	e.commit(c.ID, 541, nil)
	e.purgeNow(c.ID, 542)
	_, err = e.p.RemovePreparedPatient(e.ctx, alone.ID, e.audit(), nil)
	e.ok("RemovePreparedPatient", err)
	_, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-05", 550)
	e.ok("a relabel to the label of a patient removed", err)
}

// testPreparedLabelLeftByAPatient guards a study that waits under a label
// whose patient was deleted for good, so that no patient's record holds it:
// another patient is not given the label, which would make the study its own.
func testPreparedLabelLeftByAPatient(e *cenv) {
	e.setupMove()
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01"}, 500)
	e.commit(d.ID, 502, nil)
	e.purgeNow(d.ID, 510)
	_, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-02"}, "pat-01", 520)
	e.wantHeldByPrepared("a patient relabeled to the label a study waits under", "patient", err)
	e.wantStudyState("after the refusal", s.ID, tenant.PreparedWaiting)
}

// testPreparedLabelNotMoved guards the label of a study waiting under a
// patient against a study moved, or a patient merged, into it: the preview
// lists it whatever the case of its letters and the move is refused, the
// record still waiting. Once the record has another label the move goes on.
func testPreparedLabelNotMoved(e *cenv) {
	e.setupMove()
	s := e.prepare(newPreparedStudy("pat-02", "STU-1", 50, 400))
	for i, target := range []tenant.CorrectionTarget{{Patient: "pat-01", Study: "stu-1"}, {Patient: "pat-01"}} {
		p, err := e.p.PreviewMove(e.ctx, target, "pat-02", at(500+10*i))
		e.ok("PreviewMove", err)
		if !slices.Equal(p.Clashes, []string{"stu-1"}) {
			e.Errorf("the preview of %+v lists the labels %v, want stu-1", target, p.Clashes)
		}
		_, _, err = e.prepareMove(target, "pat-02", 501+10*i)
		e.wantHeldByPrepared("a move into the patient", "study", err)
	}
	e.reconcile(530)
	s = e.wantStudyState("after the refusals", s.ID, tenant.PreparedWaiting)
	_, err := e.p.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: s.ID, Label: "stu-5", SetLabel: true, IfUpdated: s.Updated, Now: at(540)}, e.audit(), nil)
	e.ok("UpdatePreparedStudy", err)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 550)
	e.ok("a move once the record has another label", err)
	e.commitMove(c, 560)
}

// testPreparedMergeInto guards a merge into a patient that was itself prepared
// and has another study waiting: it goes on, and the study waits as before.
// An edit of the patient's files is not asked about the records either.
func testPreparedMergeInto(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	into := e.prepare(newPreparedStudy("pat-07", "stu-7", 5, 200))
	e.archiveIdentified(5, into)
	waits := e.prepare(newPreparedStudy("pat-07", "stu-8", 6, 201))
	edit, targets, err := e.prepareEdit(tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-7"}, 1100)
	e.ok("PrepareCorrection of an edit", err)
	e.commitEdit(edit, targets, 1101)
	e.purgeNow(edit.ID, 1102)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-07", 1200)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 1210)
	e.purgeNow(c.ID, 1220)
	e.reconcile(1230)
	e.wantPatientOf("after the merge", waits.ID, "pat-07", into.PatientID)
	e.wantStudyState("after the merge", into.ID, tenant.PreparedFilled)
}

// testPreparedLabelToFollow guards the label a waiting study is about to take
// with its patient, before the sweep gives it: relabeled, or merged into
// another patient, the patient's new label and the study's are not prepared
// again, by a create or a change, and no archived study is given them.
// Otherwise the study that waited first would be ended.
func testPreparedLabelToFollow(e *cenv) {
	e.setupMove()
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	n := 60
	refused := func(what, patient string, seconds int) {
		e.Helper()
		n++
		_, err := e.p.CreatePreparedStudy(e.ctx, newPreparedStudy(patient, "Stu-5", n, seconds), e.audit(), nil)
		e.wantKind(what+": a create", err, fault.Conflict)
		n++
		other := e.prepare(newPreparedStudy(patient, "stu-6", n, seconds))
		_, err = e.p.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: other.ID, Label: "stu-5", SetLabel: true, IfUpdated: other.Updated,
			Now: at(seconds + 1)}, e.audit(), nil)
		e.wantKind(what+": a change", err, fault.Conflict)
		e.removePrepared(other.ID)
	}
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-03", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	refused("after a relabel", "pat-03", 510)
	_, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-03", Study: "stu-1"}, "stu-5", 520)
	e.wantHeldByPrepared("after a relabel: a study relabeled", "study", err)

	c, _, err = e.prepareMove(tenant.CorrectionTarget{Patient: "pat-03"}, "pat-02", 530)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 540)
	refused("while a merge can be undone", "pat-02", 550)
	_, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9"}, "stu-5", 560)
	e.wantHeldByPrepared("while a merge can be undone: a study relabeled", "study", err)
	e.purgeNow(c.ID, 570)
	e.reconcile(580)
	if got := e.wantStudyState("once the merge is purged", s.ID, tenant.PreparedWaiting); got.PatientLabel != "pat-02" {
		e.Errorf("the study waits under %s, want pat-02", got.PatientLabel)
	}
}

// testPreparedLabelsAnUndoNeeds guards the labels a move left while it can be
// undone: nothing is prepared under them, by a create or a change, whatever the
// case of their letters, so the undo finds them free; once the move is purged
// they can be prepared.
func testPreparedLabelsAnUndoNeeds(e *cenv) {
	e.setupMove()
	study := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	refused := func(l string, n int, seconds int) {
		e.Helper()
		_, err := e.p.CreatePreparedStudy(e.ctx, newPreparedStudy("pat-01", l, n, seconds), e.audit(), nil)
		var by *tenant.LabelConflict
		if !errors.As(err, &by) || by.Fault != tenant.FaultHeldByCorrection {
			e.Errorf("a study prepared under %s, which the move left, answers %v, want held by the move", l, err)
		}
	}
	c, _, err := e.prepareMove(study, "pat-02", 500)
	e.ok("PrepareCorrection of a move", err)
	e.commitMove(c, 510)
	refused("stu-1", 60, 520)
	refused("STU-1", 61, 521)
	other := e.prepare(newPreparedStudy("pat-01", "stu-6", 62, 522))
	_, err = e.p.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: other.ID, Label: "stu-1", SetLabel: true, IfUpdated: other.Updated, Now: at(523)}, e.audit(), nil)
	e.wantKind("a waiting study given the label the move left", err, fault.Conflict)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "by mistake", at(530), e.audit(), nil)
	e.ok("UndoCorrection", err)
	if _, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1"); err != nil {
		e.Errorf("after the undo the study is not under its labels: %v", err)
	}
	e.reconcile(540)
	e.wantStudyState("after the undo", other.ID, tenant.PreparedWaiting)

	c, _, err = e.prepareMove(study, "pat-02", 550)
	e.ok("PrepareCorrection of a second move", err)
	e.commitMove(c, 560)
	e.purgeNow(c.ID, 570)
	e.prepare(newPreparedStudy("pat-01", "stu-1", 63, 580))
}

// wantPreparedPatient fails unless the tenant holds the record of the prepared
// patient, or, not there, holds none.
func (e *penv) wantPreparedPatient(what, id string, there bool) {
	e.Helper()
	_, err := e.p.PreparedPatient(e.ctx, id)
	if there && err != nil || !there && fault.KindOf(err) != fault.NotFound {
		e.Errorf("%s: the patient's record answers %v, want it there: %v", what, err, there)
	}
}

// wantPreparedGone fails unless the tenant holds no record of the study.
func (e *penv) wantPreparedGone(what, id string) {
	e.Helper()
	if _, err := e.p.PreparedStudy(e.ctx, id); fault.KindOf(err) != fault.NotFound {
		e.Errorf("%s: the study's record answers %v, want none", what, err)
	}
}

// archivedPrepared prepares study n under the labels and archives it, every
// patient's files of one person.
func (e *cenv) archivedPrepared(patient, study string, n int) tenant.PreparedStudy {
	e.Helper()
	s := e.prepare(newPreparedStudy(patient, study, n, 200+n))
	e.archiveOf(n, s, joinDigest(900))
	return s
}

// deleteFor deletes the target at the second given and returns the delete.
func (e *cenv) deleteFor(seconds int, target tenant.CorrectionTarget) tenant.Correction {
	e.Helper()
	c := e.prepareDelete(target, seconds)
	return e.commit(c.ID, seconds+2, nil)
}

// testPreparedGoneWithThePurge guards the labels of a prepared study deleted:
// its record stays through the grace period, for an undo, and goes with the
// purge, that of its patient only with the last study. The end of a purge
// asked for again changes nothing more.
func testPreparedGoneWithThePurge(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	one, two := e.archivedPrepared("pat-07", "stu-1", 5), e.archivedPrepared("pat-07", "stu-2", 6)
	whole := e.archivedPrepared("pat-08", "stu-1", 7)
	target := tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-1"}

	c := e.deleteFor(2000, target)
	e.wantStudyState("in the grace period", one.ID, tenant.PreparedFilled)
	_, err := e.p.UndoCorrection(e.ctx, c.ID, "by mistake", at(2010), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantStudyState("after the undo", one.ID, tenant.PreparedFilled)
	e.wantPreparedPatient("after the undo", one.PatientID, true)

	c = e.deleteFor(2020, target)
	e.purgeNow(c.ID, 2030)
	left := func(what string) {
		e.Helper()
		e.wantPreparedGone(what, one.ID)
		e.wantStudyState(what+": the patient's other study", two.ID, tenant.PreparedFilled)
		e.wantPreparedPatient(what+": a patient with a study left", one.PatientID, true)
	}
	left("after the purge")
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: at(2040)})
	e.ok("FinishPurge again", err)
	left("after its end again")

	c = e.deleteFor(2050, tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-2"})
	e.wantPreparedPatient("in the grace period of the last study", two.PatientID, true)
	e.purgeNow(c.ID, 2060)
	e.wantPreparedGone("the last study", two.ID)
	e.wantPreparedPatient("with its last study", two.PatientID, false)

	c = e.deleteFor(2070, tenant.CorrectionTarget{Patient: "pat-08"})
	e.wantStudyState("in the grace period of its patient", whole.ID, tenant.PreparedFilled)
	e.purgeNow(c.ID, 2080)
	e.wantPreparedGone("a study of a patient deleted", whole.ID)
	e.wantPreparedPatient("a patient deleted", whole.PatientID, false)
}

// testPreparedPatientOutlivesAPurge guards the record of a prepared patient a
// purge takes a study of. It stays while the delete of another study can be
// undone, though the catalog has nothing of the patient, and while a reception
// was given its id; and that of a patient merged into another goes with the
// other's, never before.
func testPreparedPatientOutlivesAPurge(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	one, two := e.archivedPrepared("pat-07", "stu-1", 5), e.archivedPrepared("pat-07", "stu-2", 6)
	first := e.deleteFor(2000, tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-1"})
	last := e.deleteFor(2010, tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-2"})
	e.purgeNow(last.ID, 2020)
	e.wantPreparedGone("the study purged", two.ID)
	e.wantStudyState("the study whose delete can be undone", one.ID, tenant.PreparedFilled)
	e.wantPreparedPatient("while the other delete can be undone", one.PatientID, true)
	e.purgeNow(first.ID, 2030)
	e.wantPreparedGone("the other study", one.ID)
	e.wantPreparedPatient("once both are purged", one.PatientID, false)

	arriving := e.archivedPrepared("pat-08", "stu-1", 7)
	c := e.deleteFor(2100, tenant.CorrectionTarget{Patient: "pat-08"})
	r := e.identifyWith(8, "pat-08", "stu-rule", tenant.PreparedIDs{Patient: arriving.PatientID})
	e.purgeNow(c.ID, 2110)
	e.wantPreparedGone("a study of the patient files arrive for", arriving.ID)
	e.wantPreparedPatient("while a reception has its id", arriving.PatientID, true)
	_, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quarantine, At: at(2120)}, nil)
	e.ok("StepReception quarantine", err)

	merged, into := e.archivedPrepared("pat-10", "stu-1", 12), e.archivedPrepared("pat-11", "stu-2", 13)
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-10"}, "pat-11", 2200)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 2210)
	e.purgeNow(m.ID, 2220)
	c = e.deleteFor(2230, tenant.CorrectionTarget{Patient: "pat-11", Study: "stu-1"})
	e.purgeNow(c.ID, 2240)
	e.wantPreparedGone("a study that came with a merge", merged.ID)
	e.wantPreparedPatient("a patient merged into one with a study left", merged.PatientID, true)
	c = e.deleteFor(2250, tenant.CorrectionTarget{Patient: "pat-11"})
	e.purgeNow(c.ID, 2260)
	e.wantPreparedPatient("the patient merged, once the other is deleted", merged.PatientID, false)
	e.wantPreparedPatient("the other", into.PatientID, false)
}

// RunPreparedBeforePublish guards the publish of a relabel and of a move, on a
// store open makes, against a record that came to hold the new label after the
// correction was prepared, as in a database written before the prepare looked
// for one: it is refused as the prepare refuses it, the correction still
// prepared and the record still waiting. label gives the waiting study another
// label in the database itself, since no call of the store would.
func RunPreparedBeforePublish(t *testing.T, open OpenEvents, label func(tb testing.TB, p tenant.Pipeline, id, made string)) {
	s := open(t, SuiteTenant)
	e := &cenv{senv: &senv{eenv: &eenv{penv: &penv{env: &env{T: t, s: s, ctx: context.Background()}, p: s}, ev: s}}}
	e.setupMove()
	under, into := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400)), e.prepare(newPreparedStudy("pat-02", "stu-6", 51, 401))
	publish := func(what string, c tenant.Correction, waits, made string, seconds int) {
		t.Helper()
		label(t, s, waits, made)
		_, err := e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(seconds), Grace: grace})
		e.wantHeldByPrepared(what, "study", err)
		e.wantState(c.ID, record.StatePrepared)
		e.reconcile(seconds + 1)
		e.wantStudyState(what, waits, tenant.PreparedWaiting)
		_, err = e.p.AbandonCorrection(e.ctx, c.ID, "refused", at(seconds+2))
		e.ok("AbandonCorrection", err)
	}
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-7", 500)
	e.ok("PrepareCorrection of a relabel", err)
	publish("the publish of a relabel", c, under.ID, "stu-7", 510)
	c, _, err = e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 520)
	e.ok("PrepareCorrection of a move", err)
	publish("the publish of a move", c, into.ID, "stu-1", 530)
}
