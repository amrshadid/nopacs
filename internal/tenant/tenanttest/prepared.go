// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedKey is the id of the key the suite prepares with.
const preparedKey = "K1234567890a"

// joinDigest returns a digest of the form a prepared study is found by, made
// from n.
func joinDigest(n int) string { return fmt.Sprintf("%064x", n) }

// preparedUID returns the UID of the study n: remapped it is uidOf(1, n), the
// one the suite's receptions of study n bring; as received it is one of its
// own. Its digests are those of 2n and 2n+1.
func preparedUID(n int) tenant.PreparedUID {
	return tenant.NewPreparedUID(joinDigest(2*n), joinDigest(2*n+1), uidOf(1, n), fmt.Sprintf("2.25.9999.%d", n+1))
}

// mintedAs answers that the UID made for whichever prepared study is asked for
// is that of the study n.
func mintedAs(n int) tenant.MintedUID {
	return func(string) (tenant.PreparedUID, error) { return preparedUID(n), nil }
}

// newPreparedPatient returns a valid prepared patient, made at the second
// given and expiring at 100000.
func newPreparedPatient(patient string, seconds int) tenant.NewPreparedPatient {
	return tenant.NewPreparedPatient{ID: tenant.NewPatientID(), Label: patient, Source: tenant.PreparedByAPI, KeyID: preparedKey,
		Expires: at(100000), Now: at(seconds)}
}

// newPreparedStudy returns a valid prepared study of the UID of n, given by
// its maker, made at the second given and expiring at 100000.
func newPreparedStudy(patient, study string, n, seconds int) tenant.NewPreparedStudy {
	return tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(), PatientLabel: patient, Label: study,
		UID: preparedUID(n), UIDGiven: true, Source: tenant.PreparedByAPI, KeyID: preparedKey, Expires: at(100000), Now: at(seconds)}
}

// prepare stores s and returns it.
func (e *penv) prepare(s tenant.NewPreparedStudy) tenant.PreparedStudy {
	e.Helper()
	out, err := e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
	e.ok("CreatePreparedStudy "+s.PatientLabel+"/"+s.Label, err)
	return out
}

// endAudit makes the audit entries of the records a sweep ends: the cause and
// the source are its details and the record's id its object.
func (e *penv) endAudit(end tenant.PreparedEnd) master.AuditEntry {
	a := e.audit()
	a.Method, a.Object = "prepared.end", end.ID
	return a.WithDetails("cause", string(end.Cause), tenant.DetailPreparedSource, string(end.Source))
}

// endsOf returns the causes the entries of the sweep name the record id with.
func (e *penv) endsOf(id string) []string {
	e.Helper()
	var out []string
	for _, a := range e.allAudit(master.AuditFilter{}) {
		if a.Method == "prepared.end" && a.Object == id {
			out = append(out, a.Details["cause"])
		}
	}
	return out
}

// matches returns the ids of the studies the digest finds at the second given.
func (e *penv) matches(digest string, seconds int) []string {
	e.Helper()
	got, err := e.p.WaitingPreparedStudies(e.ctx, digest, at(seconds))
	e.ok("WaitingPreparedStudies", err)
	ids := []string{}
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	return ids
}

