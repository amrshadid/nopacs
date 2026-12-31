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
	try("a receiver that de-identifies", file, true, true, preparedNaming, tenant.QuarantineBadLabel, tenant.FaultGivenLabelsDeidentified)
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
