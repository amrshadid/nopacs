// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What becomes of a prepared record that has ended, filled or expired, when
// what it names is corrected afterwards.

// testPreparedFilledThroughCorrections guards a filled record through what is
// done to its study later. A relabel, a delete that is undone and a merge of
// its patient leave it filled, under the catalog's id still, and no sweep
// ends it, however long after its expiry.
func testPreparedFilledThroughCorrections(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	s := e.prepare(newPreparedStudy("pat-07", "stu-1", 5, 200))
	e.archiveIdentified(5, s)
	stays := func(what, patient, study string, seconds int) {
		e.Helper()
		e.reconcile(seconds)
		e.trustClock(seconds + 200000)
		if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(seconds+200000), 10, e.endAudit); err != nil || n != 0 {
			e.Errorf("%s: past its expiry the sweep removed %d (%v), want none", what, n, err)
		}
		e.wantStudyState(what, s.ID, tenant.PreparedFilled)
		if p, err := e.p.PreparedPatient(e.ctx, s.PatientID); err != nil || p.State != tenant.PreparedFilled {
			e.Errorf("%s: the patient is %+v (%v), want it filled", what, p, err)
		}
		if patient == "" {
			return
		}
		if got, err := e.p.CatalogStudy(e.ctx, patient, study); err != nil || got.ID != s.ID {
			e.Errorf("%s: %s/%s is %+v (%v), want the study of the id %s", what, patient, study, got, err, s.ID)
		}
	}
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-1"}, "stu-8", 1100)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 1101, nil)
	e.purgeNow(c.ID, 1102)
	stays("after a relabel", "pat-07", "stu-8", 1200)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-8"}, 1300)
	e.commit(d.ID, 1302, nil)
	stays("while a delete can be undone", "", "", 1310)
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "by mistake", at(1320), e.audit(), nil)
	e.ok("UndoCorrection", err)
	stays("once the delete is undone", "pat-07", "stu-8", 1330)
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-07"}, "pat-01", 1400)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 1410)
	e.purgeNow(m.ID, 1420)
	stays("after a merge", "pat-01", "stu-8", 1430)
}

// testPreparedExpiredThroughCorrections guards a record ended because its
// study was archived under other labels: a relabel and a delete of that
// patient afterwards neither rename it, nor set it waiting again, nor tell of
// its end a second time, and it cannot be removed by hand: only its expiry
// takes it.
func testPreparedExpiredThroughCorrections(e *cenv) {
	e.setupTwo()
	made := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	told := []tenant.ArchivedElsewhere{{ID: made.ID, StudyUID: uidOf(1, 1)}}
	if n, err := e.p.EndPreparedStudies(e.ctx, told, at(450), e.endAudit); err != nil || n != 1 {
		e.Fatalf("EndPreparedStudies ended %d (%v), want 1", n, err)
	}
	ended := e.wantStudyState("archived elsewhere", made.ID, tenant.PreparedExpired)
	same := func(what string, seconds int) {
		e.Helper()
		e.reconcile(seconds)
		if got := e.wantStudyState(what, made.ID, tenant.PreparedExpired); got != ended {
			e.Errorf("%s: the record is %+v, want %+v", what, got, ended)
		}
		if got := e.endsOf(made.ID); len(got) != 1 {
			e.Errorf("%s: the entries of its end give the causes %v, want the first alone", what, got)
		}
	}
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-09", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	same("after a relabel of its patient", 600)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-09"}, 700)
	e.commit(d.ID, 702, nil)
	same("while a delete can be undone", 710)
	e.purgeNow(d.ID, 720)
	same("after a delete for good", 730)
	_, err = e.p.RemovePreparedStudy(e.ctx, made.ID, e.audit(), nil)
	e.wantKind("removing an expired study", err, fault.Precondition)
}
