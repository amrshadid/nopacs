// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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

// testPreparedIdentityAsReceived guards a prepared patient whose files were
// de-identified against a commit of files archived as they came, refused in the
// commit's transaction as a conflict of the patient's label that says so. One
// of de-identified files that gives no identity is of a study merged into the
// patient, which its own identity decided, and is taken.
func testPreparedIdentityAsReceived(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	one := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	two := e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	commit := func(n int, s tenant.PreparedStudy, by tenant.ProfileRef, patient string) error {
		r, ins, p := e.openForIDs(n, 1, s.PatientLabel, s.Label)
		for i := range ins {
			ins[i].Profile = by
		}
		c := commitOf(r, n, p, tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()}, ins)
		c.Identity.Patient = patient
		_, err := e.p.CommitSeries(e.ctx, c)
		return err
	}
	_, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "one"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion", err)
	research := tenant.ProfileRef{Name: "research", Version: 1}
	e.ok("the first commit", commit(1, one, research, joinDigest(900)))
	var conflict *tenant.LabelConflict
	if err := commit(2, two, tenant.ProfileRef{}, ""); !errors.As(err, &conflict) || conflict.Label != "patient" || conflict.Fault != tenant.FaultPatientDeidentified {
		e.Errorf("a commit of files as received: %v, want a conflict for %s", err, tenant.FaultPatientDeidentified)
	}
	e.wantStudyState("after the refusal", two.ID, tenant.PreparedWaiting)
	three := e.prepare(newPreparedStudy("pat-01", "stu-3", 3, 12))
	e.ok("a commit of a merged study's files", commit(3, three, research, ""))
	e.wantPatientIdentity("after them all", one.PatientID, joinDigest(900))
}

// archiveIdentified archives study n as the prepared study s, whose files make
// its patient the person of joinDigest(900 + n), and ends the reception.
func (e *cenv) archiveIdentified(n int, s tenant.PreparedStudy) {
	e.Helper()
	e.archiveOf(n, s, joinDigest(900+n))
}

// archiveOf is archiveIdentified for the files of the person of the digest.
func (e *cenv) archiveOf(n int, s tenant.PreparedStudy, person string) {
	e.Helper()
	r, ins, path := e.openForIDs(n, 1, s.PatientLabel, s.Label)
	c := commitOf(r, n, path, tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()}, ins)
	c.Identity = tenant.CommitIdentity{Patient: person}
	_, err := e.p.CommitSeries(e.ctx, c)
	e.ok("CommitSeries", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Identified, Event: reception.Archive, At: at(1000)}, nil)
	e.ok("StepReception archive", err)
	e.finish(archived{r: r})
}

