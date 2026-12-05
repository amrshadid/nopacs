// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestPixelWorkRiskAccepted guards what a reception records as an accepted
// pixel risk: only an image at risk of burned-in text that an accept rule
// let through as it is; not one at risk that a redact or detect rule
// filled, not one an accept rule matched while it was not at risk, and not
// a file without pixels (nil work).
func TestPixelWorkRiskAccepted(t *testing.T) {
	for _, c := range []struct {
		name string
		w    *PixelWork
		want bool
	}{
		{"no pixels", nil, false},
		{"at risk, accepted", &PixelWork{AtRisk: true, RiskCause: "modality", Action: pixelAccept}, true},
		{"at risk, redacted", &PixelWork{AtRisk: true, RiskCause: "modality", Action: pixelRedact}, false},
		{"at risk, detected", &PixelWork{AtRisk: true, RiskCause: "secondary_capture", Action: pixelDetect}, false},
		{"not at risk, accepted", &PixelWork{Action: pixelAccept}, false},
		{"not at risk, no rule", &PixelWork{}, false},
	} {
		if got := c.w.RiskAccepted(); got != c.want {
			t.Errorf("%s: RiskAccepted %v, want %v", c.name, got, c.want)
		}
	}
}

// TestScreenImageRisk guards the judgment of a masked key's pictures by
// Image Type: a screen save, a screen capture, a dose page or a report is at
// risk, whatever case or spacing it is written in, unless Burned In
// Annotation is NO; a reconstruction typed DERIVED\SECONDARY (an MPR, a
// MIP) is not; and an absent Burned In Annotation is told apart.
func TestScreenImageRisk(t *testing.T) {
	ds := func(imageType, bia string) *dataset.Dataset {
		d := dataset.NewDataset()
		if err := d.SetTextValue(tag.Tag(tagImageType), dataelem.CS, imageType); err != nil {
			t.Fatal(err)
		}
		if bia != "" {
			if err := d.SetTextValue(tag.Tag(tagBurnedInAnnotation), dataelem.CS, bia); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	for _, c := range []struct {
		imageType, bia, want string
	}{
		{`DERIVED\SECONDARY\SCREEN SAVE`, "", "SCREEN SAVE"},
		{`ORIGINAL\PRIMARY\screen capture `, "YES", "SCREEN CAPTURE"},
		{`DERIVED\SECONDARY\DOSE INFO`, "", "DOSE INFO"},
		{`DERIVED\SECONDARY\DOSE REPORT`, "", "DOSE REPORT"},
		{`DERIVED\SECONDARY\REPORT`, "", "REPORT"},
		{`DERIVED\SECONDARY\SCREEN SAVE`, "NO", ""},
		{`DERIVED\SECONDARY\MPR`, "", ""},
		{`DERIVED\SECONDARY\OTHER`, "", ""},
	} {
		got, risk := ScreenImageRisk(ds(c.imageType, c.bia))
		if got != c.want || risk != (c.want != "") {
			t.Errorf("%q, Burned In Annotation %q: %q %v, want %q", c.imageType, c.bia, got, risk, c.want)
		}
	}
	if !BurnedInAnnotationAbsent(ds("ORIGINAL", "")) || BurnedInAnnotationAbsent(ds("ORIGINAL", "NO")) {
		t.Error("an absent Burned In Annotation is not told from a present one")
	}
}
