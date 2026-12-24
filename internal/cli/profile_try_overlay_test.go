// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestATrialSaysWhichOverlaysItCleared guards the trial's pixel line: each
// embedded overlay the profile cleared is named by its group and bit, so a
// person sees why the pixels changed.
func TestATrialSaysWhichOverlaysItCleared(t *testing.T) {
	got := pixelsText(&v1.TrialPixels{Rows: 64, Columns: 64, Frames: 1, OverlaysCleared: []*v1.TrialOverlayCleared{
		{Group: "6000", Bit: 12}, {Group: "6002", Bit: 13}}})
	if !strings.Contains(got, "; overlays cleared 6000 at bit 12, 6002 at bit 13") {
		t.Errorf("the pixel line is %q, want the overlays cleared named", got)
	}
	if got := pixelsText(&v1.TrialPixels{Rows: 64, Columns: 64, Frames: 1}); strings.Contains(got, "overlays") {
		t.Errorf("the pixel line of a file with none cleared is %q, want no overlay part", got)
	}
}
