// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// prepareMinted prepares a study whose UID studyUID the server made, for a day.
func (e *env) prepareMinted(patient, study, studyUID string) tenant.PreparedStudy {
	e.t.Helper()
	uid, err := prepared.UID(testDeidKeys.UID, studyUID)
	if err != nil {
		e.t.Fatal(err)
	}
	s, err := e.store.CreatePreparedStudy(e.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: patient, Label: study, UID: uid, Source: tenant.PreparedByAPI, KeyID: "K1234567890a",
		Expires: e.clock.Now().Add(24 * time.Hour), Now: e.clock.Now()}, e.audit(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// bindOther gives the study another UID than the one made for it, made.
func (e *env) bindOther(id, made string) error {
	e.t.Helper()
	uid, err := prepared.UID(testDeidKeys.UID, "2.25.99")
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = e.store.BindPreparedStudy(e.ctx, id, uid, func(string) (tenant.PreparedUID, error) { return prepared.UID(testDeidKeys.UID, made) },
		e.clock.Now(), e.audit(), nil)
	return err
}

// giveOther gives the study another UID than the one made for it, made, as the
// server does: the pipeline is asked before the database for files of that one.
func (e *env) giveOther(id, made string) error {
	e.t.Helper()
	uid, err := prepared.UID(testDeidKeys.UID, "2.25.99")
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = e.store.BindPreparedStudy(e.ctx, id, uid, func(string) (tenant.PreparedUID, error) {
		u, err := prepared.UID(testDeidKeys.UID, made)
		if err == nil {
			err = e.p.MintedFiles(u).Refusal()
		}
		return u, err
	}, e.clock.Now(), e.audit(), nil)
	return err
}

// TestAFileLandedKeepsItsPreparedStudysUID guards a file on the disk whose row
// the batcher has not written yet: the check that decided it opened its
// reception before, so its study is not given another UID, and the file is
// archived under the prepared labels.
func TestAFileLandedKeepsItsPreparedStudysUID(t *testing.T) {
	var (
		e     *env
		study atomic.Value
		bind  = make(chan error, 1)
	)
	e = newPreparedEnv(t, true, envOptions{hook: func(point string) {
		if id, ok := study.Load().(string); ok && id != "" && point == "batch.before-add" {
			study.Store("")
			bind <- e.bindOther(id, "2.25.10")
		}
	}})
	s := e.prepareMinted("cohort-7", "visit-1", "2.25.10")
	study.Store(s.ID)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	select {
	case err := <-bind:
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "arriving") {
			t.Errorf("a bind while the landed file has no row: %v, want refused for files arriving", err)
		}
	default:
		t.Fatal("the file's row was written without its step; the check would prove nothing")
	}
	e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
}

// TestAnUndecidedFileKeepsItsPreparedStudysUID guards a file whose sender was
// answered and whose check then failed: it is in no reception and no record, so
// only the pipeline knows of it. Its study is not given another UID while it
// waits, and it is archived under the prepared labels once it is checked again.
func TestAnUndecidedFileKeepsItsPreparedStudysUID(t *testing.T) {
	var db *faultyDB
	e := newPreparedEnv(t, true, envOptions{db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &faultyDB{Pipeline: s}
		return db
	}})
	s := e.prepareMinted("cohort-7", "visit-1", "2.25.10")
	db.openFails.Store(1 << 30)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	if n := len(e.receptions()); n != 0 {
		t.Fatalf("%d receptions while the file waits, want none; the check would prove nothing", n)
	}
	err := e.giveOther(s.ID, "2.25.10")
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "arriving") {
		t.Errorf("a bind while the landed file is undecided: %v, want refused for files arriving", err)
	}
	db.openFails.Store(0)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
}

