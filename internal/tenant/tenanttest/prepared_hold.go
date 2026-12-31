// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a prepared record is told of the corrections, the deletes and the
// receptions that have what it names.

// wantPatientNow fails unless the patient of the id is where want says.
func (e *penv) wantPatientNow(what, id string, want tenant.PreparedPatientNow) {
	e.Helper()
	got, err := e.p.PreparedPatientNow(e.ctx, id)
	if err != nil || got != want {
		e.Errorf("%s: the patient is %+v (%v), want %+v", what, got, err, want)
	}
}

// wantStudyTaken fails unless StudyIDTaken answers want of the id.
func (e *penv) wantStudyTaken(what, id string, want bool) {
	e.Helper()
	if got, err := e.p.StudyIDTaken(e.ctx, id); err != nil || got != want {
		e.Errorf("%s: the study's id is taken %v (%v), want %v", what, got, err, want)
	}
}

// testPreparedPatientNow guards where a prepared record's patient is said to
// be: one waiting is nowhere; one archived has the catalog's label, through a
// relabel; one a merge absorbed is held by the merge until it is purged, and
// only then the patient that absorbed it, since an undo would bring it back;
// one a delete hides is held by the delete until its undo or its purge. The id
// of a study so hidden is taken, so nothing else is given it, in the catalog or
// prepared.
func testPreparedPatientNow(e *cenv) {
	e.setupMove()
	from, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient", err)
	into, err := e.p.CatalogPatient(e.ctx, "pat-02")
	e.ok("CatalogPatient", err)
	study, err := e.p.CatalogStudy(e.ctx, "pat-02", "stu-9")
	e.ok("CatalogStudy", err)
	waiting := e.prepare(newPreparedStudy("pat-05", "stu-1", 50, 400))
	e.wantPatientNow("a patient waiting", waiting.PatientID, tenant.PreparedPatientNow{})
	e.wantStudyTaken("a study waiting", waiting.ID, false)
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-03", 450)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 451, nil)
	e.wantPatientNow("a patient relabeled", from.ID, tenant.PreparedPatientNow{Label: "pat-03", ID: from.ID})
	e.purgeNow(c.ID, 452)

	c, _, err = e.prepareMove(tenant.CorrectionTarget{Patient: "pat-03"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 510)
	e.wantPatientNow("while the merge can be undone", from.ID,
		tenant.PreparedPatientNow{Hold: tenant.CorrectionHold{Correction: c.ID, Level: "patient"}})
	e.purgeNow(c.ID, 520)
	now := tenant.PreparedPatientNow{Label: "pat-02", ID: into.ID}
	e.wantPatientNow("once the merge is purged", from.ID, now)

	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-02"}, 600)
	e.commit(d.ID, 602, nil)
	hidden := tenant.PreparedPatientNow{Hold: tenant.CorrectionHold{Correction: d.ID, Level: "patient"}}
	e.wantPatientNow("while the delete can be undone", into.ID, hidden)
	e.wantPatientNow("while the delete of the patient that absorbed it can be undone", from.ID, hidden)
	e.wantStudyTaken("a study a delete hides", study.ID, true)
	reused := newPreparedStudy("pat-06", "stu-1", 51, 603)
	reused.ID = study.ID
	_, err = e.p.CreatePreparedStudy(e.ctx, reused, e.audit(), nil)
	e.wantKind("a study prepared with the id of a hidden one", err, fault.Conflict)
	patient := newPreparedPatient("pat-06", 604)
	patient.ID = into.ID
	_, err = e.p.CreatePreparedPatient(e.ctx, patient, e.audit(), nil)
	e.wantKind("a patient prepared with the id of a hidden one", err, fault.Conflict)
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "by mistake", at(610), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantPatientNow("once the delete is undone", from.ID, now)

	d = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-02"}, 700)
	e.commit(d.ID, 702, nil)
	e.purgeNow(d.ID, 710)
	e.wantPatientNow("once the delete is purged", from.ID, tenant.PreparedPatientNow{})
	e.wantStudyTaken("a study purged", study.ID, false)
	_, err = e.p.PreparedPatientNow(e.ctx, study.ID)
	e.wantKind("a study's id asked as a patient's", err, fault.Invalid)
	_, err = e.p.StudyIDTaken(e.ctx, into.ID)
	e.wantKind("a patient's id asked as a study's", err, fault.Invalid)
}

// testPreparedDeleted guards a delete for good against preparing what it
// names: neither a patient nor a study is prepared under the deleted patient's
// label, whatever the case of its letters, nor a study of a deleted study's
// UID, in either form the archive could hold it in, when made or bound; the
// refusal names the correction and no UID. Each value allowed to arrive again
// may be prepared, and only that one.
func testPreparedDeleted(e *cenv) {
	e.setupTwo()
	early := e.prepare(newPreparedStudy("pat-08", "stu-1", 50, 400))
	minted := newPreparedStudy("pat-08", "stu-2", 51, 401)
	minted.UIDGiven = false
	e.prepare(minted)
	upper, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "PAT-02", 450)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(upper.ID, 451, nil)
	e.purgeNow(upper.ID, 452)
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "PAT-02"}, 500)
	e.commit(c.ID, 502, nil)
	e.purgeNow(c.ID, 510)
	refused := func(what string, err error) {
		e.Helper()
		e.wantPrecondition(what, err)
		if err != nil && (!strings.Contains(err.Error(), c.ID) || strings.Contains(err.Error(), uidOf(1, 1))) {
			e.Errorf("%s: the refusal is %q, want it to name the correction and no UID", what, err)
		}
	}
	create := func(s tenant.NewPreparedStudy) error {
		_, err := e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
		return err
	}
	received := newPreparedStudy("pat-09", "stu-9", 1, 600)
	received.UID = tenant.NewPreparedUID(joinDigest(700), joinDigest(701), "2.25.7000", uidOf(1, 1))
	for _, l := range []string{"pat-02", "PAT-02"} {
		_, err := e.p.CreatePreparedPatient(e.ctx, newPreparedPatient(l, 600), e.audit(), nil)
		refused("a patient under the deleted label "+l, err)
		refused("a study under the deleted label "+l, create(newPreparedStudy(l, "stu-7", 60, 600)))
	}
	refused("a study of a deleted UID", create(newPreparedStudy("pat-09", "stu-9", 1, 600)))
	refused("a study of a deleted UID as received", create(received))
	_, err = e.p.BindPreparedStudy(e.ctx, minted.ID, preparedUID(1), mintedAs(1), at(600), e.audit(), nil)
	refused("a deleted UID bound", err)
	e.wantStudyState("a study prepared elsewhere before", early.ID, tenant.PreparedWaiting)

	allow := func(kind, value string, s int) {
		e.Helper()
		_, err := e.p.AllowArrivals(e.ctx, c.ID, tenant.HeldValue{Kind: kind, Value: value}, "consent given again", at(s), e.audit(), nil)
		e.ok("AllowArrivals", err)
	}
	allow("patient", "PAT-02", 700)
	_, err = e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("PAT-02", 701), e.audit(), nil)
	e.ok("a patient under the label allowed", err)
	refused("a study of a UID still deleted", create(newPreparedStudy("PAT-02", "stu-9", 1, 702)))
	allow("study", uidOf(1, 1), 703)
	e.ok("a study of the UID allowed", create(newPreparedStudy("PAT-02", "stu-9", 1, 704)))
}

