// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A change of a waiting prepared record, and the events that tell of one.

// relabelOf returns the change of the record id, read with updated, to the
// label at the second given.
func relabelOf(id, to string, updated time.Time, seconds int) tenant.PreparedChange {
	return tenant.PreparedChange{ID: id, Label: to, SetLabel: true, IfUpdated: updated, Now: at(seconds)}
}

// expiryOf is relabelOf of a new expiry.
func expiryOf(id string, expires int, updated time.Time, seconds int) tenant.PreparedChange {
	return tenant.PreparedChange{ID: id, Expires: at(expires), SetExpires: true, IfUpdated: updated, Now: at(seconds)}
}

func (e *penv) changeStudy(c tenant.PreparedChange) (tenant.PreparedStudy, error) {
	return e.p.UpdatePreparedStudy(e.ctx, c, e.audit(), nil)
}

func (e *penv) changePatient(c tenant.PreparedChange) (tenant.PreparedPatient, error) {
	return e.p.UpdatePreparedPatient(e.ctx, c, e.audit(), nil)
}

// preparedEvents returns the events of prepared records so far, oldest first,
// each as its type and the id it names, a study's when it names one.
func (e *penv) preparedEvents() ([]string, []*tenant.PreparedRecordChanged) {
	e.Helper()
	events, ok := e.p.(tenant.Events)
	if !ok {
		e.Fatal("the store reads no events")
	}
	page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventStudyPrepared, tenant.EventPreparedChanged,
		tenant.EventStudyFilled, tenant.EventPreparedExpired, tenant.EventPreparedRemoved}, 500)
	e.ok("ReadEvents", err)
	var names []string
	var all []*tenant.PreparedRecordChanged
	for _, ev := range page.Events {
		p, ok := ev.Payload.(*tenant.PreparedRecordChanged)
		if !ok || p.EventType() != ev.Type {
			e.Fatalf("the event %s carries %T", ev.Type, ev.Payload)
		}
		id := p.StudyID
		if id == "" {
			id = p.PatientID
		}
		names, all = append(names, string(ev.Type)+" "+id), append(all, p)
	}
	return names, all
}

// arrive identifies a reception of study n under the labels with the ids of
// the prepared records it was given, and returns its id.
func (e *penv) arrive(n int, patient, study string, ids tenant.PreparedIDs) (string, error) {
	e.Helper()
	r := e.openReception("recv-a", n, at(10+n))
	r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(20 + n)}, nil)
	e.ok("StepReception quiet", err)
	_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(30 + n),
		PatientLabel: patient, StudyLabel: study, Storage: "store", Prepared: ids, PreparedUIDGiven: e.uidGiven(ids)}, nil)
	return r.ID, err
}

// uidGiven answers what an identify step says of the record it matched, as the
// record is now; false when there is none.
func (e *penv) uidGiven(ids tenant.PreparedIDs) bool {
	e.Helper()
	if ids.Study == "" {
		return false
	}
	s, err := e.p.PreparedStudy(e.ctx, ids.Study)
	if err != nil && fault.KindOf(err) != fault.NotFound {
		e.Fatalf("PreparedStudy: %v", err)
	}
	return s.UIDGiven
}