// testPreparedPatientWaitsAgain guards a prepared patient whose every archived
// study was purged while another still waits under it: it waits again, with its
// id, the label and expiry of what waits and no identity, and the feed says so
// once; the files that come next make it the patient of their person. A
// patient with a study left stays as it is, and so does the first while its
// delete can be undone; the record of one nothing waits under goes. One deleted
// itself keeps its id to itself: what waited under it waits under a new record.
func testPreparedPatientWaitsAgain(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	gone := e.prepare(newPreparedStudy("pat-07", "stu-1", 5, 200))
	late := newPreparedStudy("pat-07", "stu-2", 6, 201)
	late.Expires = at(150000)
	has, none := e.prepare(newPreparedStudy("pat-08", "stu-1", 7, 202)), e.prepare(newPreparedStudy("pat-09", "stu-1", 8, 203))
	kept := e.prepare(newPreparedStudy("pat-08", "stu-3", 10, 205))
	for n, s := range map[int]tenant.PreparedStudy{5: gone, 7: has, 8: none} {
		e.archiveIdentified(n, s)
	}
	waits := e.prepare(late)
	purge := func(p tenant.PreparedStudy, s int) {
		e.Helper()
		c := e.prepareDelete(tenant.CorrectionTarget{Patient: p.PatientLabel, Study: p.Label}, s)
		c = e.commit(c.ID, s+2, nil)
		if got, err := e.p.PreparedPatient(e.ctx, p.PatientID); err != nil || got.State != tenant.PreparedFilled {
			e.Errorf("while the delete can be undone %s is %+v, %v", p.PatientLabel, got, err)
		}
		e.purgeNow(c.ID, s+3)
	}
	purge(gone, 2000)
	purge(none, 2010)
	e.archiveIdentified(11, e.prepare(newPreparedStudy("pat-10", "stu-1", 11, 206)))
	got, err := e.p.PreparedPatient(e.ctx, gone.PatientID)
	if e.ok("PreparedPatient", err); got.State != tenant.PreparedWaiting || got.Label != "pat-07" || !got.Expires.Equal(at(150000)) || !got.Filled.IsZero() {
		e.Errorf("the patient left with a study that waits is %+v, want it waiting until that study's expiry", got)
	}
	e.wantPatientIdentity("waiting again", gone.PatientID, "")
	if got, err := e.p.PreparedPatient(e.ctx, has.PatientID); err != nil || got.State != tenant.PreparedFilled {
		e.Errorf("a patient with a study left is %+v, %v, want it filled", got, err)
	}
	e.wantPreparedPatient("a patient nothing waits under", none.PatientID, false)
	e.wantPatientIdentity("a patient with a study left", has.PatientID, joinDigest(907))
	names, _ := e.preparedEvents()
	var told []string
	for _, n := range names {
		if strings.HasPrefix(n, "prepared_changed") {
			told = append(told, n)
		}
	}
	if !slices.Equal(told, []string{"prepared_changed " + gone.PatientID}) {
		e.Errorf("the feed tells of %v, want the patient that waits again, once", told)
	}
	e.archiveIdentified(6, waits)
	e.wantPatientIdentity("after the files that waited", gone.PatientID, joinDigest(906))
	e.wantStudyState("after the files that waited", waits.ID, tenant.PreparedFilled)
	if at, err := e.p.CatalogPatient(e.ctx, "pat-07"); err != nil || at.ID != gone.PatientID {
		e.Errorf("the catalog's patient is %+v, %v, want the prepared one", at, err)
	}
	e.wantStudyState("another patient's", kept.ID, tenant.PreparedWaiting)

	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-08"}, 3000)
	e.commit(c.ID, 3002, nil)
	e.purgeNow(c.ID, 3003)
	kept = e.wantStudyState("a study of a patient deleted", kept.ID, tenant.PreparedWaiting)
	if kept.PatientID == has.PatientID {
		e.Error("a patient deleted for good gave its id to the one that is to come")
	}
	if got, err := e.p.PreparedPatient(e.ctx, kept.PatientID); err != nil || got.State != tenant.PreparedWaiting || got.Label != "pat-08" ||
		got.KeyID != preparedKey || !got.Expires.Equal(kept.Expires) {
		e.Errorf("what waited under a deleted patient waits under %+v, %v", got, err)
	}
	e.wantPreparedPatient("a patient deleted for good", has.PatientID, false)
	e.wantPatientIdentity("the one that is to come", kept.PatientID, "")
}

// testPreparedPatientWaitsPastExpiry guards a purge that leaves only studies
// whose expiry has passed waiting under a prepared patient, one study's and one
// of the patient itself: the purge ends as any other, whatever becomes of the
// records, and the next sweep ends them all.
func testPreparedPatientWaitsPastExpiry(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	purged := map[string]string{}
	// In this order: the clock of the corrections only moves forward.
	for i, target := range []tenant.CorrectionTarget{{Patient: "pat-07", Study: "stu-1"}, {Patient: "pat-08"}} {
		n := 5 + 2*i
		first, late := newPreparedStudy(target.Patient, "stu-1", n, 200), newPreparedStudy(target.Patient, "stu-2", n+1, 201)
		first.Expires, late.Expires = at(1900), at(1900)
		s := e.prepare(first)
		e.archiveIdentified(n, s)
		purged[e.prepare(late).ID] = s.PatientID
		c := e.prepareDelete(target, 2000+10*n)
		e.commit(c.ID, 2002+10*n, nil)
		e.purgeNow(c.ID, 2003+10*n)
	}
	var patients []string
	for study, patient := range purged {
		s := e.wantStudyState("past its expiry", study, tenant.PreparedWaiting)
		if s.PatientLabel == "pat-07" && s.PatientID != patient {
			e.Errorf("the study waits under %s, want the patient it was prepared under", s.PatientID)
		}
		if p, err := e.p.PreparedPatient(e.ctx, s.PatientID); err != nil || p.State != tenant.PreparedWaiting || p.Expires.After(at(3000)) {
			e.Errorf("the patient of %s is %+v, %v, want it waiting until just after the purge", s.PatientLabel, p, err)
		}
		patients = append(patients, s.PatientID)
	}
	e.trustClock(3000)
	if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(3000), 10, e.endAudit); err != nil || n != 4 {
		e.Errorf("the sweep removed %d (%v), want both studies and both patients", n, err)
	}
	for _, id := range patients {
		if _, err := e.p.PreparedPatient(e.ctx, id); fault.KindOf(err) != fault.NotFound {
			e.Errorf("the patient %s is still there: %v", id, err)
		}
	}
}