// testPreparedRemovalWhileArriving guards the records of files being
// archived: neither the study nor its patient is removed by hand while a
// reception that has not ended has the id, since the rest of the study's files
// would then be named by the naming rule; once it ended they can be.
func testPreparedRemovalWhileArriving(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	lone, err := e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-03", 10), e.audit(), nil)
	e.ok("CreatePreparedPatient", err)
	open := []tenant.Reception{e.identifyWith(1, "pat-01", "stu-1", tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}),
		e.identifyWith(3, "pat-03", "stu-rule", tenant.PreparedIDs{Patient: lone.ID})}
	_, err = e.p.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil)
	e.wantPrecondition("removing a study arriving", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, lone.ID, e.audit(), nil)
	e.wantPrecondition("removing a patient whose files are arriving", err)
	for _, r := range open {
		_, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quarantine, At: at(1000)}, nil)
		e.ok("StepReception quarantine", err)
	}
	_, err = e.p.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil)
	e.ok("removing the study once its reception ended", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, lone.ID, e.audit(), nil)
	e.ok("removing the patient once its reception ended", err)
}

// testPreparedEndedThenFilled guards a record ended while its files were being
// archived: the catalog holds its id once they are, so the commit fills it all
// the same, the study's record and the patient's, and neither goes on saying
// that its files are elsewhere.
func testPreparedEndedThenFilled(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-05", "stu-1", 4, 912))
	e.archiveAs(6, "pat-05", "stu-1", freshIDs())
	e.reconcile(1000)
	e.wantStudyState("a study whose labels were taken", s.ID, tenant.PreparedExpired)
	patient := func(want tenant.PreparedState) {
		e.Helper()
		p, err := e.p.PreparedPatient(e.ctx, s.PatientID)
		if err != nil || p.State != want || want == tenant.PreparedFilled && (p.Cause != "" || p.Filled.IsZero()) {
			e.Errorf("the patient's record is %+v (%v), want %s", p, err, want)
		}
	}
	patient(tenant.PreparedExpired)
	e.archiveAs(4, "pat-06", "stu-1", tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()})
	if got := e.wantStudyState("once its files were archived", s.ID, tenant.PreparedFilled); got.Cause != "" || got.Filled.IsZero() {
		e.Errorf("the study's record is %+v, want no cause and the time it was filled", got)
	}
	patient(tenant.PreparedFilled)
}

// testPreparedFollowsNoOther guards a study whose patient, relabeled and then
// deleted, left its old label to a patient archived since: the study does not
// follow the label to the other patient while the delete can be undone, and
// has its own patient's new label once it is.
func testPreparedFollowsNoOther(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	own, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient", err)
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-02"}, 510)
	e.commit(d.ID, 512, nil)
	e.archiveAs(60, "pat-01", "stu-new", freshIDs())
	e.reconcile(1200)
	e.wantPatientOf("while the delete can be undone", s.ID, "pat-01", own.ID)
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "by mistake", at(1210), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.reconcile(1220)
	e.wantPatientOf("once it is undone", s.ID, "pat-02", own.ID)
}