// testPreparedChanged guards a change that is taken: the label, the expiry or
// both of a waiting study, and of a patient with every study waiting under it,
// by the etag of the record; the id, the UID and the patient stay, the study is
// found by its new labels alone; the entry names no label; a patient waits as
// long as its last study; the old labels are free; and the same values again
// change nothing and tell nobody.
func testPreparedChanged(e *penv) {
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	audit := e.audit()
	c := relabelOf(s.ID, "stu-one", s.Updated, 20)
	c.Expires, c.SetExpires = at(300000), true
	got, err := e.p.UpdatePreparedStudy(e.ctx, c, audit, nil)
	e.ok("UpdatePreparedStudy", err)
	want := s
	want.Label, want.Expires, want.Updated = "stu-one", at(300000).UTC(), at(20).UTC()
	if got != want {
		e.Errorf("the change answers %+v, want %+v", got, want)
	}
	if back, err := e.p.PreparedStudy(e.ctx, s.ID); err != nil || back != want {
		e.Errorf("the changed study reads back %+v (%v), want %+v", back, err, want)
	}
	if ids := e.matches(joinDigest(2), 30); !slices.Equal(ids, []string{s.ID}) {
		e.Errorf("by its UID the changed study is found as %v", ids)
	}
	if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "STU-ONE", at(30)); err != nil || !ok {
		e.Errorf("the study is not found by its new label: %v, %v", ok, err)
	}
	if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "stu-1", at(30)); err != nil || ok {
		e.Errorf("the study is found by the label it had: %v, %v", ok, err)
	}
	p, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	if err != nil || !p.Expires.Equal(at(300000)) {
		e.Errorf("the patient waits until %v (%v), want its study's new expiry", p.Expires, err)
	}
	for _, a := range e.allAudit(master.AuditFilter{}) {
		if a.ID == audit.ID && strings.Contains(fmt.Sprintf("%+v", a), "stu-") {
			e.Errorf("the entry names a label: %+v", a)
		}
	}
	if !e.auditIDs()[audit.ID] {
		e.Error("the change wrote no entry")
	}
	other := e.prepare(newPreparedStudy("pat-01", "stu-1", 2, 21))

	names, _ := e.preparedEvents()
	again := relabelOf(s.ID, "stu-one", got.Updated, 31)
	again.Expires, again.SetExpires = at(300000), true
	if same, err := e.changeStudy(again); err != nil || same != got {
		e.Errorf("the same values again answer %+v (%v), want %+v", same, err, got)
	}
	if now, _ := e.preparedEvents(); !slices.Equal(now, names) {
		e.Errorf("the same values again wrote the events %v", now[len(names):])
	}

	moved, err := e.changePatient(relabelOf(p.ID, "PAT-01", p.Updated, 40))
	e.ok("a patient's label in another case", err)
	moved, err = e.changePatient(relabelOf(p.ID, "subject-1", moved.Updated, 41))
	e.ok("UpdatePreparedPatient", err)
	if moved.Label != "subject-1" || moved.ID != p.ID || !moved.Expires.Equal(p.Expires) {
		e.Errorf("the change answers %+v", moved)
	}
	for _, id := range []string{s.ID, other.ID} {
		st, err := e.p.PreparedStudy(e.ctx, id)
		if err != nil || st.PatientLabel != "subject-1" || !st.Updated.After(at(31)) {
			e.Errorf("the patient's study is %+v (%v), want the new label and another etag", st, err)
		}
	}
	if _, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, "subject-1", "stu-one", at(50)); err != nil || !ok {
		e.Errorf("the study is not found under its patient's new label: %v, %v", ok, err)
	}
	e.prepare(newPreparedStudy("pat-01", "stu-one", 3, 50))
}

