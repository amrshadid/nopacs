// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestTrialNamesWhyAPreparedStudysFileIsHeld guards a trial at a receiver of a
// file whose study was prepared: it answers what the reception does, held for
// its label with the fault as the cause, also where the receiver's routes
// would leave the file unrouted, since the labels are judged first. The study
// is found by the tenant's own key; none is needed of the caller.
func TestTrialNamesWhyAPreparedStudysFileIsHeld(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab1", dirStorage("main", "fast", "main"))(f.as(local)))
	storeVersion(t, f.env, "research", basicDocument())
	r := dimseReceiver("deid", "main", 11120)
	r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}}
	mustCall[*v1.CreateReceiverResponse](t, "add deid", createReceiver("lab1", r)(f.as(local)))
	mustCall[*v1.CreateRuleSetResponse](t, "rule set", call(f.as(local).routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: "lab1",
		Receiver: "deid", Activate: true, RuleSet: &v1.RuleSet{QuarantineUnmatched: true, ArchiveRules: []*v1.ArchiveRule{{Name: "lab-a",
			Storage: "main", When: `calling_ae == "LAB-A"`}}}}))
	try := func(calling string) *v1.TrialResult {
		t.Helper()
		return mustCall[*v1.TryProfileResponse](t, "try", call(f.as(f.lab1Operator).profiles.TryProfile, &v1.TryProfileRequest{
			Tenant: "lab1", Profile: storedVersion("research", 1), Files: []*v1.TrialFile{{Content: corpusFile(t, "ct5n-2062.dcm")}},
			Reception: &v1.TrialReception{Receiver: "deid", CallingAeTitle: calling}})).GetResults()[0]
	}
	if got := try("LAB-A"); got.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD {
		t.Fatalf("with nothing prepared the file is held: %s %s", got.GetReason(), got.GetCause())
	}
	key, err := f.registry.UIDKey(t.Context(), "lab1")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := prepared.UID(key, "1.3.6.1.4.1.5962.1.1.0.0.0.1194734704.16302.0.1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := f.pipelineOf("lab1").CreatePreparedStudy(t.Context(), tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: "cohort-7", Label: "visit-1", UID: uid, UIDGiven: true, Source: tenant.PreparedByAPI, Expires: now.Add(time.Hour), Now: now},
		master.AuditEntry{ID: "a-prepared", Time: now, Method: "test", Outcome: master.OutcomeDone}, nil); err != nil {
		t.Fatal(err)
	}
	for _, calling := range []string{"LAB-A", "OTHER"} {
		if got := try(calling); got.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_HELD || got.GetReason() != "bad_label" ||
			got.GetCause() != tenant.FaultGivenLabelsDeidentified {
			t.Errorf("sent by %s: %v %s %s, want held as bad_label for %s", calling, got.GetVerdict(), got.GetReason(), got.GetCause(),
				tenant.FaultGivenLabelsDeidentified)
		}
	}
}