// testPreparedStored guards a prepared record as stored: each field reads back
// as given, no UID or digest among them; the audit entry says what made it and
// whether its UID was given, and nothing of its labels; a study makes the
// patient it has none of, and a second study joins that patient and holds it
// for its own expiry.
func testPreparedStored(e *penv) {
	s := newPreparedStudy("pat-01", "stu-1", 1, 10)
	audit := e.audit()
	made, err := e.p.CreatePreparedStudy(e.ctx, s, audit, nil)
	e.ok("CreatePreparedStudy", err)
	want := tenant.PreparedStudy{ID: s.ID, PatientLabel: "pat-01", Label: "stu-1", UIDGiven: true, Source: tenant.PreparedByAPI, KeyID: preparedKey,
		Expires: at(100000).UTC(), PatientID: s.NewPatientID, State: tenant.PreparedWaiting, Created: at(10).UTC(), Updated: at(10).UTC()}
	if made != want {
		e.Errorf("CreatePreparedStudy answers %+v, want %+v", made, want)
	}
	if got, err := e.p.PreparedStudy(e.ctx, s.ID); err != nil || got != want {
		e.Errorf("PreparedStudy reads back %+v, %v; want %+v", got, err, want)
	}
	p, err := e.p.PreparedPatient(e.ctx, s.NewPatientID)
	e.ok("PreparedPatient of the study's", err)
	if p.Label != "pat-01" || p.State != tenant.PreparedWaiting || !p.Expires.Equal(at(100000)) {
		e.Errorf("the study's patient is %+v", p)
	}
	found := false
	for _, a := range e.allAudit(master.AuditFilter{}) {
		if a.ID != audit.ID {
			continue
		}
		found = true
		if a.Details[tenant.DetailPreparedSource] != "api" || a.Details[tenant.DetailPreparedUIDGiven] != "true" {
			e.Errorf("the entry's details are %v", a.Details)
		}
		if all := fmt.Sprintf("%+v", a); strings.Contains(all, "stu-1") || strings.Contains(all, uidOf(1, 1)) {
			e.Errorf("the entry names the label or the UID: %s", all)
		}
	}
	if !found {
		e.Error("a prepared study wrote no audit entry")
	}

	later := newPreparedStudy("pat-01", "stu-2", 2, 20)
	later.Expires = at(200000)
	second := e.prepare(later)
	if second.PatientID != p.ID {
		e.Errorf("the second study is of the patient %s, want the one prepared, %s", second.PatientID, p.ID)
	}
	if p, err = e.p.PreparedPatient(e.ctx, p.ID); err != nil || !p.Expires.Equal(at(200000)) {
		e.Errorf("the patient is held until %v (%v), want its last study's expiry", p.Expires, err)
	}
	e.wantKindOfMissing()
}

// wantKindOfMissing guards the answers for ids no record holds.
func (e *penv) wantKindOfMissing() {
	e.Helper()
	_, err := e.p.PreparedStudy(e.ctx, tenant.NewStudyID())
	e.wantKind("PreparedStudy of no such id", err, fault.NotFound)
	_, err = e.p.PreparedPatient(e.ctx, tenant.NewPatientID())
	e.wantKind("PreparedPatient of no such id", err, fault.NotFound)
	_, err = e.p.PreparedStudy(e.ctx, "stu-1")
	e.wantKind("PreparedStudy of a label", err, fault.Invalid)
	_, err = e.p.RemovePreparedStudy(e.ctx, tenant.NewStudyID(), e.audit(), nil)
	e.wantKind("RemovePreparedStudy of no such id", err, fault.NotFound)
	_, err = e.p.BindPreparedStudy(e.ctx, tenant.NewStudyID(), preparedUID(90), mintedAs(1), at(1), e.audit(), nil)
	e.wantKind("BindPreparedStudy of no such id", err, fault.NotFound)
}

