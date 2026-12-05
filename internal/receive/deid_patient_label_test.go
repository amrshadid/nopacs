// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// TestPatientLabelTakesOnlyAPatientIDTheProfileGaveUp guards which Patient
// ID the label takes the place of: one left empty, removed, or replaced by a
// dummy the engine wrote; never a value a rule chose (a lookup's code); and a
// label longer than LO holds (PS3.5 6.2) in its short form of 64 characters.
func TestPatientLabelTakesOnlyAPatientIDTheProfileGaveUp(t *testing.T) {
	const lbl = "pat-tsf7ij4iejwvlbvq"
	long := strings.Repeat("p", maxLO+1)
	cases := []struct {
		name, label string
		value       *string
		dummies     []string
		want        string
	}{
		{"emptied", lbl, ptr(""), nil, lbl},
		{"removed", lbl, nil, nil, lbl},
		{"a dummy", lbl, ptr("DUMMY "), []string{"DUMMY"}, lbl},
		{"a lookup's code", lbl, ptr("COHORT_017"), []string{"DUMMY"}, "COHORT_017"},
		{"a label longer than LO holds", long, ptr(""), nil, PatientIDOfLabel(long)},
	}
	for _, c := range cases {
		ds := dataset.NewDataset()
		if c.value != nil {
			if err := ds.Add(dataelem.NewDataElement(tag.Tag(patientIDTag), dataelem.LO, []byte(*c.value))); err != nil {
				t.Fatal(err)
			}
		}
		labelPatientID(ds, c.dummies, c.label)
		got := ""
		if elem, ok := ds.Get(tag.Tag(patientIDTag)); ok {
			b, _ := elem.Bytes()
			got = strings.TrimRight(string(b), " ")
		}
		if got != c.want {
			t.Errorf("%s: Patient ID %q, want %q", c.name, got, c.want)
		}
	}
}

// TestPatientIDOfALongLabelIsShortUniqueAndStable guards the short form of a
// patient label longer than LO holds (PS3.5 6.2): a label that fits is
// written as it is; one past it gives exactly 64 characters, the same each
// time, beginning with the label's first characters and ending with the
// first 16 hexadecimal digits of the whole label's SHA-256; and two long
// labels that differ only past the cut give two values.
func TestPatientIDOfALongLabelIsShortUniqueAndStable(t *testing.T) {
	fits := strings.Repeat("a", maxLO)
	if got := PatientIDOfLabel(fits); got != fits {
		t.Errorf("a label of 64 characters is written as %q", got)
	}
	if got := PatientIDOfLabel(""); got != "" {
		t.Errorf("an empty label gives %q", got)
	}
	a := strings.Repeat("p", 100) + "-a"
	b := strings.Repeat("p", 100) + "-b"
	ga, gb := PatientIDOfLabel(a), PatientIDOfLabel(b)
	if len(ga) != maxLO || len(gb) != maxLO {
		t.Fatalf("short forms of %d and %d characters, want %d", len(ga), len(gb), maxLO)
	}
	if ga == gb {
		t.Fatalf("two labels that differ past the cut give one Patient ID %q", ga)
	}
	if again := PatientIDOfLabel(a); again != ga {
		t.Fatalf("the short form changed: %q then %q", ga, again)
	}
	sum := sha256.Sum256([]byte(a))
	if want := a[:47] + "-" + hex.EncodeToString(sum[:8]); ga != want {
		t.Fatalf("the short form is %q, want %q", ga, want)
	}
}

// ptr returns a pointer to s.
func ptr(s string) *string { return &s }

// TestDeidentifiedFileNamesItsPatientLabelAndComesBackIn guards the Patient
// ID of a file de-identified by the basic profile, which empties it (PS3.15
// E.1.1, action Z): the archived file holds the study's patient label
// instead, the value the archive answers a query with, never the Patient ID
// received; and that archived file, sent in again as another archive would
// receive it from a retrieve, is placed by the default naming rule (which
// reads Patient ID) and archived, not held as a bad label.
func TestDeidentifiedFileNamesItsPatientLabelAndComesBackIn(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{}})
	mr := corpus(t, "MR_small.dcm")
	h, err := header.Read(bytes.NewReader(mr), int64(len(mr)))
	if err != nil {
		t.Fatal(err)
	}
	received, _ := h.Lookup(patientIDTag)
	if received == "" {
		t.Fatal("the corpus file holds no Patient ID")
	}
	e.sendBytes(mr, Received)
	r := e.settle(1)[0]
	if !done(r) || r.Counts.FilesArchived != 1 {
		t.Fatalf("reception %s, counts %+v", r.State, r.Counts)
	}
	_, _, inst := fileUIDs(t, mr)
	obj, ok := archivedObjects(t, e, r)[remapped(inst)]
	if !ok {
		t.Fatal("the file is not archived under its remapped UID")
	}
	ah, err := header.Read(bytes.NewReader(obj), int64(len(obj)))
	if err != nil {
		t.Fatal(err)
	}
	got, present := ah.Lookup(patientIDTag)
	if !present || got != r.PatientLabel {
		t.Fatalf("the archived file's Patient ID is %q (present %v), want the patient label %q", got, present, r.PatientLabel)
	}
	if got == received || bytes.Contains(obj, []byte(received)) {
		t.Fatal("the archived file holds the Patient ID received")
	}
	e.clock.Advance(time.Minute)
	e.sendBytes(obj, Received)
	rs := e.settle(2)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("the archived file sent in again is held as %s %v", held[0].Reason, held[0].Details)
	}
	for _, x := range rs {
		if !done(x) || x.Counts.FilesArchived != 1 {
			t.Errorf("reception %s, counts %+v, want done with its file archived", x.State, x.Counts)
		}
	}
}
