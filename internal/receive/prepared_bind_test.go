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