// testPreparedUnique guards what one waiting record holds: its labels whatever
// the case of their letters, and its UID; one more of either is a Conflict
// that writes nothing and repeats no UID. The same study label under another
// patient, and studies with no label of their own, stand beside each other.
func testPreparedUnique(e *penv) {
	first := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	for what, s := range map[string]tenant.NewPreparedStudy{
		"the same labels":               newPreparedStudy("pat-01", "stu-1", 2, 11),
		"the study's label, other case": newPreparedStudy("pat-01", "STU-1", 2, 11),
		"the patient's, other case":     newPreparedStudy("PAT-01", "stu-9", 2, 11),
		"the same UID":                  newPreparedStudy("pat-02", "stu-9", 1, 11),
	} {
		_, err := e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
		e.wantKind("a study of "+what, err, fault.Conflict)
		if err != nil && strings.Contains(fmt.Sprintf("%+v %s", err, fault.Message(err)), "2.25.") {
			e.Errorf("the refusal of %s names a UID: %v", what, err)
		}
		if _, err := e.p.PreparedStudy(e.ctx, s.ID); fault.KindOf(err) != fault.NotFound {
			e.Errorf("a refused study was stored: %v", err)
		}
		if _, err := e.p.PreparedPatient(e.ctx, s.NewPatientID); fault.KindOf(err) != fault.NotFound {
			e.Errorf("a refused study's patient was stored: %v", err)
		}
	}
	for _, l := range []string{"pat-01", "Pat-01"} {
		_, err := e.p.CreatePreparedPatient(e.ctx, newPreparedPatient(l, 12), e.audit(), nil)
		e.wantKind("a patient "+l, err, fault.Conflict)
	}
	e.prepare(newPreparedStudy("pat-02", "stu-1", 3, 13))
	e.prepare(newPreparedStudy("pat-02", "", 4, 14))
	e.prepare(newPreparedStudy("pat-02", "", 5, 15))

	taken := newPreparedStudy("pat-03", "stu-1", 6, 16)
	taken.ID = first.ID
	_, err := e.p.CreatePreparedStudy(e.ctx, taken, e.audit(), nil)
	e.wantKind("a study of an id held", err, fault.Conflict)

	// The folded lookups the naming of arriving files asks.
	if s, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "PAT-01", "Stu-1", at(20)); err != nil || !ok || s.ID != first.ID {
		e.Errorf("WaitingPreparedStudyOf in another case answers %+v, %v, %v", s, ok, err)
	}
	if p, ok, err := e.p.WaitingPreparedPatient(e.ctx, "PAT-01", at(20)); err != nil || !ok || p.ID != first.PatientID {
		e.Errorf("WaitingPreparedPatient in another case answers %+v, %v, %v", p, ok, err)
	}
	if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "stu-9", at(20)); err != nil || ok {
		e.Errorf("a label never prepared is found: %v, %v", ok, err)
	}
}

// testPreparedRefusals guards the rules of the port: each malformed record is
// Invalid and stores nothing, and no refusal repeats a UID given.
func testPreparedRefusals(e *penv) {
	const badUID = "2.25.1234567x"
	for what, change := range map[string]func(*tenant.NewPreparedStudy){
		"no id":                    func(s *tenant.NewPreparedStudy) { s.ID = "" },
		"a patient's id":           func(s *tenant.NewPreparedStudy) { s.ID = tenant.NewPatientID() },
		"no id for its patient":    func(s *tenant.NewPreparedStudy) { s.NewPatientID = "" },
		"no patient label":         func(s *tenant.NewPreparedStudy) { s.PatientLabel = "" },
		"a label with a separator": func(s *tenant.NewPreparedStudy) { s.Label = "a/b" },
		"a label shaped as an id":  func(s *tenant.NewPreparedStudy) { s.Label = tenant.NewStudyID() },
		"no UID":                   func(s *tenant.NewPreparedStudy) { s.UID = tenant.PreparedUID{} },
		"a text that is no UID": func(s *tenant.NewPreparedStudy) {
			s.UID = tenant.NewPreparedUID(joinDigest(1), joinDigest(2), badUID, badUID)
		},
		"a digest that is none": func(s *tenant.NewPreparedStudy) {
			s.UID = tenant.NewPreparedUID("x", joinDigest(2), "2.25.1", "2.25.2")
		},
		"no source":               func(s *tenant.NewPreparedStudy) { s.Source = "" },
		"an expiry not after now": func(s *tenant.NewPreparedStudy) { s.Expires = s.Now },
		"a negative bound":        func(s *tenant.NewPreparedStudy) { s.MaxWaiting = -1 },
	} {
		s := newPreparedStudy("pat-01", "stu-1", 1, 10)
		change(&s)
		_, err := e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
		e.wantKind("a study with "+what, err, fault.Invalid)
		if err != nil && strings.Contains(err.Error(), badUID) {
			e.Errorf("the refusal repeats the UID: %v", err)
		}
	}
	if n := len(allPages(e, 10, func(pg master.Page) ([]tenant.PreparedStudy, string, error) {
		return e.p.ListPreparedStudies(e.ctx, tenant.PreparedFilter{}, pg)
	})); n != 0 {
		e.Errorf("the refusals stored %d studies", n)
	}
	_, err := e.p.WaitingPreparedStudies(e.ctx, uidOf(1, 1), at(1))
	e.wantKind("a search by a UID in the clear", err, fault.Invalid)
	for _, limit := range []int{0, tenant.MaxPreparedSweep + 1} {
		_, err = e.p.ReconcilePrepared(e.ctx, at(1), limit, e.endAudit)
		e.wantKind("ReconcilePrepared out of bounds", err, fault.Invalid)
		_, err = e.p.RemoveExpiredPrepared(e.ctx, at(1), limit, e.endAudit)
		e.wantKind("RemoveExpiredPrepared out of bounds", err, fault.Invalid)
	}
}