// TestAFileToBeHeldKeepsItsPreparedStudysUID guards a file decided held whose
// record is not written yet: a person may release it, so its study is not given
// another UID, no more than once the record is there.
func TestAFileToBeHeldKeepsItsPreparedStudysUID(t *testing.T) {
	var (
		e     *env
		study atomic.Value
		bind  = make(chan error, 1)
	)
	e = newPreparedEnv(t, true, envOptions{sopClasses: []string{"1.2.840.10008.5.1.4.1.1.2"}, hook: func(point string) {
		if id, ok := study.Load().(string); ok && id != "" && point == "batch.before-hold" {
			study.Store("")
			bind <- e.giveOther(id, "2.25.10")
		}
	}})
	s := e.prepareMinted("cohort-7", "visit-1", "2.25.10")
	study.Store(s.ID)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.waitFor("the file held", time.Second, func() bool { return len(e.held()) == 1 })
	if err := <-bind; fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "arriving") {
		t.Errorf("a bind before the record is written: %v, want refused for files arriving", err)
	}
	e.waitFor("the batch over", time.Second, e.p.batch.idle)
	if err := e.giveOther(s.ID, "2.25.10"); !strings.Contains(fault.Message(err), "held in quarantine") {
		t.Errorf("a bind once the record is written: %v, want refused for a file held", err)
	}
}

// TestWhichWaitingFilesKeepAPreparedStudysUID guards what the pipeline says of
// the files it could not decide: one of another study keeps no study from
// another UID, one of an unknown study keeps every one, for a bounded time
// since its header may never be read, and one at a receiver that de-identifies
// is known by the UID its source told.
func TestWhichWaitingFilesKeepAPreparedStudysUID(t *testing.T) {
	own, err := prepared.UID(testDeidKeys.UID, "2.25.10")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		l    landed
		want tenant.MintedFiles
		// later is the answer once the bound has passed.
		later tenant.MintedFiles
	}{
		{"another study's", landed{study: fileStudy{asReceived: "2.25.20", remapped: remapped("2.25.20")}}, tenant.MintedNone, tenant.MintedNone},
		{"its own", landed{study: fileStudy{asReceived: "2.25.10"}}, tenant.MintedArriving, tenant.MintedArriving},
		{"its own, told", landed{told: Arrival{StudyUID: "2.25.10"}}, tenant.MintedArriving, tenant.MintedArriving},
		{"a study not known", landed{}, tenant.MintedUndecided, tenant.MintedNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _ := quietEnv(t, nil)
			c.l.receiver = "dimse"
			e.p.batch.later(c.l, time.Time{})
			if got := e.p.MintedFiles(own); got != c.want {
				t.Errorf("while it waits: %d, want %d", got, c.want)
			}
			if (c.want == tenant.MintedNone) != (c.want.Refusal() == nil) {
				t.Errorf("the refusal of %d is %v", c.want, c.want.Refusal())
			}
			e.clock.Advance(tenant.MaxReleasedWait)
			if got := e.p.MintedFiles(own); got != c.later {
				t.Errorf("after %v: %d, want %d", tenant.MaxReleasedWait, got, c.later)
			}
		})
	}
}

// TestAFileReleasedKeepsItsPreparedStudysUID guards a file released from
// quarantine into no reception, recorded as received and now to be
// de-identified: between the release and the check that puts it in a reception
// nothing but the released record names its study, and the study is still not
// given another UID. The file is then archived under the prepared labels.
func TestAFileReleasedKeepsItsPreparedStudysUID(t *testing.T) {
	var (
		e     *env
		study string
		bind  = make(chan error, 1)
	)
	e = newPreparedEnv(t, false, envOptions{hook: func(point string) {
		if point == "release.after-store" {
			bind <- e.bindOther(study, "2.25.10")
		}
	}})
	e.addDeidReceiver()
	e.acceptGivenLabels("deidb", true)
	s := e.prepareMinted("cohort-7", "visit-1", "2.25.10")
	study = s.ID
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	q := e.allHeld(1, tenant.QuarantineBadLabel, "study", tenant.FaultGivenLabelsNotAccepted)[0]
	out, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, Receiver: "deidb"}, e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.ReleaseReception != "" {
		t.Fatal("the release joined a reception; the check would prove nothing")
	}
	if err := <-bind; fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "released from quarantine") {
		t.Errorf("a bind before the released file is checked again: %v, want refused for a file released", err)
	}
	e.settle(2)
	e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID)
}
