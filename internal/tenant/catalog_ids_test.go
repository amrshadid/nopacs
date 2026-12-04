// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestNewIDsAreRandomAndOfTheirLevel guards the form of a new id: its kind's
// prefix and 16 characters of lowercase base32, valid for its level and no
// other, and never the same twice in many draws, so an id is a random value
// and never one derived from a label, a UID or a header.
func TestNewIDsAreRandomAndOfTheirLevel(t *testing.T) {
	for _, c := range []struct {
		level, prefix string
		make          func() string
	}{{"patient", PatientIDPrefix, NewPatientID}, {"study", StudyIDPrefix, NewStudyID}, {"series", SeriesIDPrefix, NewSeriesID}} {
		seen := map[string]bool{}
		for range 10000 {
			id := c.make()
			if len(id) != MaxCatalogIDLength || !strings.HasPrefix(id, c.prefix) || strings.Trim(id[4:], "abcdefghijklmnopqrstuvwxyz234567") != "" {
				t.Fatalf("a new %s id is %q", c.level, id)
			}
			if level, ok := CatalogIDLevel(id); !ok || level != c.level || ValidateCatalogID(c.level, id) != nil {
				t.Fatalf("the new id %q is not a %s's", id, c.level)
			}
			for _, other := range []string{"patient", "study", "series"} {
				if other != c.level && ValidateCatalogID(other, id) == nil {
					t.Fatalf("the %s id %q passes as a %s's", c.level, id, other)
				}
			}
			if seen[id] {
				t.Fatalf("the id %q was drawn twice", id)
			}
			seen[id] = true
		}
	}
}

// TestIDsRefuseWhatIsNotOne guards the texts that are not ids, each Invalid:
// empty, a label, a short or long tail, a letter outside the encoding (an
// upper case, 0, 1, 8 or 9) and an unknown prefix.
func TestIDsRefuseWhatIsNotOne(t *testing.T) {
	for _, s := range []string{"", "pat-01", "pat_abc", "pat_abcdefghijklmnopq", "pat_ABCDEFGHIJKLMNOP", "pat_abcdefghijklmno0",
		"pat_abcdefghijklmno1", "pat_abcdefghijklmno8", "pat_abcdefghijklmno9", "xyz_abcdefghijklmnop", "pat-abcdefghijklmnop"} {
		if err := ValidateCatalogID("", s); fault.KindOf(err) != fault.Invalid {
			t.Errorf("ValidateCatalogID(%q) = %v, want Invalid", s, err)
		}
	}
}

// TestIDsOfACommit guards CatalogIDs: zero, or one of each level; Fill gives
// each empty level a new id and keeps the others; and a request naming a row
// by an id and by labels at once is refused.
func TestIDsOfACommit(t *testing.T) {
	if err := (CatalogIDs{}).Validate(); err != nil {
		t.Errorf("no ids: %v", err)
	}
	if err := (CatalogIDs{Patient: NewPatientID()}).Validate(); err == nil {
		t.Error("a patient's id alone passes")
	}
	full := CatalogIDs{Patient: NewPatientID(), Study: NewStudyID(), Series: NewSeriesID()}
	if err := full.Validate(); err != nil {
		t.Errorf("a full set: %v", err)
	}
	if err := (CatalogIDs{Patient: full.Study, Study: full.Patient, Series: full.Series}).Validate(); err == nil {
		t.Error("ids at the wrong levels pass")
	}
	part := CatalogIDs{Patient: full.Patient}.Fill()
	if part.Patient != full.Patient || part.Validate() != nil {
		t.Errorf("Fill gave %+v", part)
	}
	if err := ValidateIDOrPath(full.Series, label.Path{Patient: "pat-01"}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an id with labels: %v", err)
	}
	if ValidateIDOrPath(full.Series, label.Path{}) != nil || ValidateIDOrPath("", label.Path{Patient: "pat-01"}) != nil {
		t.Error("an id alone, or labels alone, are refused")
	}
}
