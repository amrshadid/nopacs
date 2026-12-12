// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
)

// TestMayShowFaceReadsModalityAndBodyPart guards which images a masked
// key's pictures hold back as a possible face: MR and CT (alone or among
// several values) whose Body Part Examined names the head or neck, is
// absent, or is a word the defacing does not know; a rendering with no
// Modality, or OT or SC, of the head; never another modality, an MR or CT
// whose body part names another part, as the defacing turns those down
// too, or a rendering whose body part is absent or names another part.
func TestMayShowFaceReadsModalityAndBodyPart(t *testing.T) {
	for _, c := range []struct {
		modality, part string
		want           bool
	}{
		{"MR", "", true},
		{"CT", "HEAD", true},
		{"MR", "brain", true},
		{"CT", "NECK", true},
		{"MR", "KOPF", true},
		{"CT", "CHEST", false},
		{"MR", "KNEE", false},
		{`MR\CT`, "", true},
		{"OT", "HEAD", true},
		{"SC", "FACE", true},
		{"", "HEAD", true},
		{"OT", "", false},
		{"SC", "CHEST", false},
		{"US", "HEAD", false},
		{"", "", false},
	} {
		ds := dataset.NewDataset()
		if c.modality != "" {
			setText(t, ds, tagModality, dataelem.CS, c.modality)
		}
		if c.part != "" {
			setText(t, ds, tagBodyPart, dataelem.CS, c.part)
		}
		if got := MayShowFace(ds); got != c.want {
			t.Errorf("Modality %q, Body Part Examined %q: %v, want %v", c.modality, c.part, got, c.want)
		}
	}
	if MayShowFace(nil) {
		t.Error("a nil data set may show a face")
	}
}
