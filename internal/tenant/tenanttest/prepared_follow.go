// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// How a prepared record stays true while the catalog, the receptions and the
// clock change around it.

// trustClock has retention's clock trusted at the second given, so records may
// end by it.
func (e *penv) trustClock(seconds int) {
	e.Helper()
	r, ok := e.p.(tenant.Retention)
	if !ok {
		e.Fatal("the store keeps no retention clock")
	}
	_, err := r.CheckRetentionClock(e.ctx, tenant.RetentionClockCheck{Now: at(seconds), MaxStep: 30 * 24 * time.Hour, Notice: notice})
	e.ok("CheckRetentionClock", err)
}

// reconcile brings the prepared records in step at the second given until
// nothing changes, and returns how many it changed.
func (e *penv) reconcile(seconds int) int {
	e.Helper()
	total := 0
	for range 20 {
		n, err := e.p.ReconcilePrepared(e.ctx, at(seconds), 10, e.endAudit)
		e.ok("ReconcilePrepared", err)
		if total += n; n == 0 {
			return total
		}
	}
	e.Fatalf("ReconcilePrepared still changes records after %d changes", total)
	return 0
}

// wantTakenElsewhere fails unless the study ended as archived under other labels, with
// one entry.
func (e *penv) wantTakenElsewhere(what, id string) {
	e.Helper()
	if s := e.wantStudyState(what, id, tenant.PreparedExpired); s.Cause != tenant.PreparedArchivedElsewhere {
		e.Errorf("%s: the cause is %q", what, s.Cause)
	}
	if got := e.endsOf(id); !slices.Equal(got, []string{string(tenant.PreparedArchivedElsewhere)}) {
		e.Errorf("%s: the entries give the causes %v, want one", what, got)
	}
}

// wantPatientOf fails unless the study waits under the patient of the label
// and the id.
func (e *penv) wantPatientOf(what, id, patient, patientID string) {
	e.Helper()
	s := e.wantStudyState(what, id, tenant.PreparedWaiting)
	if s.PatientLabel != patient || s.PatientID != patientID {
		e.Errorf("%s: the study waits under %s (%s), want %s (%s)", what, s.PatientLabel, s.PatientID, patient, patientID)
	}
	if got, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, patient, s.Label, at(600)); err != nil || !ok || got.ID != id {
		e.Errorf("%s: it is not found by its labels: %+v, %v, %v", what, got, ok, err)
	}
}

// identifyWith opens a reception of study n and identifies it with the labels
// and the prepared ids given.
func (e *penv) identifyWith(n int, patient, study string, ids tenant.PreparedIDs) tenant.Reception {
	e.Helper()
	r := e.openReception("recv-a", n, at(900+n))
	r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(901 + n)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(902 + n),
		PatientLabel: patient, StudyLabel: study, Storage: "store", Prepared: ids, PreparedUIDGiven: e.uidGiven(ids)}, nil)
	e.ok("StepReception identify", err)
	return r
}

// testPreparedLabelsArchived guards the labels of a waiting study against
// another study's files. While a reception not ended was given them, whatever
// the case of their letters, a study is not prepared under them; and one whose
// labels a commit took all the same is ended with its cause, so it does not
// hold them to its expiry for files no commit could archive there.
func testPreparedLabelsArchived(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	e.identifyWith(1, "pat-01", "stu-1", tenant.PreparedIDs{})
	for _, l := range [][2]string{{"pat-01", "stu-1"}, {"PAT-01", "Stu-1"}} {
		_, err := e.p.CreatePreparedStudy(e.ctx, newPreparedStudy(l[0], l[1], 2, 910), e.audit(), nil)
		e.wantPrecondition("a study prepared under the labels of files arriving", err)
	}
	e.prepare(newPreparedStudy("pat-01", "stu-9", 3, 911))

	s := e.prepare(newPreparedStudy("pat-05", "stu-1", 4, 912))
	kept := e.prepare(newPreparedStudy("pat-05", "", 5, 913))
	e.archiveAs(6, "pat-05", "STU-1", tenant.CatalogIDs{Patient: s.PatientID, Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()})
	if n := e.reconcile(1000); n != 1 {
		e.Errorf("the look changed %d records, want the study alone", n)
	}
	e.wantTakenElsewhere("the study whose labels were archived", s.ID)
	e.wantStudyState("the study with no label of its own", kept.ID, tenant.PreparedWaiting)
}

