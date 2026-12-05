// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"testing"
)

// TestPatientGivenByTheCaller guards Reception.Patient: a file without a
// Patient ID whose caller names its patient has its dates shifted by that
// patient's shift (ShiftDays over the patient given), exactly as a file
// whose Patient ID is that patient; the patient is written nowhere; and a
// Reception without one, as a reception passes, still refuses the file
// no_patient (TestDatesShiftPerPatient).
func TestPatientGivenByTheCaller(t *testing.T) {
	en := newTestEngine(t, testKeys, Options{}, rule("dates", vrSel("DA"), aShift))
	noID := build(t, el{tStudyDate, "DA", "20200610"})
	rec, err := en.Apply(context.Background(), noID, Reception{Patient: "pat-01"})
	if err != nil {
		t.Fatalf("a file whose caller names its patient: %v", err)
	}
	want, err := shiftDA("20200610", ShiftDays(testKeys.Date, "pat-01", en.dec.DateShiftDays()))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustText(t, noID, tStudyDate); got != want {
		t.Errorf("the date was shifted to %s, want %s", got, want)
	}
	withID := build(t, el{tPatientID, "LO", "pat-01"}, el{tStudyDate, "DA", "20200610"})
	apply(t, en, withID)
	if got := mustText(t, withID, tStudyDate); got != want {
		t.Errorf("the patient given and the same Patient ID shift differently: %s and %s", want, got)
	}
	if _, ok := text(noID, tPatientID); ok {
		t.Error("the patient given was written into the file as its Patient ID")
	}
	for _, s := range allText(noID) {
		if s == "pat-01" {
			t.Error("the patient given was written into the file")
		}
	}
	for _, n := range rec.Needles {
		if n.Value == "pat-01" {
			t.Error("the patient given became a needle")
		}
	}
}
