// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The records of prepared patients a purge had to leave, and what still needs
// one.

// sweepPurged removes, at the second given, what purges left, in passes of
// limit records, and returns how many went.
func (e *penv) sweepPurged(seconds, limit int) int {
	e.Helper()
	after, total := "", 0
	for range 100 {
		n, next, err := e.p.RemovePurgedPrepared(e.ctx, after, at(seconds), limit, e.endAudit)
		e.ok("RemovePurgedPrepared", err)
		if total += n; next == "" {
			return total
		}
		if next <= after {
			e.Fatalf("the look goes on after %s, behind %s", next, after)
		}
		after = next
	}
	e.Fatal("RemovePurgedPrepared never reached the last record")
	return 0
}

// leftByPurge archives study n of a prepared patient, and purges a delete of
// the patient while another reception, of study n+1, was given the ids of:
// what the purge leaves for it. It returns the study and that reception.
func (e *cenv) leftByPurge(patient string, n, seconds int, of func(tenant.PreparedStudy) tenant.PreparedIDs) (tenant.PreparedStudy, tenant.Reception) {
	e.Helper()
	s := e.archivedPrepared(patient, "stu-1", n)
	c := e.deleteFor(seconds, tenant.CorrectionTarget{Patient: patient})
	r := e.identifyWith(n+1, patient, "stu-rule", of(s))
	e.purgeNow(c.ID, seconds+5)
	return s, r
}

// patientOnly gives a reception the patient's id alone.
func patientOnly(s tenant.PreparedStudy) tenant.PreparedIDs {
	return tenant.PreparedIDs{Patient: s.PatientID}
}

// endWithNothing ends the reception with nothing archived.
func (e *penv) endWithNothing(r tenant.Reception, event reception.Event, seconds int) {
	e.Helper()
	step := tenant.ReceptionStep{ID: r.ID, From: r.State, Event: event, At: at(seconds)}
	if event == reception.Fail {
		step.Failure = "storage unreachable"
	}
	_, err := e.p.StepReception(e.ctx, step, nil)
	e.ok("StepReception "+string(event), err)
}

// wantStays fails unless the sweep leaves the patient's record as it is.
func (e *penv) wantStays(what, id string, seconds int) {
	e.Helper()
	if n := e.sweepPurged(seconds, 10); n != 0 {
		e.Errorf("%s: the sweep removed %d records, want none", what, n)
	}
	e.wantPreparedPatient(what, id, true)
}

// testPreparedLeftByAPurge guards the record of a prepared patient a purge
// left for a reception that had its id: it stays while that reception is open,
// and once it ended with nothing archived, its files held or failed, the sweep
// removes the record, with one entry of the server's that says why, and no
// event. Asked again it finds nothing, however few records a pass reads. The
// record of a prepared study needs no sweep: the purge itself takes it, a
// reception that has its id or not.
func testPreparedLeftByAPurge(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	both := func(s tenant.PreparedStudy) tenant.PreparedIDs {
		return tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}
	}
	held, r1 := e.leftByPurge("pat-07", 5, 2000, both)
	failed, r2 := e.leftByPurge("pat-08", 7, 2100, patientOnly)
	stays := e.archivedPrepared("pat-09", "stu-1", 9)
	waits, err := e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-10", 2150), e.audit(), nil)
	e.ok("CreatePreparedPatient", err)
	e.wantPreparedGone("a purged study whose id a reception has", held.ID)
	e.wantStays("a patient with a reception open", held.PatientID, 2200)
	e.wantPreparedPatient("the other with a reception open", failed.PatientID, true)

	e.endWithNothing(r1, reception.Quarantine, 2210)
	e.endWithNothing(r2, reception.Fail, 2211)
	names, _ := e.preparedEvents()
	if n := e.sweepPurged(2220, 1); n != 2 {
		e.Errorf("the sweep removed %d records, want the two patients", n)
	}
	for _, s := range []tenant.PreparedStudy{held, failed} {
		e.wantPreparedPatient("once its reception ended", s.PatientID, false)
		if got := e.endsOf(s.PatientID); !slices.Equal(got, []string{string(tenant.PreparedDataPurged)}) {
			e.Errorf("the entries give the causes %v, want one of the purge", got)
		}
	}
	if now, _ := e.preparedEvents(); !slices.Equal(now, names) {
		e.Errorf("the sweep told the feed %v, want nothing new after %v", now, names)
	}
	e.wantPreparedPatient("an archived patient", stays.PatientID, true)
	e.wantPreparedPatient("a patient that waits", waits.ID, true)
	if n := e.sweepPurged(2230, 10); n != 0 {
		e.Errorf("the sweep again removed %d records, want none", n)
	}
	_, _, err = e.p.RemovePurgedPrepared(e.ctx, "", at(2240), 0, e.endAudit)
	e.wantKind("a sweep of no records", err, fault.Invalid)
	_, _, err = e.p.RemovePurgedPrepared(e.ctx, "nowhere", at(2240), 10, e.endAudit)
	e.wantKind("a sweep after what is no id", err, fault.Invalid)
}

