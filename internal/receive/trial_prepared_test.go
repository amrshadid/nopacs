// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"slices"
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
// accepts given labels against what the reception does with the same file: one
// of the person the patient's files are of passes, whether its record says so or
// the naming rule named the patient; one of another person, one under a patient
// first archived as received and a first file that names no patient are held as
// another's, one that would be archived as received beside de-identified files
// for that, and one whose given label names its patient for the label. Each
// answer is then the reception's own, of the same file sent.
func TestATrialJudgesGivenLabelsByIdentity(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	look := &TrialPrepared{Store: e.store, UIDKey: func(context.Context) ([]byte, error) {
		return append([]byte(nil), testDeidKeys.UID...), nil
	}, Hasher: func(context.Context) (naming.Hasher, error) { return e.p.cfg.Hasher, nil }}
	own := testDeidKeys
	own.UID, own.Hash = bytes.Repeat([]byte{7}, len(testDeidKeys.UID)), bytes.Repeat([]byte{8}, len(testDeidKeys.Hash))
	v, err := profile.New(testProfile.Name, testProfile.Version, basicProfile(), profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), own, engine.Options{Method: testProfile.String()})
	if err != nil {
		t.Fatal(err)
	}
	settled := 0
	send := func(b []byte) {
		t.Helper()
		e.sendBytes(b, Received)
		settled++
		e.settle(settled)
	}
	file := func(study, patientID string) []byte {
		return identifiedAs(t, study, study+"1", study+"2", patientID, "")
	}
	e.prepare("cohort-7", "visit-1", "2.25.10")
	send(file("2.25.10", "PID-1"))
	send(file("2.25.60", "PID-3"))
	l, err := e.store.CatalogLabels(e.ctx, remapped("2.25.60"), nil)
	if err != nil || l.Study == nil {
		t.Fatalf("the rule's study: %+v, %v", l, err)
	}
	made := l.Study.PatientLabel
	e.receiveAs(false)
	e.prepare("cohort-9", "visit-1", "2.25.70")
	send(withUIDs(t, "2.25.70", "2.25.71", "2.25.711", "20250101"))
	e.receiveAs(true)
	for study, labels := range map[string][2]string{"2.25.20": {"cohort-7", "visit-2"}, "2.25.21": {"cohort-7", "visit-3"}, "2.25.22": {"cohort-7", "visit-4"},
		"2.25.30": {"v-88775566", "visit-1"}, "2.25.40": {made, "visit-2"}, "2.25.41": {made, "visit-3"}, "2.25.42": {"cohort-9", "visit-2"},
		"2.25.43": {"cohort-10", "visit-1"}} {
		e.prepare(labels[0], labels[1], study)
	}
	look.Now = e.clock.Now()
	for _, c := range []struct {
		what         string
		file         []byte
		study        string
		asReceived   bool
		reason       tenant.QuarantineReason
		detail, word string
	}{
		{"the same person", file("2.25.20", "PID-1"), "2.25.20", false, "", "", ""},
		{"another person", file("2.25.21", "PID-2"), "2.25.21", false, tenant.QuarantineDeidFailed, "cause", patientMismatch},
		{"a label that names the patient", file("2.25.30", "88775566"), "2.25.30", false, tenant.QuarantineResidualValue, "path", "patient"},
		{"the person the rule named", file("2.25.40", "PID-3"), "2.25.40", false, "", "", ""},
		{"another than the rule named", file("2.25.41", "PID-4"), "2.25.41", false, tenant.QuarantineDeidFailed, "cause", patientMismatch},
		{"a patient first archived as received", file("2.25.42", "4MR1"), "2.25.42", false, tenant.QuarantineDeidFailed, "cause", patientMismatch},
		{"a first file that names no patient", withoutPatientID(t, file("2.25.43", "PID-5")), "2.25.43", false, tenant.QuarantineDeidFailed, "cause", patientMismatch},
		{"as received beside de-identified files", withUIDs(t, "2.25.22", "2.25.221", "2.25.222", "20250101"), "2.25.22", true,
			tenant.QuarantineLabelConflict, "fault", tenant.FaultPatientDeidentified},
	} {
		rcv := tenant.Receiver{Name: "dimse", MaxFileBytes: 1 << 30, AcceptGivenLabels: true, Profile: testProfile}
		if c.asReceived {
			rcv.Profile, rcv.Naming = tenant.ProfileRef{}, preparedNaming
			e.receiveAs(false)
		}
		tr, err := TryFile(t.Context(), en, c.file, engine.Reception{},
			TrialOptions{Keys: own, HeaderLimit: header.MaxHeader, Receiver: &rcv, Prepared: look,
				Check: func(int64) Checker { return &recordingCheck{} }})
		switch {
		case err != nil:
			t.Errorf("%s: %v", c.what, err)
		case c.reason == "" && tr.Hold != nil, c.reason != "" && (tr.Hold == nil || tr.Hold.Reason != c.reason || tr.Hold.Details[c.detail] != c.word):
			t.Errorf("%s: %+v, want %q for %s", c.what, tr.Hold, c.reason, c.word)
		}
		before := len(e.held())
		send(c.file)
		held := e.held()
		if len(held)-before != map[bool]int{true: 0, false: 1}[c.reason == ""] {
			t.Errorf("%s: the reception held %d files, want what the trial said", c.what, len(held)-before)
			continue
		}
		if c.reason != "" && !slices.ContainsFunc(held, func(q tenant.QuarantinedFile) bool {
			return q.Reason == c.reason && q.Details[c.detail] == c.word && (q.StudyUID == c.study || q.StudyUID == remapped(c.study))
		}) {
			t.Errorf("%s: the reception held %+v, want %q for %s", c.what, held, c.reason, c.word)
		}
	}
}