// testPreparedChangeRefused guards every refusal of a change that needs no
// correction: each is of its kind, changes nothing and writes no event.
func testPreparedChangeRefused(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	next := e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	e.prepare(newPreparedStudy("pat-02", "stu-1", 3, 12))
	e.archiveAs(4, "pat-01", "stu-old", freshIDsOf(s.PatientID))
	e.archiveAs(5, "pat-05", "stu-old", freshIDs())
	_, err := e.arrive(6, "pat-01", "stu-coming", tenant.PreparedIDs{})
	e.ok("a reception of a study the rule named", err)
	// The patient of s was filled by its archived study: the refusals of a
	// patient's own change are asked of another.
	lone := e.prepare(newPreparedStudy("pat-07", "stu-1", 7, 13))
	_, err = e.arrive(8, "subject-8", "stu-1", tenant.PreparedIDs{})
	e.ok("a reception of a patient the rule named", err)
	before, _ := e.preparedEvents()

	pat, err := e.p.PreparedPatient(e.ctx, lone.PatientID)
	e.ok("PreparedPatient", err)
	refuse := errors.New("the guard refuses")
	_, err = e.p.UpdatePreparedStudy(e.ctx, relabelOf(s.ID, "stu-9", s.Updated, 20), e.audit(), func(context.Context) error { return refuse })
	if !errors.Is(err, refuse) {
		e.Errorf("a change its guard refuses answers %v", err)
	}
	another := relabelOf(s.ID, "stu-9", s.Updated, 20)
	another.OwnKey = "K0000000000z"
	for _, r := range []struct {
		what string
		c    tenant.PreparedChange
		kind fault.Kind
	}{
		{"no change", tenant.PreparedChange{ID: s.ID, IfUpdated: s.Updated, Now: at(20)}, fault.Invalid},
		{"no etag", relabelOf(s.ID, "stu-9", time.Time{}, 20), fault.Invalid},
		{"no label", relabelOf(s.ID, "", s.Updated, 20), fault.Invalid},
		{"a label that is none", relabelOf(s.ID, "a/b", s.Updated, 20), fault.Invalid},
		{"an expiry past", expiryOf(s.ID, 19, s.Updated, 20), fault.Invalid},
		{"a patient's id", relabelOf(s.PatientID, "stu-9", s.Updated, 20), fault.Invalid},
		{"no such study", relabelOf(tenant.NewStudyID(), "stu-9", s.Updated, 20), fault.NotFound},
		{"another key's study", another, fault.NotFound},
		{"an older etag", relabelOf(s.ID, "stu-9", s.Updated.Add(-time.Second), 20), fault.Aborted},
		{"its expiry passed", relabelOf(s.ID, "stu-9", s.Updated, 100000), fault.Precondition},
		{"a label waiting", relabelOf(s.ID, "STU-2", s.Updated, 20), fault.Conflict},
		{"a label archived", relabelOf(s.ID, "stu-OLD", s.Updated, 20), fault.Conflict},
		{"a label on its way", relabelOf(s.ID, "stu-coming", s.Updated, 20), fault.Precondition},
	} {
		_, err := e.changeStudy(r.c)
		e.wantKind("a study's change with "+r.what, err, r.kind)
	}
	others := relabelOf(pat.ID, "subject-7", pat.Updated, 20)
	others.OwnKey = "K0000000000z"
	for _, r := range []struct {
		what string
		c    tenant.PreparedChange
		kind fault.Kind
	}{
		{"no change", tenant.PreparedChange{ID: pat.ID, IfUpdated: pat.Updated, Now: at(20)}, fault.Invalid},
		{"no such patient", relabelOf(tenant.NewPatientID(), "subject-7", pat.Updated, 20), fault.NotFound},
		{"another key's patient", others, fault.NotFound},
		{"an older etag", relabelOf(pat.ID, "subject-7", pat.Updated.Add(-time.Second), 20), fault.Aborted},
		{"its expiry passed", relabelOf(pat.ID, "subject-7", pat.Updated, 100000), fault.Precondition},
		{"a label waiting", relabelOf(pat.ID, "PAT-02", pat.Updated, 20), fault.Conflict},
		{"a label archived", relabelOf(pat.ID, "pat-05", pat.Updated, 20), fault.Conflict},
		{"a label on its way with its study's", relabelOf(pat.ID, "subject-8", pat.Updated, 20), fault.Precondition},
		{"an expiry before its study's", expiryOf(pat.ID, 90000, pat.Updated, 20), fault.Precondition},
	} {
		_, err := e.changePatient(r.c)
		e.wantKind("a patient's change with "+r.what, err, r.kind)
	}
	archived, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	e.ok("PreparedPatient of the archived", err)
	_, err = e.changePatient(relabelOf(archived.ID, "subject-1", archived.Updated, 20))
	e.wantPrecondition("a patient archived", err)
	for _, was := range []tenant.PreparedStudy{s, next, lone} {
		if now, err := e.p.PreparedStudy(e.ctx, was.ID); err != nil || now != was {
			e.Errorf("after the refusals the study is %+v (%v), want %+v", now, err, was)
		}
	}
	if now, _ := e.preparedEvents(); !slices.Equal(now, before) {
		e.Errorf("the refusals wrote the events %v", now[len(before):])
	}

	// A key that changes only its own: its patient, under which another's waits.
	mine := newPreparedStudy("pat-20", "stu-1", 20, 30)
	mine.KeyID = "K0000000000z"
	made := e.prepare(mine)
	e.prepare(newPreparedStudy("pat-20", "stu-2", 21, 31))
	pat, err = e.p.PreparedPatient(e.ctx, made.PatientID)
	e.ok("PreparedPatient", err)
	c := relabelOf(pat.ID, "subject-20", pat.Updated, 40)
	c.OwnKey = mine.KeyID
	_, err = e.changePatient(c)
	e.wantPrecondition("a patient under which another key's study waits", err)
	c = relabelOf(made.ID, "stu-mine", made.Updated, 40)
	c.OwnKey = mine.KeyID
	_, err = e.changeStudy(c)
	e.ok("a change of a study the key made", err)
}