// testPreparedStillNeeded guards what keeps the record of a prepared patient
// a purge took a study of: an archived study; the undo of a delete of another
// study; and the patient it was merged into, before and after the merge is
// purged. Each gone, the record goes with the sweep. Two things the rule asks
// are never alone, so no step here fails without them: a hidden patient has
// hidden studies, or is one a merge hides; and while that merge can be undone
// no delete takes the patient merged into out of the catalog.
func testPreparedStillNeeded(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	one := e.archivedPrepared("pat-07", "stu-1", 5)
	two := e.archivedPrepared("pat-07", "stu-2", 6)
	c := e.deleteFor(2000, tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-1"})
	e.purgeNow(c.ID, 2005)
	e.wantStays("with another study archived", one.PatientID, 2010)
	c = e.deleteFor(2020, tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-2"})
	e.wantStays("while a delete can be undone", two.PatientID, 2030)
	r := e.identifyWith(7, "pat-07", "stu-rule", patientOnly(one))
	e.purgeNow(c.ID, 2040)
	e.endWithNothing(r, reception.Quarantine, 2050)
	if n := e.sweepPurged(2060, 10); n != 1 {
		e.Errorf("with nothing left the sweep removed %d records, want the patient", n)
	}

	merged, into := e.archivedPrepared("pat-10", "stu-1", 12), e.archivedPrepared("pat-11", "stu-2", 13)
	d := e.deleteFor(2100, tenant.CorrectionTarget{Patient: "pat-10", Study: "stu-1"})
	_, err := e.p.UndoCorrection(e.ctx, d.ID, "by mistake", at(2110), e.audit(), nil)
	e.ok("UndoCorrection", err)
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-10"}, "pat-11", 2200)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 2210)
	e.wantStays("while a merge can be undone", merged.PatientID, 2220)
	e.purgeNow(m.ID, 2230)
	e.wantStays("merged into a patient that is archived", merged.PatientID, 2240)
	c = e.deleteFor(2250, tenant.CorrectionTarget{Patient: "pat-11"})
	r = e.identifyWith(14, "pat-11", "stu-rule", patientOnly(merged))
	e.purgeNow(c.ID, 2260)
	e.wantPreparedPatient("the patient merged into, purged", into.PatientID, false)
	e.wantStays("merged, with a reception open", merged.PatientID, 2270)
	e.endWithNothing(r, reception.Quarantine, 2280)
	if n := e.sweepPurged(2290, 10); n != 1 {
		e.Errorf("the sweep removed %d records, want the merged patient", n)
	}
	e.wantPreparedPatient("merged, with nothing left", merged.PatientID, false)
}

// testPreparedStudyWaitsUnderOneLeft guards a study prepared under the label
// of a patient whose data was purged while a reception had its id: once that
// reception ended the sweep takes the patient left, and never the one the
// study waits under.
func testPreparedStudyWaitsUnderOneLeft(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	left, r := e.leftByPurge("pat-07", 5, 2000, patientOnly)
	deletes, _, err := e.p.ListCorrections(e.ctx, tenant.CorrectionFilter{}, master.Page{Limit: 10})
	e.ok("ListCorrections", err)
	_, err = e.p.AllowArrivals(e.ctx, deletes[0].ID, tenant.HeldValue{Kind: tenant.HeldPatient, Value: "pat-07"}, "wanted again", at(2040), e.audit(), nil)
	e.ok("AllowArrivals", err)
	s := e.prepare(newPreparedStudy("pat-07", "stu-2", 20, 2050))
	e.endWithNothing(r, reception.Quarantine, 2060)
	if s.PatientID == left.PatientID {
		e.Error("the study waits under the patient deleted for good")
	}
	if n := e.sweepPurged(2070, 10); n != 1 {
		e.Errorf("the sweep removed %d records, want the patient left", n)
	}
	e.wantPreparedPatient("the patient left", left.PatientID, false)
	e.wantPreparedPatient("the patient the study waits under", s.PatientID, true)
}

// testRebuildHoldsPurgedPrepared guards the record of a prepared patient a
// purge left against a sweep while a rebuild has not ended, whose catalog may
// hold what the one in use does not; once it ended the sweep removes it.
func testRebuildHoldsPurgedPrepared(e *renv) {
	e.rebuildSetup()
	e.createReceiver("recv-a", "store", 11113)
	left, r := (&cenv{senv: e.senv}).leftByPurge("pat-07", 5, 2000, patientOnly)
	e.endWithNothing(r, reception.Quarantine, 2060)
	e.createRebuild("rb-1", tenant.RebuildCompare)
	e.wantStays("while a rebuild is queued", left.PatientID, 2070)
	w := e.claimRebuild(at(2080))
	e.wantStays("while a rebuild runs", left.PatientID, 2081)
	e.build(w, e.liveSeries(), 1000)
	cmp, err := e.p.CompareCatalog(e.ctx, w.Fence())
	e.ok("CompareCatalog", err)
	_, err = e.p.EndRebuild(e.ctx, w.Fence(), cmp, at(2090))
	e.ok("EndRebuild", err)
	if n := e.sweepPurged(2100, 10); n != 1 {
		e.Errorf("once the rebuild ended the sweep removed %d records, want the patient", n)
	}
}