// testPreparedLists guards the lists: newest first, a page at a time, kept to
// one state, one patient whatever the case of its label, or what one key
// prepared, with a cursor bound to its filter.
func testPreparedLists(e *penv) {
	var ids []string
	for i, l := range []string{"pat-01", "pat-01", "pat-02", "pat-01"} {
		ids = append(ids, e.prepare(newPreparedStudy(l, fmt.Sprintf("stu-%d", i), i+1, 10+i)).ID)
	}
	_, err := e.p.RemovePreparedStudy(e.ctx, ids[1], e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	want := func(what string, f tenant.PreparedFilter, w ...string) {
		e.Helper()
		got := []string{}
		for _, s := range allPages(e, 1, func(pg master.Page) ([]tenant.PreparedStudy, string, error) {
			return e.p.ListPreparedStudies(e.ctx, f, pg)
		}) {
			got = append(got, s.ID)
		}
		if !slices.Equal(got, append([]string{}, w...)) {
			e.Errorf("%s lists %v, want %v", what, got, w)
		}
	}
	want("every study", tenant.PreparedFilter{}, ids[3], ids[2], ids[0])
	want("one patient's", tenant.PreparedFilter{PatientLabel: "PAT-01"}, ids[3], ids[0])
	want("those waiting", tenant.PreparedFilter{State: tenant.PreparedWaiting}, ids[3], ids[2], ids[0])
	want("those filled", tenant.PreparedFilter{State: tenant.PreparedFilled})
	own := newPreparedStudy("pat-03", "stu-9", 5, 20)
	own.KeyID = "key-9"
	ids = append(ids, e.prepare(own).ID)
	want("one key's", tenant.PreparedFilter{KeyID: "key-9"}, ids[4])
	want("a key's that prepared none", tenant.PreparedFilter{KeyID: "key-8"})
	_, err = e.p.RemovePreparedStudy(e.ctx, ids[4], e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	mine := allPages(e, 1, func(pg master.Page) ([]tenant.PreparedPatient, string, error) {
		return e.p.ListPreparedPatients(e.ctx, tenant.PreparedFilter{KeyID: "key-9"}, pg)
	})
	if len(mine) != 1 || mine[0].Label != "pat-03" {
		e.Errorf("one key's patients list %+v, want pat-03", mine)
	}
	_, err = e.p.RemovePreparedPatient(e.ctx, mine[0].ID, e.audit(), nil)
	e.ok("RemovePreparedPatient", err)
	patients := allPages(e, 1, func(pg master.Page) ([]tenant.PreparedPatient, string, error) {
		return e.p.ListPreparedPatients(e.ctx, tenant.PreparedFilter{State: tenant.PreparedWaiting}, pg)
	})
	if len(patients) != 2 || patients[0].Label != "pat-02" || patients[1].Label != "pat-01" {
		e.Errorf("the patients list %+v, want pat-02 then pat-01", patients)
	}
	_, cur, err := e.p.ListPreparedStudies(e.ctx, tenant.PreparedFilter{}, master.Page{Limit: 1})
	e.ok("ListPreparedStudies", err)
	_, _, err = e.p.ListPreparedStudies(e.ctx, tenant.PreparedFilter{PatientLabel: "pat-01"}, master.Page{Limit: 1, Cursor: cur})
	e.wantKind("a cursor of another filter", err, fault.Invalid)
	_, _, err = e.p.ListPreparedPatients(e.ctx, tenant.PreparedFilter{}, master.Page{Limit: 1, Cursor: cur})
	e.wantKind("a cursor of the other list", err, fault.Invalid)
	_, _, err = e.p.ListPreparedStudies(e.ctx, tenant.PreparedFilter{State: "open"}, master.Page{Limit: 1})
	e.wantKind("a state there is none of", err, fault.Invalid)
}

// testPreparedMatched guards what files are matched to: a study waiting, by
// the digest of its UID remapped or as received; never one removed, and never
// one whose expiry came, from that instant and before any sweep; a digest that
// is one study's remapped and another's as received finds both, so the caller
// sees it names neither.
func testPreparedMatched(e *penv) {
	short := newPreparedStudy("pat-01", "stu-1", 1, 10)
	short.Expires = at(100)
	s := e.prepare(short)
	for _, d := range []int{2, 3} {
		if got := e.matches(joinDigest(d), 99); !slices.Equal(got, []string{s.ID}) {
			e.Errorf("the digest %d finds %v, want the study prepared", d, got)
		}
		if got := e.matches(joinDigest(d), 100); len(got) != 0 {
			e.Errorf("at its expiry the digest %d still finds %v", d, got)
		}
	}
	if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "stu-1", at(100)); err != nil || ok {
		e.Errorf("at its expiry the study is found by its labels: %v, %v", ok, err)
	}
	if _, ok, err := e.p.WaitingPreparedPatient(e.ctx, "pat-01", at(100)); err != nil || ok {
		e.Errorf("at its expiry the patient is found by its label: %v, %v", ok, err)
	}
	_, err := e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(1), mintedAs(1), at(100), e.audit(), nil)
	e.wantPrecondition("a bind at the expiry", err)

	gone := e.prepare(newPreparedStudy("pat-02", "stu-1", 2, 10))
	if got := e.matches(joinDigest(4), 50); len(got) != 1 {
		e.Fatalf("the study to remove is found as %v; the check would prove nothing", got)
	}
	_, err = e.p.RemovePreparedStudy(e.ctx, gone.ID, e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	if got := e.matches(joinDigest(4), 50); len(got) != 0 {
		e.Errorf("a removed study is found: %v", got)
	}

	both := newPreparedStudy("pat-03", "stu-1", 3, 10)
	both.UID = tenant.NewPreparedUID(joinDigest(700), joinDigest(701), uidOf(1, 3), "2.25.31")
	other := newPreparedStudy("pat-03", "stu-2", 4, 10)
	other.UID = tenant.NewPreparedUID(joinDigest(702), joinDigest(700), uidOf(1, 4), "2.25.41")
	x, y := e.prepare(both), e.prepare(other)
	if got := e.matches(joinDigest(700), 50); !slices.Equal(got, []string{x.ID, y.ID}) {
		e.Errorf("a digest of two studies finds %v, want both", got)
	}
}

// testPreparedRemoved guards a removal: only a waiting record is removed, with
// its audit entry; a patient stays while a study waits under it; and the
// labels and the UID are free again at once.
func testPreparedRemoved(e *penv) {
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	_, err := e.p.RemovePreparedPatient(e.ctx, s.PatientID, e.audit(), nil)
	e.wantPrecondition("removing a patient a study waits under", err)
	refuse := errors.New("the guard refuses")
	if _, err := e.p.RemovePreparedStudy(e.ctx, s.ID, e.audit(), func(context.Context) error { return refuse }); !errors.Is(err, refuse) {
		e.Errorf("a removal its guard refuses answers %v", err)
	}
	if _, err := e.p.PreparedStudy(e.ctx, s.ID); err != nil {
		e.Errorf("a refused removal took the study: %v", err)
	}
	audit := e.audit()
	got, err := e.p.RemovePreparedStudy(e.ctx, s.ID, audit, nil)
	e.ok("RemovePreparedStudy", err)
	if got != s || !e.auditIDs()[audit.ID] {
		e.Errorf("the removal answers %+v, want %+v with its entry", got, s)
	}
	_, err = e.p.PreparedPatient(e.ctx, s.PatientID)
	e.ok("the patient once its study is removed", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, s.PatientID, e.audit(), nil)
	e.ok("RemovePreparedPatient", err)
	e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 20))
}

