// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestATrialAnswersThePreparedStudysHold guards a trial at a receiver against
// what the reception does with a file of a prepared study: it answers the same
// hold, for a receiver that de-identifies, for one that does not accept given
// labels and for a rule's label kept for another study; it passes the file
// where the reception archives it, though the rule could not name it, and
// where the catalog has the study; and with nothing prepared the tenant's UID
// key is not asked for. Its own keys are not the tenant's, so the study is
// found only by the tenant's.
func TestATrialAnswersThePreparedStudysHold(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	keyReads := 0
	look := &TrialPrepared{Store: e.store, Now: e.clock.Now(), UIDKey: func(context.Context) ([]byte, error) {
		keyReads++
		return append([]byte(nil), testDeidKeys.UID...), nil
	}}
	own := testDeidKeys
	own.UID = bytes.Repeat([]byte{7}, len(testDeidKeys.UID))
	v, err := profile.New(testProfile.Name, testProfile.Version, basicProfile(), profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), own, engine.Options{Method: testProfile.String()})
	if err != nil {
		t.Fatal(err)
	}
	file := withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101")
	try := func(what string, b []byte, accepts, deidentifies bool, spec *naming.Spec, reason tenant.QuarantineReason, faultWord string) {
		t.Helper()
		rcv := tenant.Receiver{Name: "dimse", MaxFileBytes: 1 << 30, AcceptGivenLabels: accepts, Naming: spec}
		if deidentifies {
			rcv.Profile = testProfile
		}
		tr, err := TryFile(t.Context(), en, b, engine.Reception{}, TrialOptions{Keys: own, HeaderLimit: header.MaxHeader, Receiver: &rcv, Prepared: look,
			Check: func(int64) Checker { return &recordingCheck{} }})
		switch {
		case err != nil:
			t.Errorf("%s: %v", what, err)
		case reason == "" && tr.Hold != nil && tr.Hold.Reason != tenant.QuarantineResidualValue:
			t.Errorf("%s: held as %+v, want it passed", what, tr.Hold)
		case reason != "" && (tr.Hold == nil || tr.Hold.Reason != reason || tr.Hold.Details["fault"] != faultWord):
			t.Errorf("%s: %+v, want %s for %s", what, tr.Hold, reason, faultWord)
		}
	}
	try("nothing prepared", file, false, true, preparedNaming, "", "")
	if keyReads != 0 {
		t.Errorf("the UID key was read %d times with nothing prepared", keyReads)
	}
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("Pat-4MR1", "Stu-20250202", "2.25.20")
	try("a receiver that de-identifies and does not accept", file, false, true, nil, tenant.QuarantineBadLabel, tenant.FaultGivenLabelsNotAccepted)
	try("a receiver that de-identifies and accepts", file, true, true, nil, "", "")
	try("a receiver that does not accept", file, false, false, preparedNaming, tenant.QuarantineBadLabel, tenant.FaultGivenLabelsNotAccepted)
	try("a receiver that accepts, of a file the rule cannot name", withoutPatientID(t, file), true, false, preparedNaming, "", "")
	try("a study label kept for another", withUIDs(t, "2.25.30", "2.25.31", "2.25.311", "20250202"), true, false, preparedNaming,
		tenant.QuarantineLabelConflict, tenant.FaultHeldByPrepared)
	try("a patient label in another case", withUIDs(t, "2.25.30", "2.25.31", "2.25.311", "20250303"), true, false,
		&naming.Spec{Patient: "pat-{PatientID}", Study: "Stu-{StudyDate}", Series: "ser-{SeriesInstanceUID}"},
		tenant.QuarantineLabelConflict, tenant.FaultCaseCollision)
	e.sendBytes(file, Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", "2.25.10", "", "")
	try("a study archived since", file, false, false, preparedNaming, "", "")
}

// TestATrialJudgesGivenLabelsByIdentity guards a trial at a receiver that
// de-identifies and accepts given labels: a file of the person the prepared
// patient's files are of passes, one of another person is held as the
// reception holds it, and so is one whose given label names its patient.
func TestATrialJudgesGivenLabelsByIdentity(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	look := &TrialPrepared{Store: e.store, Now: e.clock.Now(), UIDKey: func(context.Context) ([]byte, error) {
		return append([]byte(nil), testDeidKeys.UID...), nil
	}}
	own := testDeidKeys
	own.UID = bytes.Repeat([]byte{7}, len(testDeidKeys.UID))
	v, err := profile.New(testProfile.Name, testProfile.Version, basicProfile(), profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), own, engine.Options{Method: testProfile.String()})
	if err != nil {
		t.Fatal(err)
	}
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("cohort-7", "visit-2", "2.25.20")
	e.prepare("v-88775566", "visit-1", "2.25.30")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	for _, c := range []struct {
		what, study, patientID string
		reason                 tenant.QuarantineReason
		detail, word           string
	}{
		{"the same person", "2.25.20", "PID-1", "", "", ""},
		{"another person", "2.25.20", "PID-2", tenant.QuarantineDeidFailed, "cause", patientMismatch},
		{"a label that names the patient", "2.25.30", "88775566", tenant.QuarantineResidualValue, "path", "patient"},
	} {
		rcv := tenant.Receiver{Name: "dimse", MaxFileBytes: 1 << 30, AcceptGivenLabels: true, Profile: testProfile}
		tr, err := TryFile(t.Context(), en, identifiedAs(t, c.study, c.study+"1", c.study+"2", c.patientID, ""), engine.Reception{},
			TrialOptions{Keys: own, HeaderLimit: header.MaxHeader, Receiver: &rcv, Prepared: look,
				Check: func(int64) Checker { return &recordingCheck{} }})
		switch {
		case err != nil:
			t.Errorf("%s: %v", c.what, err)
		case c.reason == "" && tr.Hold != nil, c.reason != "" && (tr.Hold == nil || tr.Hold.Reason != c.reason || tr.Hold.Details[c.detail] != c.word):
			t.Errorf("%s: %+v, want %q for %s", c.what, tr.Hold, c.reason, c.word)
		}
	}
}
