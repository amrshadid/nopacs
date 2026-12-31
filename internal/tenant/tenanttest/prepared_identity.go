// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wantPatientIdentity fails unless the prepared patient's record keeps the
// digest want, empty for none.
func (e *penv) wantPatientIdentity(when, id, want string) {
	e.Helper()
	got, found, err := e.p.PreparedPatientIdentity(e.ctx, id)
	e.ok("PreparedPatientIdentity", err)
	if !found || got != want {
		e.Errorf("%s the prepared patient's identity is %q (a record: %v), want %q", when, got, found, want)
	}
}

// testPreparedIdentity guards whose files a prepared patient takes, decided in
// the commit's transaction: the commit that makes the patient gives its record
// the identity; one of the same identity is archived under it; one of another
// is refused, its files, its study's seal and its prepared study left as they
// were; and a patient archived with no identity takes none later. The study's
// seal is kept with its first files, the first one's staying.
func testPreparedIdentity(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	mine, other := joinDigest(900), joinDigest(901)
	commit := func(n int, s tenant.PreparedStudy, seal, patient string) error {
		r, ins, p := e.openForIDs(n, 1, s.PatientLabel, s.Label)
		c := commitOf(r, n, p, tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()}, ins)
		c.Identity = tenant.CommitIdentity{Study: []byte(seal), Patient: patient}
		_, err := e.p.CommitSeries(e.ctx, c)
		return err
	}
	one := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	two := e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	three := e.prepare(newPreparedStudy("pat-01", "stu-3", 3, 12))
	e.wantPatientIdentity("before any file", one.PatientID, "")
	if _, found, err := e.p.PreparedPatientIdentity(e.ctx, tenant.NewPatientID()); err != nil || found {
		e.Errorf("the identity of a patient with no record: found %v, %v", found, err)
	}
	e.wantKind("a commit with an identity that is no digest", commit(5, e.prepare(newPreparedStudy("pat-05", "stu-5", 5, 13)), "", "PID-1"), fault.Invalid)

	e.ok("the first commit", commit(1, one, "seal one", mine))
	e.wantPatientIdentity("after the first commit", one.PatientID, mine)
	wantIdentity(e, "after the first commit", uidOf(1, 1), tenant.StudyIdentityNamed, "seal one")

	err := commit(2, two, "seal two", other)
	if e.wantKind("a commit of another person's files", err, fault.Conflict); !errors.Is(err, tenant.ErrPatientIdentity) {
		e.Errorf("the refusal is %v, want ErrPatientIdentity in its chain", err)
	}
	e.wantPatientIdentity("after the refusal", one.PatientID, mine)
	wantIdentity(e, "after the refusal", uidOf(1, 2), tenant.StudyIdentityNamed, "")
	e.wantStudyState("after the refusal", two.ID, tenant.PreparedWaiting)

	keepIdentity(e, uidOf(1, 3), tenant.StudyIdentityNamed, "seal kept before")
	e.ok("a commit of the same person's files", commit(3, three, "seal three", mine))
	wantIdentity(e, "after a commit of a study sealed before", uidOf(1, 3), tenant.StudyIdentityNamed, "seal kept before")

	bare := e.prepare(newPreparedStudy("pat-06", "stu-6", 6, 14))
	later := e.prepare(newPreparedStudy("pat-06", "stu-7", 7, 15))
	e.ok("a commit with no identity", commit(6, bare, "", ""))
	if err := commit(7, later, "", mine); !errors.Is(err, tenant.ErrPatientIdentity) {
		e.Errorf("a commit into a patient archived with no identity: %v, want ErrPatientIdentity", err)
	}
	e.wantPatientIdentity("a patient archived with no identity: after the refusal", bare.PatientID, "")
}

// testPreparedIdentityGoesWithThePurge guards how long a prepared patient's
// identity is kept: through a delete's grace, so an undo finds it, and until
// the purge that leaves the patient with nothing ends.
func testPreparedIdentityGoesWithThePurge(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	s := e.prepare(newPreparedStudy("pat-07", "stu-1", 5, 200))
	stays := e.prepare(newPreparedStudy("pat-08", "stu-1", 6, 200))
	for n, p := range map[int]tenant.PreparedStudy{5: s, 6: stays} {
		r, ins, path := e.openForIDs(n, 1, p.PatientLabel, p.Label)
		c := commitOf(r, n, path, tenant.CatalogIDs{Patient: p.PatientID, Study: p.ID, Series: tenant.NewSeriesID()}, ins)
		c.Identity = tenant.CommitIdentity{Patient: joinDigest(900 + n)}
		_, err := e.p.CommitSeries(e.ctx, c)
		e.ok("CommitSeries", err)
		r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Identified, Event: reception.Archive, At: at(1000)}, nil)
		e.ok("StepReception archive", err)
		e.finish(archived{r: r})
	}
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-07"}, 2000)
	c = e.commit(c.ID, 2002, nil)
	e.wantPatientIdentity("in the delete's grace", s.PatientID, joinDigest(905))
	_, err := e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: c.PurgeAfter})
	e.ok("FinishPurge", err)
	e.wantPatientIdentity("after the purge", s.PatientID, "")
	e.wantPatientIdentity("another patient, after the purge", stays.PatientID, joinDigest(906))
}