// testPreparedPatientsCase guards a study whose patient was archived in
// another letter case, by files the naming rule named: it takes the archived
// label and id, since no commit could archive it under its own, and its files
// then fill it.
func testPreparedPatientsCase(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	other := freshIDs()
	e.archiveAs(2, "PAT-01", "stu-rule", other)
	e.reconcile(1000)
	e.wantPatientOf("a patient archived in another case", s.ID, "PAT-01", other.Patient)
	e.archiveAs(1, "PAT-01", "stu-1", tenant.CatalogIDs{Patient: other.Patient, Study: s.ID, Series: tenant.NewSeriesID()})
	e.wantStudyState("once its files came", s.ID, tenant.PreparedFilled)
}

// testPreparedArriving guards the records whose files are being archived when
// their expiry comes: neither the study nor its patient is removed while the
// reception given their ids is open, though another study due is; the commit
// then fills them.
func testPreparedArriving(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	due := func(patient string, n int) tenant.PreparedStudy {
		s := newPreparedStudy(patient, "stu-1", n, 10)
		s.Expires = at(2000)
		return e.prepare(s)
	}
	arriving, idle := due("pat-01", 1), due("pat-02", 2)
	lone := newPreparedPatient("pat-03", 10)
	lone.Expires = at(2000)
	_, err := e.p.CreatePreparedPatient(e.ctx, lone, e.audit(), nil)
	e.ok("CreatePreparedPatient", err)
	e.identifyWith(1, "pat-01", "stu-1", tenant.PreparedIDs{Patient: arriving.PatientID, Study: arriving.ID})
	e.identifyWith(3, "pat-03", "stu-rule", tenant.PreparedIDs{Patient: lone.ID})
	e.trustClock(3000)
	if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(3000), 10, e.endAudit); err != nil || n != 2 {
		e.Errorf("the sweep removed %d (%v), want the idle study and its patient", n, err)
	}
	e.wantStudyState("the study whose files are being archived", arriving.ID, tenant.PreparedWaiting)
	for _, id := range []string{arriving.PatientID, lone.ID} {
		if _, err := e.p.PreparedPatient(e.ctx, id); err != nil {
			e.Errorf("a patient whose files are being archived was removed: %v", err)
		}
	}
	if _, err := e.p.PreparedStudy(e.ctx, idle.ID); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the idle study is still there: %v; the check would prove nothing", err)
	}
}

// testPreparedClock guards the records against a clock that jumped forward,
// before retention's own check saw the jump and after it paused for it: none
// is removed, and each is still matched to its files; put right, the clock
// ends them at their expiry again. Before any check none is removed.
func testPreparedClock(e *penv) {
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	sweep := func(what string, seconds, want int) {
		e.Helper()
		if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(seconds), 10, e.endAudit); err != nil || n != want {
			e.Fatalf("%s: the sweep removed %d (%v), want %d", what, n, err, want)
		}
	}
	found := func(what string, seconds int) {
		e.Helper()
		if got := e.matches(joinDigest(2), seconds); !slices.Equal(got, []string{s.ID}) {
			e.Errorf("%s: the digest finds %v, want the study", what, got)
		}
		if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "stu-1", at(seconds)); err != nil || !ok {
			e.Errorf("%s: the study is not found by its labels: %v", what, err)
		}
		if _, ok, err := e.p.WaitingPreparedPatient(e.ctx, "pat-01", at(seconds)); err != nil || !ok {
			e.Errorf("%s: the patient is not found by its label: %v", what, err)
		}
	}
	sweep("a clock never checked", 200000, 0)
	clock, ok := e.p.(tenant.Retention)
	if !ok {
		e.Fatal("the store keeps no retention clock")
	}
	check := func(seconds int) tenant.RetentionClock {
		e.Helper()
		c, err := clock.CheckRetentionClock(e.ctx, tenant.RetentionClockCheck{Now: at(seconds), MaxStep: time.Hour, Notice: notice})
		e.ok("CheckRetentionClock", err)
		return c
	}
	check(100)
	const jumped = 300 * 24 * 3600
	sweep("a jump not checked yet", jumped, 0)
	found("a jump not checked yet", jumped)
	if c := check(jumped); !c.Paused {
		e.Fatalf("the jump did not pause retention: %+v; the check would prove nothing", c)
	}
	sweep("a paused clock", jumped, 0)
	found("a paused clock", jumped)
	e.wantStudyState("after the jump", s.ID, tenant.PreparedWaiting)
}

