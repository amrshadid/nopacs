// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedNaming names plainly what the tests compare: every synthetic file
// is of the patient "Pat-4MR1", its study's label is made of its date.
var preparedNaming = &naming.Spec{Patient: "Pat-{PatientID}", Study: "Stu-{StudyDate}", Series: "ser-{SeriesInstanceUID}"}

// newPreparedEnv returns an env whose receiver archives as received, names by
// preparedNaming and accepts given labels or not.
func newPreparedEnv(t *testing.T, accepts bool, opts envOptions) *env {
	t.Helper()
	opts.naming, opts.deid = preparedNaming, &deidOptions{asReceived: true}
	e := newEnv(t, opts)
	if accepts {
		e.acceptGivenLabels("dimse", true)
	}
	return e
}

// acceptGivenLabels sets the switch of a receiver, past the pipeline's cache
// of it.
func (e *env) acceptGivenLabels(receiver string, on bool) {
	e.t.Helper()
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: receiver, AcceptGivenLabels: on},
		[]tenant.ReceiverField{tenant.FieldAcceptGivenLabels}, t0, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
}

// prepare prepares a study of the UID, for a day.
func (e *env) prepare(patient, study, studyUID string) tenant.PreparedStudy {
	e.t.Helper()
	uid, err := prepared.UID(testDeidKeys.UID, studyUID)
	if err != nil {
		e.t.Fatal(err)
	}
	s, err := e.store.CreatePreparedStudy(e.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: patient, Label: study, UID: uid, UIDGiven: true, Source: tenant.PreparedByAPI, KeyID: "K1234567890a",
		Expires: e.clock.Now().Add(24 * time.Hour), Now: e.clock.Now()}, e.audit(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// archivedAt requires the catalog to hold the study at the labels, of the UID
// and with the ids given (an empty id is any).
func (e *env) archivedAt(patient, study, studyUID, patientID, studyID string) tenant.CatalogStudy {
	e.t.Helper()
	s, err := e.store.CatalogStudy(e.ctx, patient, study)
	if err != nil {
		e.t.Fatalf("the catalog has no %s/%s: %v; held %+v", patient, study, err, e.held())
	}
	if s.StudyUID != studyUID || patientID != "" && s.PatientID != patientID || studyID != "" && s.ID != studyID {
		e.t.Fatalf("archived %s of patient %s under UID %s, want %s of %s under %s", s.ID, s.PatientID, s.StudyUID, studyID, patientID, studyUID)
	}
	return s
}

// allHeld requires exactly n held files, each with the reason, level and
// fault, and nothing archived.
func (e *env) allHeld(n int, reason tenant.QuarantineReason, level, faultWord string) []tenant.QuarantinedFile {
	e.t.Helper()
	held := e.held()
	if len(held) != n {
		e.t.Fatalf("%d files held, want %d: %+v", len(held), n, held)
	}
	for _, q := range held {
		if q.Reason != reason || q.Details["label"] != level || q.Details["fault"] != faultWord || !q.ContentKept {
			e.t.Fatalf("held as %s %v, want %s of the %s label for %s, its bytes kept", q.Reason, q.Details, reason, level, faultWord)
		}
	}
	for _, r := range e.receptions() {
		if r.Counts.FilesArchived != 0 {
			e.t.Fatalf("%d files archived beside the held", r.Counts.FilesArchived)
		}
	}
	return held
}

// stateOfPrepared returns where a prepared study stands.
func (e *env) stateOfPrepared(id string) tenant.PreparedState {
	e.t.Helper()
	s, err := e.store.PreparedStudy(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return s.State
}

// TestAPreparedStudyIsArchivedAsPrepared guards the arrival of a prepared
// study at a receiver that accepts given labels: its files are archived under
// the labels and the ids it was prepared with and its own Study Instance UID,
// each series named by the naming rule, and the records are filled; a later
// file lands beside the first, and so does one the rule could not name; a
// study prepared with its patient's label only has the study label the rule
// makes; and a study nobody prepared is the rule's.
func TestAPreparedStudyIsArchivedAsPrepared(t *testing.T) {
	for _, c := range []struct{ name, given, want string }{
		{"both labels", "visit-1", "visit-1"},
		{"the patient's label only", "", "Stu-20250101"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPreparedEnv(t, true, envOptions{})
			s := e.prepare("cohort-7", c.given, "2.25.10")
			e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
			e.sendBytes(withUIDs(t, "2.25.10", "2.25.12", "2.25.121", "20250101"), Received)
			e.settle(1)
			e.archivedAt("cohort-7", c.want, "2.25.10", s.PatientID, s.ID)
			for _, u := range []string{"2.25.11", "2.25.12"} {
				if _, err := e.store.CatalogSeries(e.ctx, label.Path{Patient: "cohort-7", Study: c.want, Series: "ser-" + u}); err != nil {
					t.Errorf("series %s: %v", u, err)
				}
			}
			if got := e.stateOfPrepared(s.ID); got != tenant.PreparedFilled {
				t.Errorf("the record is %s, want filled", got)
			}
			if p, err := e.store.PreparedPatient(e.ctx, s.PatientID); err != nil || p.State != tenant.PreparedFilled {
				t.Errorf("the patient's record is %s (%v), want filled", p.State, err)
			}

			e.sendBytes(withoutPatientID(t, withUIDs(t, "2.25.10", "2.25.13", "2.25.131", "20250101")), Received)
			e.sendBytes(withUIDs(t, "2.25.20", "2.25.21", "2.25.211", "20250202"), Received)
			e.settle(3)
			if got := e.archivedAt("cohort-7", c.want, "2.25.10", s.PatientID, s.ID); got.Series != 3 {
				t.Errorf("%d series, want the later one beside the first two; held %+v", got.Series, e.held())
			}
			e.archivedAt("Pat-4MR1", "Stu-20250202", "2.25.20", "", "")
		})
	}
}

// TestAPreparedStudyNeedsNoPatientID guards the first files of a prepared
// study that lack what the rule makes a patient label of: the label was
// given, so they are archived and not held.
func TestAPreparedStudyNeedsNoPatientID(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withoutPatientID(t, withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101")), Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
}

// TestAReceiverHoldsLabelsItDoesNotAccept guards the switch, off for a new
// receiver: a prepared study's files are held for the fault that says so,
// never archived under the rule's labels, and the record keeps waiting; once
// the receiver accepts them, their release archives them as prepared.
func TestAReceiverHoldsLabelsItDoesNotAccept(t *testing.T) {
	e := newPreparedEnv(t, false, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.12", "2.25.121", "20250101"), Received)
	e.settle(1)
	held := e.allHeld(2, tenant.QuarantineBadLabel, "study", tenant.FaultGivenLabelsNotAccepted)
	if got := e.stateOfPrepared(s.ID); got != tenant.PreparedWaiting {
		t.Errorf("the record is %s, want it waiting", got)
	}
	e.acceptGivenLabels("dimse", true)
	for _, q := range held {
		if _, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	e.settle(2)
	if got := e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID); got.Series != 2 {
		t.Errorf("%d series, want both released", got.Series)
	}
}

// TestADeidentifyingReceiverHoldsPreparedStudies guards a receiver that
// de-identifies: it holds a prepared study's files whatever its switch says,
// under neither the given labels nor the rule's, and so are files that must
// be de-identified at a receiver that archives as received.
func TestADeidentifyingReceiverHoldsPreparedStudies(t *testing.T) {
	for _, accepts := range []bool{false, true} {
		e := newEnv(t, envOptions{deid: &deidOptions{}})
		e.acceptGivenLabels("dimse", accepts)
		s := e.prepare("cohort-7", "visit-1", "2.25.10")
		e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
		e.settle(1)
		e.allHeld(1, tenant.QuarantineBadLabel, "study", tenant.FaultGivenLabelsDeidentified)
		if got := e.stateOfPrepared(s.ID); got != tenant.PreparedWaiting {
			t.Errorf("the record is %s, want it waiting", got)
		}
	}
	db := &faultyDB{}
	db.markMust.Store(true)
	e := newPreparedEnv(t, true, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	e.allHeld(1, tenant.QuarantineBadLabel, "study", tenant.FaultGivenLabelsDeidentified)
}

// TestTwoPreparedStudiesOfOneUIDAreHeld guards a UID two prepared studies
// match, one by the form a receiver that de-identifies archives, the other as
// received: neither is chosen.
func TestTwoPreparedStudiesOfOneUIDAreHeld(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	u := remapped("2.25.10")
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("cohort-8", "visit-1", u)
	e.sendBytes(withUIDs(t, u, "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	e.allHeld(1, tenant.QuarantineLabelConflict, "study", tenant.FaultTwoPreparedStudies)
}

// TestTheRulesLabelsBesidePreparedOnes guards a study nobody prepared whose
// labels, made by the rule, meet prepared ones: a study label kept for
// another study is not taken, nor one that differs in its letters' case only;
// a patient label takes the prepared patient's id, but not in another case;
// and a patient already archived keeps its own id.
func TestTheRulesLabelsBesidePreparedOnes(t *testing.T) {
	file := func(t *testing.T) []byte { return withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101") }
	for _, c := range []struct {
		name, patient, study string
		level, fault         string
	}{
		{"the study label is kept", "Pat-4MR1", "Stu-20250101", "study", tenant.FaultHeldByPrepared},
		{"in another case", "Pat-4MR1", "stu-20250101", "study", tenant.FaultCaseCollision},
		{"the patient label in another case", "pat-4mr1", "visit-1", "patient", tenant.FaultCaseCollision},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPreparedEnv(t, true, envOptions{})
			s := e.prepare(c.patient, c.study, "2.25.99")
			e.sendBytes(file(t), Received)
			e.settle(1)
			e.allHeld(1, tenant.QuarantineLabelConflict, c.level, c.fault)
			if got := e.stateOfPrepared(s.ID); got != tenant.PreparedWaiting {
				t.Errorf("the record is %s, want it waiting", got)
			}
		})
	}
	t.Run("the patient is prepared", func(t *testing.T) {
		e := newPreparedEnv(t, false, envOptions{})
		s := e.prepare("Pat-4MR1", "visit-1", "2.25.99")
		e.sendBytes(file(t), Received)
		e.settle(1)
		got := e.archivedAt("Pat-4MR1", "Stu-20250101", "2.25.10", s.PatientID, "")
		if got.ID == s.ID {
			t.Error("the study took the id of another prepared study")
		}
		if st := e.stateOfPrepared(s.ID); st != tenant.PreparedWaiting {
			t.Errorf("the study's record is %s, want it waiting", st)
		}
	})
	t.Run("the patient is archived", func(t *testing.T) {
		e := newPreparedEnv(t, true, envOptions{})
		e.sendBytes(file(t), Received)
		e.settle(1)
		first := e.archivedAt("Pat-4MR1", "Stu-20250101", "2.25.10", "", "")
		s := e.prepare("Pat-4MR1", "visit-2", "2.25.20")
		e.sendBytes(withUIDs(t, "2.25.20", "2.25.21", "2.25.211", "20250202"), Received)
		e.settle(2)
		e.archivedAt("Pat-4MR1", "visit-2", "2.25.20", first.PatientID, s.ID)
	})
}

// TestAnExpiredPreparedStudyIsTheRules guards the expiry: from that moment
// the study's files are named by the rule, though the record is still there.
func TestAnExpiredPreparedStudyIsTheRules(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.clock.Advance(25 * time.Hour)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	if got := e.archivedAt("Pat-4MR1", "Stu-20250101", "2.25.10", "", ""); got.ID == s.ID {
		t.Error("the study took the id of an expired record")
	}
}

// deletedPatient is the tenant's database with a patient deleted since.
type deletedPatient struct {
	tenant.Pipeline
	label string
}

func (d deletedPatient) DeletedMatches(_ context.Context, p tenant.DeletedProbe) (tenant.DeletedMatch, error) {
	m := tenant.DeletedMatch{Series: map[string]string{}, Instances: map[string]string{}, Rejected: map[string]bool{}}
	if p.Patient == d.label {
		m.Patient = corrDelete
	}
	return m, nil
}

// TestPreparingDoesNotBringBackDeletedData guards a delete against a prepared
// study: files of a patient deleted under the label the rule makes, or under
// the label given, are held as was_deleted with nothing of them kept, also
// where the receiver would hold them for the labels.
func TestPreparingDoesNotBringBackDeletedData(t *testing.T) {
	for _, accepts := range []bool{true, false} {
		for _, deleted := range []string{"Pat-4MR1", "cohort-7"} {
			if !accepts && deleted == "cohort-7" {
				continue // Not archived under it, so not looked for there.
			}
			e := newPreparedEnv(t, accepts, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { return deletedPatient{p, deleted} }})
			e.prepare("cohort-7", "visit-1", "2.25.10")
			e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
			e.settle(1)
			held := e.held()
			if len(held) != 1 || held[0].Reason != tenant.QuarantineWasDeleted || held[0].ContentKept {
				t.Errorf("%s deleted, accepts %v: held %+v, want was_deleted with no bytes kept", deleted, accepts, held)
			}
		}
	}
}

// TestIDsOfAPreparedStudyOutliveItsRecord guards the ids between the identify
// step and the commit: the record is removed there and the commit refused
// once, and the study is archived with the labels and ids it was identified
// with all the same.
func TestIDsOfAPreparedStudyOutliveItsRecord(t *testing.T) {
	db := &faultyDB{}
	db.commitFails.Store(1)
	var e *env
	var s tenant.PreparedStudy
	removed := make(chan error, 1)
	hook := func(point string) {
		if point == "identify.after-step" {
			_, err := e.store.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil)
			removed <- err
		}
	}
	e = newPreparedEnv(t, true, envOptions{hook: hook, db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s = e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	rs := e.settle(1)
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if rs[0].Prepared != (tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}) {
		t.Errorf("the reception keeps %+v", rs[0].Prepared)
	}
	e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
}

// TestAStudyPreparedAfterItsIdentifyStepEnds guards a study prepared while
// its files are between the identify step and the commit, had the check of the
// receptions missed them: the files keep the rule's labels, and the sweep ends
// the record with the cause that says so.
func TestAStudyPreparedAfterItsIdentifyStepEnds(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	// Prepared for a UID the catalog's transaction does not compare: the
	// digests of the archived study and the forms of another, as a check that
	// read too early leaves it.
	key, keyAsReceived := "", ""
	if u, err := prepared.UID(testDeidKeys.UID, "2.25.10"); err != nil {
		t.Fatal(err)
	} else {
		key, keyAsReceived = u.JoinKeys()
	}
	s, err := e.store.CreatePreparedStudy(e.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: "cohort-7", Label: "visit-1", UID: tenant.NewPreparedUID(key, keyAsReceived, "2.25.98", "2.25.99"), UIDGiven: true,
		Source: tenant.PreparedByAPI, KeyID: "K1234567890a", Expires: t0.Add(48 * time.Hour), Now: t0}, e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.Sweep(e.ctx, e.store.(prepared.Store), testDeidKeys.UID, e.clock.Now(), tenant.SettledCursor{}, func(tenant.PreparedEnd) master.AuditEntry { return e.audit() }); err != nil {
		t.Fatal(err)
	}
	got, err := e.store.PreparedStudy(e.ctx, s.ID)
	if err != nil || got.State != tenant.PreparedExpired || got.Cause != tenant.PreparedArchivedElsewhere {
		t.Errorf("the record is %s for %s (%v), want expired as archived under other labels", got.State, got.Cause, err)
	}
	e.archivedAt("Pat-4MR1", "Stu-20250101", "2.25.10", "", "")
}

// TestAnIDTakenIsNotGivenAgain guards the ids a reception keeps against rows
// made since: a prepared id a row of the catalog holds is not given to
// another row.
func TestAnIDTakenIsNotGivenAgain(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	prep := tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}
	if ids, err := e.p.idsFor(e.ctx, seriesCatalog{}, prep); err != nil || ids.Patient != s.PatientID || ids.Study != s.ID {
		t.Fatalf("free ids: %+v, %v", ids, err)
	}
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	ids, err := e.p.idsFor(e.ctx, seriesCatalog{}, prep)
	if err != nil || ids.Patient == s.PatientID || ids.Study == s.ID || ids.Patient == "" || ids.Study == "" {
		t.Errorf("ids a row holds were given again: %+v, %v", ids, err)
	}
}

// TestTheUIDKeyIsReadOnlyForPreparedStudies guards what the lookup costs and
// what its failure does: with nothing prepared the key is not asked for; with
// a study prepared and the key not readable, the step is tried again and
// never names the study by the rule.
func TestTheUIDKeyIsReadOnlyForPreparedStudies(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{manual: true})
	var asked atomic.Int64
	e.cfg.DeidKeys = func(context.Context) (engine.Keys, error) {
		if asked.Add(1) <= 2 {
			return engine.Keys{}, fault.New(fault.Unavailable, "the test's key cannot be read")
		}
		return testDeidKeys, nil
	}
	e.restart()
	e.sendBytes(withUIDs(t, "2.25.20", "2.25.21", "2.25.211", "20250202"), Received)
	e.settle(1)
	if n := asked.Load(); n != 0 {
		t.Errorf("the key was read %d times with nothing prepared", n)
	}
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(2)
	if n := asked.Load(); n < 3 {
		t.Errorf("the key was asked for %d times, want it tried again after each failure", n)
	}
	e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
}

// TestEveryPathFindsPreparedStudies guards the ways a new study comes in
// besides a receiver's own sender: a transfer, and a file whose row the
// database lost, taken in at start. Each runs the identify step, so each
// archives as prepared.
func TestEveryPathFindsPreparedStudies(t *testing.T) {
	file := withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101")
	t.Run("transfer", func(t *testing.T) {
		e := newPreparedEnv(t, false, envOptions{})
		if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main", AcceptGivenLabels: true,
			QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		s := e.prepare("cohort-7", "visit-1", "2.25.10")
		e.transfer(file)
		e.settle(1)
		e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
	})
	t.Run("start", func(t *testing.T) {
		e := newPreparedEnv(t, true, envOptions{manual: true})
		s := e.prepare("cohort-7", "visit-1", "2.25.10")
		e.recordedWithNoRow("dimse", file)
		e.restart()
		e.settle(1)
		e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
	})
}

// TestAHoldForPreparedLabelsNamesNoUID guards what a hold says: its details
// are the level and the fault, never a label given or a UID.
func TestAHoldForPreparedLabelsNamesNoUID(t *testing.T) {
	e := newPreparedEnv(t, false, envOptions{})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	rs := e.settle(1)
	if rs[0].State != reception.Quarantined {
		t.Errorf("the reception is %s, want quarantined", rs[0].State)
	}
	for _, q := range e.allHeld(1, tenant.QuarantineBadLabel, "study", tenant.FaultGivenLabelsNotAccepted) {
		for k, v := range q.Details {
			if strings.Contains(v, "2.25") || strings.Contains(v, "cohort") || strings.Contains(v, "visit") {
				t.Errorf("the hold's %s is %q", k, v)
			}
		}
	}
}

// movedPatient is the tenant's database once the patient of a prepared study
// was relabeled, merged into another or removed: ResolveCatalogID answers of
// its id as of a catalog changed since the record was last brought in step.
type movedPatient struct {
	tenant.Pipeline
	id, into string
	ref      tenant.CatalogRef
}

func (m *movedPatient) ResolveCatalogID(ctx context.Context, id string) (tenant.CatalogRef, error) {
	switch {
	case m.id == "":
	case id == m.into:
		return m.ref, nil
	case id == m.id && m.into != "":
		return tenant.CatalogRef{}, tenant.MergedError(m.into, corrDelete)
	case id == m.id:
		return m.ref, nil
	}
	return m.Pipeline.ResolveCatalogID(ctx, id)
}

// TestAPreparedStudyFollowsItsPatient guards files that arrive before the
// sweep brought their record in step: the patient's label and id are the
// catalog's of now, through a relabel and a merge, so no second patient is made
// under the old label; and a patient purged since does not have its id given
// again.
func TestAPreparedStudyFollowsItsPatient(t *testing.T) {
	db := &movedPatient{}
	e := newPreparedEnv(t, true, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	of := func() (string, string) {
		t.Helper()
		patient, id, err := e.p.preparedPatientOf(e.ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return patient, id
	}
	if patient, id := of(); patient != "cohort-7" || id != s.PatientID {
		t.Errorf("a patient that waits is %s (%s), want cohort-7 (%s)", patient, id, s.PatientID)
	}
	db.id = s.PatientID
	db.ref = tenant.CatalogRef{Level: "patient", Path: label.Path{Patient: "cohort-8"}, IDs: tenant.CatalogIDs{Patient: s.PatientID}}
	if patient, id := of(); patient != "cohort-8" || id != s.PatientID {
		t.Errorf("a patient relabeled is %s (%s), want cohort-8 (%s)", patient, id, s.PatientID)
	}
	db.into = tenant.NewPatientID()
	db.ref.IDs.Patient = db.into
	if patient, id := of(); patient != "cohort-8" || id != db.into {
		t.Errorf("a patient merged is %s (%s), want cohort-8 (%s)", patient, id, db.into)
	}
	db.id, db.into = "", ""
	gone := s
	gone.PatientID = tenant.NewPatientID() // Neither archived, nor waiting, as after a purge.
	if patient, id, err := e.p.preparedPatientOf(e.ctx, gone); err != nil || patient != "cohort-7" || id == gone.PatientID || id == "" {
		t.Errorf("a patient purged is %s (%s, %v), want cohort-7 with a new id", patient, id, err)
	}
}

// TestAStudyPreparedUnderARelabeledPatientArrives guards the same through the
// pipeline: a study prepared under an archived patient that is relabeled
// before its files come is archived under the patient's new label and id.
func TestAStudyPreparedUnderARelabeledPatientArrives(t *testing.T) {
	db := &movedPatient{}
	e := newPreparedEnv(t, true, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	db.ref = tenant.CatalogRef{Level: "patient", Path: label.Path{Patient: "cohort-8"}, IDs: tenant.CatalogIDs{Patient: tenant.NewPatientID()}}
	db.into, db.id = db.ref.IDs.Patient, s.PatientID
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	rs := e.settle(1)
	if rs[0].Prepared.Patient != db.into || rs[0].PatientLabel != "cohort-8" {
		t.Errorf("the reception was given %s (%s), want cohort-8 (%s)", rs[0].PatientLabel, rs[0].Prepared.Patient, db.into)
	}
	e.archivedAt("cohort-8", "visit-1", "2.25.10", "", s.ID)
}
