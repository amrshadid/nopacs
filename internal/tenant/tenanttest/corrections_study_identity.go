// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// studyIdentities returns the store's tenant.StudyIdentities, failing the
// test when it keeps none.
func studyIdentities(e *penv) tenant.StudyIdentities {
	e.Helper()
	si, ok := e.p.(tenant.StudyIdentities)
	if !ok {
		e.Fatal("the store keeps no study identities")
	}
	return si
}

// keepIdentity keeps sealed as the study's identity of that kind at second
// 400 and returns what the store answers.
func keepIdentity(e *penv, uid string, kind tenant.StudyIdentityKind, sealed string) string {
	e.Helper()
	got, err := studyIdentities(e).KeepStudyIdentity(e.ctx, uid, kind, []byte(sealed), at(400))
	e.ok("KeepStudyIdentity", err)
	return string(got)
}

// wantIdentity fails unless the study's identity of that kind is want, or
// is not kept when want is empty.
func wantIdentity(e *penv, when, uid string, kind tenant.StudyIdentityKind, want string) {
	e.Helper()
	got, found, err := studyIdentities(e).StudyIdentity(e.ctx, uid, kind)
	e.ok("StudyIdentity", err)
	if found != (want != "") || string(got) != want {
		e.Errorf("%s the study's %s identity is %q (kept %v), want %q", when, kind, got, found, want)
	}
}

// testStudyIdentityGoesWithThePurge guards the sealed identities of
// studies: each kind is kept once, the first writer's winning and a second
// answered with it, the two kinds apart; a malformed UID, an unknown kind,
// an empty seal and one too long are refused; a delete of a study keeps its
// rows through the grace, so an undo finds them, and the purge's end
// removes them with the study, while another study's rows stay.
func testStudyIdentityGoesWithThePurge(e *cenv) {
	si := studyIdentities(e.penv)
	e.setupTwo()
	s1, s2 := uidOf(1, 1), uidOf(1, 2)
	if got := keepIdentity(e.penv, s1, tenant.StudyIdentityNamed, "first seal"); got != "first seal" {
		e.Fatalf("the first seal kept answers %q", got)
	}
	if got := keepIdentity(e.penv, s1, tenant.StudyIdentityNamed, "second seal"); got != "first seal" {
		e.Fatalf("a second seal answers %q, want the first writer's", got)
	}
	if got := keepIdentity(e.penv, s1, tenant.StudyIdentityJoined, "joined seal"); got != "joined seal" {
		e.Fatalf("the joined seal answers %q, want its own: the kinds are apart", got)
	}
	keepIdentity(e.penv, s2, tenant.StudyIdentityNamed, "other seal")
	keepIdentity(e.penv, s2, tenant.StudyIdentityJoined, "other joined")
	for name, c := range map[string]struct {
		uid    string
		kind   tenant.StudyIdentityKind
		sealed []byte
	}{
		"a malformed UID": {"not a uid", tenant.StudyIdentityNamed, []byte("x")},
		"an unknown kind": {s1, "other", []byte("x")},
		"an empty seal":   {s1, tenant.StudyIdentityNamed, nil},
		"a seal too long": {s1, tenant.StudyIdentityNamed, bytes.Repeat([]byte{1}, tenant.MaxSealedStudyIdentity+1)},
	} {
		_, err := si.KeepStudyIdentity(e.ctx, c.uid, c.kind, c.sealed, at(400))
		e.wantKind("KeepStudyIdentity of "+name, err, fault.Invalid)
	}
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 500)
	c = e.commit(c.ID, 600, nil)
	wantIdentity(e.penv, "in the delete's grace", s2, tenant.StudyIdentityNamed, "other seal")
	_, err := e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: at(900)})
	e.ok("FinishPurge", err)
	wantIdentity(e.penv, "after the purge", s2, tenant.StudyIdentityNamed, "")
	wantIdentity(e.penv, "after the purge", s2, tenant.StudyIdentityJoined, "")
	wantIdentity(e.penv, "after the purge", s1, tenant.StudyIdentityNamed, "first seal")
	wantIdentity(e.penv, "after the purge", s1, tenant.StudyIdentityJoined, "joined seal")
}

// testRebuildDropsGoneIdentities guards a rebuild's activation: a study
// the new catalog does not show (its files were not found) loses its
// sealed identities, and a study it shows keeps them; so does a prepared
// patient the identity its record keeps.
func testRebuildDropsGoneIdentities(e *renv) {
	e.rebuildSetup()
	s1, s2 := uidOf(1, 1), uidOf(1, 2)
	keepIdentity(e.penv, s1, tenant.StudyIdentityNamed, "kept seal")
	keepIdentity(e.penv, s2, tenant.StudyIdentityNamed, "gone seal")
	keepIdentity(e.penv, s2, tenant.StudyIdentityJoined, "gone joined")
	e.createReceiver("recv-a", "store", 11113)
	gone, stays := e.prepare(newPreparedStudy("pat-50", "stu-1", 50, 10)), e.prepare(newPreparedStudy("pat-60", "stu-1", 60, 11))
	for n, p := range map[int]tenant.PreparedStudy{50: gone, 60: stays} {
		r, ins, path := e.openForIDs(n, 1, p.PatientLabel, p.Label)
		c := commitOf(r, n, path, tenant.CatalogIDs{Patient: p.PatientID, Study: p.ID, Series: tenant.NewSeriesID()}, ins)
		c.Identity.Patient = joinDigest(900 + n)
		_, err := e.p.CommitSeries(e.ctx, c)
		e.ok("CommitSeries", err)
	}
	var found []liveSeries
	for _, s := range e.liveSeries() {
		if s.series.StudyUID != s2 && s.series.StudyUID != uidOf(1, 50) {
			found = append(found, s)
		}
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, found, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	wantIdentity(e.penv, "after the activation", s1, tenant.StudyIdentityNamed, "kept seal")
	wantIdentity(e.penv, "after the activation", s2, tenant.StudyIdentityNamed, "")
	wantIdentity(e.penv, "after the activation", s2, tenant.StudyIdentityJoined, "")
	e.wantPatientIdentity("after the activation, of a patient with no file left", gone.PatientID, "")
	e.wantPatientIdentity("after the activation, of a patient found", stays.PatientID, joinDigest(960))
	// No delete took its data: the next rebuild may find it, so its record is
	// not what a purge left.
	e.wantStays("after the activation, a patient with no file left", gone.PatientID, 1100)
}
