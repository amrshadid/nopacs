// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"testing"
)

// TestHashedPatient guards the forward lookup of a patient's label: for a
// rule whose patient template is literal text and keyed hashes of one
// attribute, HashedPatient gives exactly the label Labels gives a file with
// that value; a rule whose patient reads another attribute, a pattern's
// part or a plain value answers false; an empty value is refused as Labels
// refuses it.
func TestHashedPatient(t *testing.T) {
	h := testHasher(t)
	a := studyAttrs(t)
	pid := kw(t, "PatientID")
	for _, c := range []struct {
		patient string
		ok      bool
	}{
		{"pat-{#PatientID}", true},
		{"p{#(0010,0020)}-x", true},
		{"{#PatientID}{#PatientID}", true},
		{"pat-{PatientID}", false},
		{"pat-{#PatientName}", false},
		{"pat-{#PatientID}-{StudyDate}", false},
	} {
		r, err := Parse(Spec{Patient: c.patient, Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"})
		if err != nil {
			t.Fatalf("%s: %v", c.patient, err)
		}
		got, ok, err := r.HashedPatient(pid, a[pid], PatientIdentity{}, h)
		if err != nil || ok != c.ok {
			t.Errorf("%s: ok %v, %v; want ok %v", c.patient, ok, err, c.ok)
			continue
		}
		if !ok {
			continue
		}
		want, err := r.Labels(a, h)
		if err != nil {
			t.Fatal(err)
		}
		if got != want.Patient {
			t.Errorf("%s: HashedPatient %q, Labels %q", c.patient, got, want.Patient)
		}
	}
	if _, ok, err := Default().HashedPatient(pid, "", PatientIdentity{}, h); !ok || err == nil {
		t.Errorf("an empty value: ok %v, %v; want refused", ok, err)
	}
}
