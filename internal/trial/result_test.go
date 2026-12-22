// SPDX-License-Identifier: Apache-2.0

package trial

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive"
)

// TestTheOverlaysClearedAreAnswered guards a trial's answer of an image
// whose embedded overlays were cleared: each group is answered with its
// bit, the group as four hexadecimal digits, so a person sees which
// overlay went without reading it from a clean of Pixel Data; an image
// with none answers none.
func TestTheOverlaysClearedAreAnswered(t *testing.T) {
	budget := AnswerBudget
	r := Result(receive.Trial{Pixels: &engine.PixelWork{OverlayBits: []int{12}, OverlaysCleared: []engine.OverlayCleared{
		{Group: 0x6000, Bit: 12}, {Group: 0x6002, Bit: 12}}}}, &budget)
	got := r.GetPixels().GetOverlaysCleared()
	if len(got) != 2 || got[0].GetGroup() != "6000" || got[0].GetBit() != 12 || got[1].GetGroup() != "6002" || got[1].GetBit() != 12 {
		t.Fatalf("overlays cleared %v, want groups 6000 and 6002 at bit 12", got)
	}
	if r := Result(receive.Trial{Pixels: &engine.PixelWork{}}, &budget); len(r.GetPixels().GetOverlaysCleared()) != 0 {
		t.Errorf("an image with no overlay cleared answers %v", r.GetPixels().GetOverlaysCleared())
	}
}