// freshIDsOf returns new ids for a study of the patient id.
func freshIDsOf(patient string) tenant.CatalogIDs {
	ids := freshIDs()
	ids.Patient = patient
	return ids
}

// testPreparedChangeMeetsFiles guards a change against files on their way: a
// reception given the record's ids refuses it until the reception ends; the
// identify step of a reception that read the labels before a change is refused
// and takes the new ones; one whose study was removed meanwhile is refused, and
// one whose patient has no record, or whose study is archived, is not; and a
// study filled or ended takes no change.
func testPreparedChangeMeetsFiles(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	ids := tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}
	_, err := e.changeStudy(relabelOf(s.ID, "stu-one", s.Updated, 20))
	e.ok("UpdatePreparedStudy", err)
	_, err = e.arrive(1, "pat-01", "stu-1", ids)
	e.wantPrecondition("an identify step with the study's old label", err)
	pat, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	e.ok("PreparedPatient", err)
	pat, err = e.changePatient(relabelOf(pat.ID, "pat-one", pat.Updated, 21))
	e.ok("UpdatePreparedPatient", err)
	_, err = e.arrive(2, "pat-01", "stu-x", tenant.PreparedIDs{Patient: s.PatientID})
	e.wantPrecondition("an identify step with the patient's old label", err)
	id, err := e.arrive(3, "pat-one", "stu-one", ids)
	e.ok("an identify step with the labels of now", err)
	changed, err := e.p.PreparedStudy(e.ctx, s.ID)
	e.ok("PreparedStudy", err)
	_, err = e.changeStudy(relabelOf(s.ID, "stu-two", changed.Updated, 50))
	e.wantPrecondition("a study whose files are on their way", err)
	_, err = e.changePatient(relabelOf(pat.ID, "pat-two", pat.Updated, 50))
	e.wantPrecondition("a patient whose files are on their way", err)
	r, _, err := e.p.Reception(e.ctx, id)
	e.ok("Reception", err)
	if r.PatientLabel != "pat-one" || r.StudyLabel != "stu-one" {
		e.Errorf("the reception is under %s/%s", r.PatientLabel, r.StudyLabel)
	}

	gone := e.prepare(newPreparedStudy("pat-05", "stu-1", 50, 10))
	goneIDs := tenant.PreparedIDs{Patient: gone.PatientID, Study: gone.ID}
	_, err = e.p.RemovePreparedStudy(e.ctx, gone.ID, e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	_, err = e.arrive(50, "pat-05", "stu-1", goneIDs)
	e.wantPrecondition("an identify step with the labels of a study removed", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, gone.PatientID, e.audit(), nil)
	e.ok("RemovePreparedPatient", err)
	_, err = e.arrive(51, "pat-05", "stu-rule", tenant.PreparedIDs{Patient: gone.PatientID})
	e.ok("an identify step with the id of a patient no record has", err)

	known := freshIDs()
	e.archiveAs(52, "pat-06", "stu-1", known)
	_, err = e.arrive(53, "pat-06", "stu-1", tenant.PreparedIDs{Patient: known.Patient, Study: known.Study})
	e.ok("an identify step with the id of a study archived, which no record has", err)

	filled := e.prepare(newPreparedStudy("pat-03", "stu-1", 30, 10))
	e.archiveAs(30, "pat-03", "stu-1", tenant.CatalogIDs{Patient: filled.PatientID, Study: filled.ID, Series: tenant.NewSeriesID()})
	filled = e.wantStudyState("archived", filled.ID, tenant.PreparedFilled)
	_, err = e.changeStudy(relabelOf(filled.ID, "stu-9", filled.Updated, 2000))
	e.wantPrecondition("a filled study", err)

	ended := e.prepare(newPreparedStudy("pat-04", "stu-1", 40, 10))
	e.archiveAs(40, "pat-04", "stu-rule", freshIDsOf(ended.PatientID))
	_, err = e.p.EndPreparedStudies(e.ctx, []tenant.ArchivedElsewhere{{ID: ended.ID, StudyUID: uidOf(1, 40)}}, at(2000), e.endAudit)
	e.ok("EndPreparedStudies", err)
	ended = e.wantStudyState("archived elsewhere", ended.ID, tenant.PreparedExpired)
	_, err = e.changeStudy(relabelOf(ended.ID, "stu-9", ended.Updated, 2001))
	e.wantPrecondition("an ended study", err)
}

