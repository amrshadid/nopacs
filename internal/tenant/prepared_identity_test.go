// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"errors"
	"strings"
	"testing"
)

// TestJudgePatientIdentity guards who a prepared patient's files may be of:
// the identity its record has, or, given by the commit that makes the patient
// alone, its first. A patient with no record, or one archived before with no
// identity, takes none.
func TestJudgePatientIdentity(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, c := range []struct {
		what        string
		kept        string
		found, made bool
		takes, ok   bool
	}{
		{"the first commit", "", true, true, true, true},
		{"the same person", a, true, false, false, true},
		{"the same person, the patient made again", a, true, true, false, true},
		{"another person", b, true, false, false, false},
		{"another person, the patient made again", b, true, true, false, false},
		{"a patient archived with no identity", "", true, false, false, false},
		{"no record", "", false, true, false, false},
	} {
		takes, err := JudgePatientIdentity(a, c.kept, c.found, c.made)
		if takes != c.takes || (err == nil) != c.ok || err != nil && !errors.Is(err, ErrPatientIdentity) {
			t.Errorf("%s: takes %v, %v; want %v and allowed %v", c.what, takes, err, c.takes, c.ok)
		}
	}
}

// TestDeidentifyingTurnsGivenLabelsOff guards the switch of a receiver changed
// to de-identify: accepting given labels was decided for files kept as
// received, so it is off afterwards unless the same change names it.
func TestDeidentifyingTurnsGivenLabelsOff(t *testing.T) {
	stored := Receiver{Name: "ct", Type: ReceiverJob, Storage: "main", QuietPeriod: MinQuietPeriod, MaxOpenTime: MinMaxOpenTime,
		MaxFileBytes: MinMaxFileBytes, AcceptGivenLabels: true}
	change := Receiver{Profile: ProfileRef{Name: "research", Version: 1}, AcceptGivenLabels: true}
	for _, c := range []struct {
		fields []ReceiverField
		want   bool
	}{
		{[]ReceiverField{FieldDeidentification}, false},
		{[]ReceiverField{FieldDeidentification, FieldAcceptGivenLabels}, true},
		{[]ReceiverField{FieldAcceptGivenLabels}, true},
	} {
		got, err := ApplyReceiver(stored, change, c.fields)
		if err != nil || got.AcceptGivenLabels != c.want {
			t.Errorf("a change of %v: accepts given labels %v (%v), want %v", c.fields, got.AcceptGivenLabels, err, c.want)
		}
	}
	on := stored
	on.Profile = change.Profile
	next := change
	next.Profile.Version = 2
	if got, err := ApplyReceiver(on, next, []ReceiverField{FieldDeidentification}); err != nil || !got.AcceptGivenLabels {
		t.Errorf("another profile at a receiver that de-identified: %v (%v), want the switch kept", got.AcceptGivenLabels, err)
	}
}
