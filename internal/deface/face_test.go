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
// absent, is a word the defacing does not know, or names a part scanned with
// the head in view, as the cervical spine; a rendering with no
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
		{"CT", "CSPINE", true},
		{"MR", "SPINE", true},
		{"CT", "WHOLEBODY", true},
		{"SC", "CSPINE", false},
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

// TestIsLocalizerReadsImageType guards which images are judged apart from
// their series' slices: any value of Image Type that is LOCALIZER, whatever
// its place or case, and no value that only holds the word; an image without
// an Image Type is a slice.
func TestIsLocalizerReadsImageType(t *testing.T) {
	for value, want := range map[string]bool{
		`ORIGINAL\PRIMARY\LOCALIZER`:         true,
		`ORIGINAL\PRIMARY\LOCALIZER\CT_SOM5`: true,
		`DERIVED\SECONDARY\M\LOCALIZER `:     true,
		`ORIGINAL\PRIMARY\localizer`:         true,
		`ORIGINAL\PRIMARY\AXIAL`:             false,
		`ORIGINAL\PRIMARY\NOLOCALIZER`:       false,
		"":                                   false,
	} {
		ds := dataset.NewDataset()
		if value != "" {
			setText(t, ds, tagImageType, dataelem.CS, value)
		}
		if got := IsLocalizer(ds); got != want {
			t.Errorf("Image Type %q: %v, want %v", value, got, want)
		}
	}
	if IsLocalizer(nil) {
		t.Error("a nil data set is a localizer")
	}
}