// testPreparedHeld guards labels a correction not ended holds: a study or a
// patient cannot be prepared under them, since the correction's publish would
// meet it.
func testPreparedHeld(e *cenv) {
	e.setupTwo()
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-7", 500)
	e.ok("PrepareCorrection of a relabel", err)
	_, err = e.p.CreatePreparedStudy(e.ctx, newPreparedStudy("pat-01", "stu-7", 50, 510), e.audit(), nil)
	e.wantKind("a study under the labels a relabel takes", err, fault.Conflict)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	e.prepare(newPreparedStudy("pat-01", "stu-1", 50, 520))
	c, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-07", 530)
	e.ok("PrepareCorrection of a patient's relabel", err)
	_, err = e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-07", 540), e.audit(), nil)
	var by *tenant.LabelConflict
	if !errors.As(err, &by) || by.Correction != c.ID {
		e.Errorf("a patient prepared under the label a relabel takes answers %v, want held by %s", err, c.ID)
	}
}

// testPreparedFollowsRelabel guards a study waiting under an archived
// patient: through each relabel of the patient it takes the new label, its
// patient's id the same.
func testPreparedFollowsRelabel(e *cenv) {
	e.setupTwo()
	patient, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient", err)
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection", err)
	e.commit(c.ID, 501, nil)
	if n := e.reconcile(502); n != 1 {
		e.Errorf("after the relabel the look changed %d records, want the study", n)
	}
	e.wantPatientOf("after the relabel", s.ID, "pat-02", patient.ID)
	e.purgeNow(c.ID, 503)
	c, _, err = e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-02"}, "PAT-01", 510)
	e.ok("PrepareCorrection", err)
	e.commit(c.ID, 511, nil)
	e.reconcile(512)
	e.wantPatientOf("after the second", s.ID, "PAT-01", patient.ID)
}

// testPreparedFollowsMerge guards a study waiting under a patient a merge
// absorbed. While the merge can be undone the record stays as it was, since
// the undo brings its patient back; once it is purged the study is of the
// patient that absorbed it, and is ended when that patient's study has its
// label.
func testPreparedFollowsMerge(e *cenv) {
	e.setupMove()
	from, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient", err)
	into, err := e.p.CatalogPatient(e.ctx, "pat-02")
	e.ok("CatalogPatient", err)
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	taken := e.prepare(newPreparedStudy("pat-01", "stu-9", 51, 401))
	held := e.prepare(newPreparedStudy("pat-01", "stu-6", 52, 402))
	holder := e.prepare(newPreparedStudy("pat-02", "stu-6", 53, 403))
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 510)
	if n := e.reconcile(511); n != 0 {
		e.Errorf("while the merge can be undone the look changed %d records, want none", n)
	}
	e.wantPatientOf("while the merge can be undone", s.ID, "pat-01", from.ID)
	e.purgeNow(c.ID, 520)
	e.reconcile(530)
	e.wantPatientOf("once the merge is purged", s.ID, "pat-02", into.ID)
	e.wantTakenElsewhere("a study whose label the other patient's archived study has", taken.ID)
	e.wantTakenElsewhere("a study whose label the other patient's waiting study has", held.ID)
	e.wantPatientOf("the study that had the label", holder.ID, "pat-02", into.ID)
}

// testPreparedFollowsRemade guards a study waiting under a patient that was
// deleted for good and archived again: it waits under the patient there is
// now. While the delete can be undone it stays the deleted patient's.
func testPreparedFollowsRemade(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	old, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient", err)
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01"}, 500)
	e.commit(c.ID, 502, nil)
	e.reconcile(503)
	e.wantPatientOf("while the delete can be undone", s.ID, "pat-01", old.ID)
	e.purgeNow(c.ID, 510)
	made := freshIDs()
	e.archiveAs(60, "pat-01", "stu-new", made)
	e.reconcile(1200)
	e.wantPatientOf("once the patient was made again", s.ID, "pat-01", made.Patient)
}