// testPreparedEvents guards the events of prepared records, each once, in the
// order things happened: prepared, changed, bound, filled by the commit under
// the catalog's ids, removed, and ended by the sweep with its cause; each with
// ids and labels, the source and whether a UID was given, and never a UID.
func testPreparedEvents(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	minted := newPreparedStudy("pat-01", "stu-1", 1, 10)
	minted.UIDGiven = false
	s := e.prepare(minted)
	s, err := e.changeStudy(expiryOf(s.ID, 150000, s.Updated, 11))
	e.ok("UpdatePreparedStudy", err)
	_, err = e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(1), mintedAs(1), at(12), e.audit(), nil)
	e.ok("BindPreparedStudy", err)
	e.archiveAs(1, "pat-01", "stu-1", tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()})
	gone := e.prepare(newPreparedStudy("pat-02", "stu-1", 2, 13))
	_, err = e.p.RemovePreparedStudy(e.ctx, gone.ID, e.audit(), nil)
	e.ok("RemovePreparedStudy", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, gone.PatientID, e.audit(), nil)
	e.ok("RemovePreparedPatient", err)
	late := e.prepare(newPreparedStudy("pat-03", "stu-1", 3, 14))
	e.archiveAs(4, "pat-04", "stu-rule", freshIDs())
	e.trustClock(200000)
	_, err = e.p.RemoveExpiredPrepared(e.ctx, at(200000), 10, e.endAudit)
	e.ok("RemoveExpiredPrepared", err)

	names, all := e.preparedEvents()
	want := []string{"study_prepared " + s.ID, "prepared_changed " + s.ID, "prepared_changed " + s.ID, "study_filled " + s.ID,
		"study_prepared " + gone.ID, "prepared_removed " + gone.ID, "prepared_removed " + gone.PatientID,
		"study_prepared " + late.ID, "prepared_expired " + late.ID, "prepared_expired " + late.PatientID}
	if !slices.Equal(names, want) {
		e.Fatalf("the events are\n%s\nwant\n%s", strings.Join(names, "\n"), strings.Join(want, "\n"))
	}
	first, bound, filled, ended := all[0], all[2], all[3], all[8]
	if first.PatientID != s.PatientID || first.PatientLabel != "pat-01" || first.StudyLabel != "stu-1" || first.Source != tenant.PreparedByAPI ||
		first.UIDGiven || first.Expires != at(100000).UnixMicro() || first.Cause != "" {
		e.Errorf("study_prepared says %+v", first)
	}
	if !bound.UIDGiven || bound.Expires != at(150000).UnixMicro() || !filled.UIDGiven || filled.PatientID != s.PatientID || filled.StudyLabel != "stu-1" {
		e.Errorf("the bound study's events say %+v and %+v", bound, filled)
	}
	if ended.Cause != tenant.PreparedNothingArrived {
		e.Errorf("prepared_expired says %+v", ended)
	}
	for i, p := range all {
		if strings.Contains(fmt.Sprintf("%+v", p), "1.2.") || strings.Contains(fmt.Sprintf("%+v", p), "2.25.") {
			e.Errorf("the event %s names a UID: %+v", names[i], p)
		}
	}
}