// testPreparedPatientsLeftByOneLabel guards a purge that leaves two prepared
// patients whose waiting studies have one patient label, the first having been
// relabeled in the catalog since: the purge ends, and one of them waits again,
// since a label is held by one waiting record.
func testPreparedPatientsLeftByOneLabel(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	first := e.prepare(newPreparedStudy("pat-07", "stu-1", 5, 200))
	e.archiveIdentified(5, first)
	e.prepare(newPreparedStudy("pat-07", "stu-2", 6, 201))
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-07"}, "pat-08", 2000)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 2001, nil)
	e.purgeNow(c.ID, 2002)
	second := e.prepare(newPreparedStudy("pat-07", "stu-3", 7, 2010))
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-08", Study: "stu-1"}, 2020)
	e.commit(c.ID, 2022, nil)
	e.purgeNow(c.ID, 2023)
	e.archiveIdentified(7, second)
	e.prepare(newPreparedStudy("pat-07", "stu-4", 8, 2030))
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-07", Study: "stu-3"}, 2040)
	e.commit(c.ID, 2042, nil)
	e.purgeNow(c.ID, 2043)
	waiting := 0
	for _, id := range []string{first.PatientID, second.PatientID} {
		p, err := e.p.PreparedPatient(e.ctx, id)
		if e.ok("PreparedPatient", err); p.State == tenant.PreparedWaiting {
			waiting++
		}
	}
	if first.PatientID == second.PatientID || waiting != 1 {
		e.Errorf("%d of the two patients wait again, want one", waiting)
	}
	// The other's data is gone too, and a study waits under it all the same.
	if n := e.sweepPurged(2050, 10); n != 0 {
		e.Errorf("the sweep of what purges left removed %d patients from under the studies that wait", n)
	}
}

// testPreparedIdentityThroughAMerge guards the identity of a prepared patient a
// merge absorbed: whatever else is purged, it is kept while the merge can be
// undone, since the undo brings the patient back; once the merge is purged the
// next purge takes it.
func testPreparedIdentityThroughAMerge(e *cenv) {
	e.setupMove()
	e.createReceiver("recv-a", "store", 11113)
	s := e.prepare(newPreparedStudy("pat-07", "stu-7", 50, 200))
	e.archiveIdentified(50, s)
	other := func(n, at int) {
		e.Helper()
		p := e.prepare(newPreparedStudy(fmt.Sprintf("pat-%d", n), "stu-1", n, at))
		e.archiveIdentified(n, p)
		c := e.prepareDelete(tenant.CorrectionTarget{Patient: p.PatientLabel}, at+1)
		e.commit(c.ID, at+3, nil)
		e.purgeNow(c.ID, at+4)
	}
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-07"}, "pat-02", 1500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 1510)
	other(51, 1520)
	e.wantPatientIdentity("while the merge can be undone", s.PatientID, joinDigest(950))
	e.purgeNow(c.ID, 1540)
	other(52, 1550)
	e.wantPatientIdentity("once the merge is purged", s.PatientID, "")
}

// testPreparedIdentityGoesWithThePurge guards how long a prepared patient's
// identity is kept: through a delete's grace, so an undo finds it, and until
// the purge that leaves the patient with nothing ends.
func testPreparedIdentityGoesWithThePurge(e *cenv) {
	e.setupTwo()
	e.createReceiver("recv-a", "store", 11113)
	s := e.prepare(newPreparedStudy("pat-07", "stu-1", 5, 200))
	stays := e.prepare(newPreparedStudy("pat-08", "stu-1", 6, 200))
	e.archiveIdentified(5, s)
	e.archiveIdentified(6, stays)
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-07"}, 2000)
	c = e.commit(c.ID, 2002, nil)
	e.wantPatientIdentity("in the delete's grace", s.PatientID, joinDigest(905))
	_, err := e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: c.PurgeAfter})
	e.ok("FinishPurge", err)
	if got, found, err := e.p.PreparedPatientIdentity(e.ctx, s.PatientID); err != nil || found || got != "" {
		e.Errorf("after the purge the patient's identity is %q (a record: %v), %v, want none", got, found, err)
	}
	e.wantPatientIdentity("another patient, after the purge", stays.PatientID, joinDigest(906))
}
