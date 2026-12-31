// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestJudgePreparedArrival guards what files of a prepared study become at a
// receiver: archived only where one record matches at a receiver that accepts
// given labels and does not de-identify; de-identifying is judged first, so
// no switch lets such files through.
func TestJudgePreparedArrival(t *testing.T) {
	one, two := make([]PreparedStudy, 1), make([]PreparedStudy, 2)
	for _, c := range []struct {
		found                 []PreparedStudy
		accepts, deidentifies bool
		reason                QuarantineReason
		wantFault             string
	}{
		{nil, false, true, "", ""},
		{one, true, false, "", ""},
		{one, false, false, QuarantineBadLabel, FaultGivenLabelsNotAccepted},
		{one, true, true, QuarantineBadLabel, FaultGivenLabelsDeidentified},
		{one, false, true, QuarantineBadLabel, FaultGivenLabelsDeidentified},
		{two, true, true, QuarantineBadLabel, FaultGivenLabelsDeidentified},
		{two, true, false, QuarantineLabelConflict, FaultTwoPreparedStudies},
		{two, false, false, QuarantineLabelConflict, FaultTwoPreparedStudies},
	} {
		got := JudgePreparedArrival(c.found, c.accepts, c.deidentifies)
		switch {
		case c.wantFault == "" && got != nil:
			t.Errorf("%d found, accepts %v, de-identifies %v: held for %s", len(c.found), c.accepts, c.deidentifies, got.Fault)
		case c.wantFault != "" && (got == nil || got.Reason != c.reason || got.Fault != c.wantFault || got.Label != "study"):
			t.Errorf("%d found, accepts %v, de-identifies %v: %+v, want %s for %s", len(c.found), c.accepts, c.deidentifies, got, c.reason, c.wantFault)
		}
	}
}

// TestPreparedIDsAreChecked guards the ids a reception may keep: each of its
// level, and a study's only with its patient's.
func TestPreparedIDsAreChecked(t *testing.T) {
	patient, study := NewPatientID(), NewStudyID()
	for _, ok := range []PreparedIDs{{}, {Patient: patient}, {Patient: patient, Study: study}} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []PreparedIDs{{Study: study}, {Patient: study}, {Patient: patient, Study: patient}, {Patient: "cohort-7"}} {
		if err := bad.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%+v: %v, want it refused as not valid", bad, err)
		}
	}
}
