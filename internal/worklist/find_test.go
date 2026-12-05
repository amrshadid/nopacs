// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
)

// nameDataset returns a data set holding only a Patient's Name.
func nameDataset(t *testing.T, name string) *dataset.Dataset {
	t.Helper()
	ds := dataset.NewDataset()
	if err := ds.Add(dataelem.NewDataElement(tagPatientName, dataelem.PN, name)); err != nil {
		t.Fatal(err)
	}
	return ds
}

// TestSpaceInANameMatchesASpaceOrACaret guards the reading of a space in an
// asked person's name: it stands for a space or the component separator "^"
// of the stored name, with the case ignored and wildcards kept, and for
// nothing else (a "?" would also have matched "SMITHXJOHN"), and a name
// asked with too many spaces is refused.
func TestSpaceInANameMatchesASpaceOrACaret(t *testing.T) {
	cases := []struct {
		asked, stored string
		want          bool
	}{
		{"john smith", "JOHN^SMITH", true},
		{"john smith", "JOHN SMITH", true},
		{"john smith", "JOHNXSMITH", false},
		{"john smith", "JOHN.SMITH", false},
		{"john smith", "JOHN^^SMITH", false},
		{"john smith", "JOHNSMITH", false},
		{"smith john*", "SMITH^JOHN^Q", true},
		{"smith john*", "SMITHXJOHN^Q", false},
		{"a b c", "A^B C", true},
		{"a b c", "A B^C", true},
		{"a b c", "A^B^C", true},
		{"a b c", "A^BXC", false},
		{`john smith\mary jones`, "MARY^JONES", true},
		{`john smith\mary jones`, "MARYXJONES", false},
	}
	for _, c := range cases {
		q := dataset.NewDataset()
		if err := copyKeys(q, nameDataset(t, c.asked), 0, matchedTop); err != nil {
			t.Fatalf("%q: %v", c.asked, err)
		}
		id, err := matching.Compile(q, matching.Options{})
		if err != nil {
			t.Fatalf("%q: %v", c.asked, err)
		}
		if got := id.MatchDataset(nameDataset(t, c.stored)); got != c.want {
			t.Errorf("asked %q against stored %q: matched %v, want %v", c.asked, c.stored, got, c.want)
		}
	}
	if _, err := nameVariants(strings.Repeat("a ", maxNameSpaces+1)); err == nil {
		t.Error("a name of more spaces than the bound was not refused")
	}
}