// testPreparedBound guards the bound of waiting records, per kind: one more is
// a precondition failure that names the setting, whether a study or the
// patient it would make is over; a removal makes room.
func testPreparedBound(e *penv) {
	bounded := func(patient, study string, n int) (tenant.PreparedStudy, error) {
		s := newPreparedStudy(patient, study, n, 10+n)
		s.MaxWaiting = 2
		return e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
	}
	first, err := bounded("pat-01", "stu-1", 1)
	e.ok("the first", err)
	_, err = bounded("pat-01", "stu-2", 2)
	e.ok("the second", err)
	_, err = bounded("pat-01", "stu-3", 3)
	e.wantPrecondition("a study past the bound", err)
	if err != nil && !strings.Contains(fault.Message(err), "prepared.max-waiting") {
		e.Errorf("the refusal says %q", fault.Message(err))
	}
	p := newPreparedPatient("pat-02", 20)
	p.MaxWaiting = 2
	_, err = e.p.CreatePreparedPatient(e.ctx, p, e.audit(), nil)
	e.ok("the second patient, no study waiting under it", err)
	_, err = e.p.RemovePreparedStudy(e.ctx, first.ID, e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	_, err = bounded("pat-03", "stu-1", 4)
	e.wantPrecondition("a study whose patient would be past the bound", err)
	_, err = bounded("pat-02", "stu-1", 5)
	e.ok("a study of a patient waiting, once there is room", err)
	under := func(patient string, n int) error {
		s := newPreparedStudy(patient, fmt.Sprintf("stu-%d", n), n, 30+n)
		s.MaxUnderPatient = 2
		_, err := e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
		return err
	}
	e.ok("the first under a new patient", under("pat-06", 60))
	e.ok("the second under it", under("pat-06", 61))
	err = under("pat-06", 62)
	e.wantPrecondition("a third under it", err)
	if err != nil && !strings.Contains(fault.Message(err), "under this patient") {
		e.Errorf("the refusal says %q", fault.Message(err))
	}
	e.ok("one under another patient", under("pat-05", 63))
}

// otherPreparedKey is the id of a second key.
const otherPreparedKey = "K1234567890b"

// testPreparedUnderAnothers guards the expiry of a patient against a key that
// changes only what it made: a study it prepares, or whose expiry it changes,
// does not wait longer than a patient another key prepared, and is refused
// with nothing written; one that waits no longer is taken, and the patient
// stays as it was. Under a patient of its own the expiry moves as ever.
func testPreparedUnderAnothers(e *penv) {
	p := newPreparedPatient("pat-01", 10)
	theirs, err := e.p.CreatePreparedPatient(e.ctx, p, e.audit(), nil)
	e.ok("CreatePreparedPatient", err)
	own := func(patient string, n, expires int) (tenant.PreparedStudy, error) {
		s := newPreparedStudy(patient, fmt.Sprintf("stu-%d", n), n, 10+n)
		s.KeyID, s.OwnKey, s.Expires = otherPreparedKey, otherPreparedKey, at(expires)
		return e.p.CreatePreparedStudy(e.ctx, s, e.audit(), nil)
	}
	_, err = own("pat-01", 1, 100001)
	e.wantPrecondition("a study that waits longer than another's patient", err)
	s, err := own("pat-01", 2, 100000)
	e.ok("a study that waits no longer", err)
	c := expiryOf(s.ID, 100001, s.Updated, 50)
	c.OwnKey = otherPreparedKey
	_, err = e.changeStudy(c)
	e.wantPrecondition("its expiry moved past that of another's patient", err)
	c.Expires = at(90000)
	_, err = e.changeStudy(c)
	e.ok("its expiry moved earlier", err)
	if got, err := e.p.PreparedPatient(e.ctx, theirs.ID); err != nil || got != theirs {
		e.Errorf("another's patient is now %+v (%v), want %+v", got, err, theirs)
	}
	mine, err := own("pat-02", 3, 100000)
	e.ok("a study of its own patient", err)
	_, err = own("pat-02", 4, 100001)
	e.ok("a later one", err)
	if got, err := e.p.PreparedPatient(e.ctx, mine.PatientID); err != nil || !got.Expires.Equal(at(100001)) {
		e.Errorf("its own patient waits until %v (%v), want its last study's expiry", got.Expires, err)
	}
}

// testPreparedBind guards the one replacement of a minted UID: the study is
// found by the new one alone, whichever it had; the same UID again changes and
// records nothing; another is a Conflict; and a UID another record holds is
// refused.
func testPreparedBind(e *penv) {
	minted := newPreparedStudy("pat-01", "stu-1", 1, 10)
	minted.UIDGiven = false
	s := e.prepare(minted)
	e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	bind := func(n, seconds int) (tenant.PreparedStudy, string, error) {
		a := e.audit()
		got, err := e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(n), mintedAs(1), at(seconds), a, nil)
		return got, a.ID, err
	}
	_, _, err := bind(2, 20)
	e.wantKind("a bind of a UID another study holds", err, fault.Conflict)
	got, entry, err := bind(3, 21)
	e.ok("BindPreparedStudy", err)
	want := s
	want.UIDGiven, want.Updated = true, at(21).UTC()
	if got != want || !e.auditIDs()[entry] {
		e.Errorf("the bind answers %+v, want %+v with its entry", got, want)
	}
	if len(e.matches(joinDigest(2), 30)) != 0 || !slices.Equal(e.matches(joinDigest(7), 30), []string{s.ID}) {
		e.Error("after the bind the study is found by its minted UID, or not by the given one")
	}
	if got, entry, err := bind(3, 40); err != nil || got != want || e.auditIDs()[entry] {
		e.Errorf("the same bind again answers %+v, %v; want %+v and no entry", got, err, want)
	}
	_, _, err = bind(4, 41)
	e.wantKind("a bind of another UID", err, fault.Conflict)
}