// testPreparedChangeAtOnce guards a change that races others through two
// openings of the tenant. Beside a create of the label it takes, exactly one
// of the two holds the label. Beside the identify step of the record's files,
// the reception's labels are the record's, whichever came first: files are
// never archived under a label the record no longer has.
func testPreparedChangeAtOnce(e *penv, other tenant.Pipeline) {
	e.createReceiver("recv-a", "store", 11112)
	const rounds = 8
	for k := range rounds {
		patient := fmt.Sprintf("pat-c%d", k)
		s := e.prepare(newPreparedStudy(patient, "stu-1", 300+2*k, 10))
		var changed, made error
		var wg sync.WaitGroup
		wg.Go(func() {
			changed = whileBusy(func() error {
				_, err := other.UpdatePreparedStudy(e.ctx, relabelOf(s.ID, "stu-2", s.Updated, 20), e.audit(), nil)
				return err
			})
		})
		wg.Go(func() {
			made = whileBusy(func() error {
				_, err := e.p.CreatePreparedStudy(e.ctx, newPreparedStudy(patient, "stu-2", 301+2*k, 20), e.audit(), nil)
				return err
			})
		})
		wg.Wait()
		if (changed == nil) == (made == nil) {
			e.Errorf("round %d: the change answers %v and the create of its label %v, want one refused", k, changed, made)
			continue
		}
		refused := changed
		if refused == nil {
			refused = made
		}
		e.wantKind("the later of the two", refused, fault.Conflict)
	}
	for k := range rounds {
		n := 400 + k
		s := e.prepare(newPreparedStudy(fmt.Sprintf("pat-i%d", k), "stu-1", n, 10))
		r := e.openReception("recv-a", n, at(10+n))
		r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(20 + n)}, nil)
		e.ok("StepReception quiet", err)
		var changed, named error
		var wg sync.WaitGroup
		wg.Go(func() {
			changed = whileBusy(func() error {
				_, err := other.UpdatePreparedStudy(e.ctx, relabelOf(s.ID, "stu-2", s.Updated, 20), e.audit(), nil)
				return err
			})
		})
		wg.Go(func() {
			named = whileBusy(func() error {
				_, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(30 + n),
					PatientLabel: s.PatientLabel, StudyLabel: s.Label, Storage: "store", Prepared: tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}, PreparedUIDGiven: s.UIDGiven}, nil)
				return err
			})
		})
		wg.Wait()
		if (changed == nil) == (named == nil) {
			e.Errorf("round %d: the change answers %v and the naming of its files %v, want one refused", k, changed, named)
			continue
		}
		refused := changed
		if refused == nil {
			refused = named
		}
		e.wantPrecondition("the later of the two", refused)
	}
}

// testPreparedChangeHeld guards a change of a label against corrections: the
// labels one holds, and those a delete for good names, are refused for a study
// and for a patient as they are for a create.
func testPreparedChangeHeld(e *cenv) {
	e.setupTwo()
	s := e.prepare(newPreparedStudy("pat-08", "stu-1", 50, 400))
	p, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	e.ok("PreparedPatient", err)
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-new", 450)
	e.ok("PrepareCorrection of a relabel", err)
	if c.State != record.StatePrepared {
		e.Fatalf("the relabel is %s; the check would prove nothing", c.State)
	}
	_, err = e.p.UpdatePreparedPatient(e.ctx, relabelOf(p.ID, "PAT-NEW", p.Updated, 460), e.audit(), nil)
	var held *tenant.LabelConflict
	if !errors.As(err, &held) || held.Correction != c.ID {
		e.Errorf("a label a relabel takes answers %v, want a refusal naming the correction", err)
	}
	e.commit(c.ID, 470, nil)
	e.purgeNow(c.ID, 480)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-new"}, 500)
	e.commit(d.ID, 502, nil)
	e.purgeNow(d.ID, 510)
	_, err = e.p.UpdatePreparedPatient(e.ctx, relabelOf(p.ID, "pat-new", p.Updated, 520), e.audit(), nil)
	if err == nil || !strings.Contains(fault.Message(err), d.ID) {
		e.Errorf("the label of a patient deleted for good answers %v, want a refusal naming %s", err, d.ID)
	}
	if now, err := e.p.PreparedPatient(e.ctx, p.ID); err != nil || now != p {
		e.Errorf("after the refusals the patient is %+v (%v), want %+v", now, err, p)
	}
}