// testPreparedRepeats guards a request sent again: its claim, taken with the
// record, names the first record for the caller to answer with, though the
// repeat itself is refused by the labels held; the same id of the request with
// other labels is refused by the claim.
func testPreparedRepeats(e *penv) {
	send := func(s tenant.NewPreparedStudy) error {
		a := e.audit()
		a.Object = s.ID
		_, err := e.p.CreatePreparedStudy(e.ctx, s, a.WithDetails(master.DetailClientRequestID, "req-1"), nil)
		return err
	}
	first := newPreparedStudy("pat-01", "stu-1", 1, 10)
	e.ok("the first request", send(first))
	e.wantKind("the request again", send(newPreparedStudy("pat-01", "stu-1", 1, 11)), fault.Conflict)
	a := e.audit()
	claims, ok := e.p.(master.RequestClaims)
	if !ok {
		e.Fatal("the store reads no request claims")
	}
	if got, err := claims.RequestClaim(e.ctx, "key:"+a.KeyID, a.Method, "req-1", at(0).Add(-time.Hour)); err != nil || got.Result != first.ID {
		e.Errorf("the claim names %+v, %v; want the first study %s", got, err, first.ID)
	}
	other := newPreparedStudy("pat-02", "stu-2", 2, 12)
	err := send(other)
	var rep *master.RequestRepeated
	if !errors.As(err, &rep) || rep.Result != first.ID {
		e.Errorf("the request's id used again answers %v, want RequestRepeated naming %s", err, first.ID)
	}
	if _, err := e.p.PreparedStudy(e.ctx, other.ID); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the repeated request stored its study: %v", err)
	}
}
