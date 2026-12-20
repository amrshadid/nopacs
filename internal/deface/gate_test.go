// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"testing"
)

// TestGateLimits guards each limit of the gate by its number: a measure just
// within it is taken and one just past it is refused, for the reason it
// belongs to. The numbers are written out, so a limit that moves fails here.
func TestGateLimits(t *testing.T) {
	good := Measures{HeadOverlap: 0.95, FaceOverlap: 0.9, FaceVoxels: 2000, MaskInView: 1, VolumeScale: 0.75,
		Stretch: 1.1, Turn: 10, Margin: 0.02, Agreement: 1}
	judge := func(m Measures) *refusal {
		if r := judgeFit(m); r != nil {
			return r
		}
		return judgeMask(m)
	}
	if r := judge(good); r != nil {
		t.Fatalf("good measures are refused: %v", r)
	}
	for _, tc := range []struct {
		name         string
		set          func(m *Measures, v float64)
		within, past float64
		reason       Reason
	}{
		{"smallest scale", func(m *Measures, v float64) { m.VolumeScale = v }, 0.501, 0.499, ReasonFitTooPoor},
		{"largest scale", func(m *Measures, v float64) { m.VolumeScale = v }, 2.19, 2.21, ReasonFitTooPoor},
		{"stretch", func(m *Measures, v float64) { m.Stretch = v }, 1.349, 1.351, ReasonFitTooPoor},
		{"head overlap", func(m *Measures, v float64) { m.HeadOverlap = v }, 0.851, 0.849, ReasonFitTooPoor},
		{"turn", func(m *Measures, v float64) { m.Turn = v }, 49.9, 50.1, ReasonFitTooPoor},
		{"margin", func(m *Measures, v float64) { m.Margin = v }, 0.0061, 0.0059, ReasonFitTooPoor},
		{"agreement", func(m *Measures, v float64) { m.Agreement = v }, 4.0 / 6, 3.0 / 6, ReasonFitTooPoor},
		{"brain", func(m *Measures, v float64) { m.VoxelsInBrain = int64(v) }, 0, 1, ReasonMaskInBrain},
		{"mask in view", func(m *Measures, v float64) { m.MaskInView = v }, 0.301, 0.299, ReasonPartialHead},
		{"face overlap", func(m *Measures, v float64) { m.FaceOverlap = v }, 0.701, 0.699, ReasonMaskOutsideHead},
		{"face voxels", func(m *Measures, v float64) { m.FaceOverlap, m.FaceVoxels = 0.1, int(v) }, 499, 500, ReasonMaskOutsideHead},
	} {
		within, past := good, good
		tc.set(&within, tc.within)
		tc.set(&past, tc.past)
		if r := judge(within); r != nil {
			t.Errorf("%s: %g is refused: %v", tc.name, tc.within, r)
		}
		if r := judge(past); r == nil || r.reason != tc.reason {
			t.Errorf("%s: %g is %v; want %s", tc.name, tc.past, r, tc.reason)
		}
	}
	alone := good
	alone.Margin = math.Inf(1)
	if r := judge(alone); r != nil {
		t.Errorf("a head that fits no other way of lying is refused: %v", r)
	}
}

// TestTurnIsMeasuredInDegrees guards the measure the limit on turning judges.
func TestTurnIsMeasuredInDegrees(t *testing.T) {
	for want, rotate := range map[float64][3]float64{0: {}, 30: {30, 0, 0}, 45: {0, 0, -45}, 180: {0, 0, 180}} {
		m := placement{rotate: rotate, scale: [3]float64{0.8, 0.8, 0.8}}.affine()
		if got := m.turn(); math.Abs(got-want) > 1e-5 {
			t.Errorf("a turn of %v degrees measures %.6f; want %g", rotate, got, want)
		}
	}
}

// TestFitsFarApartDoNotAgree guards the distance within which two fits are
// the same one: were it wide, every head's starts would agree.
func TestFitsFarApartDoNotAgree(t *testing.T) {
	shifted := func(x float64) Affine { return Affine{{1, 0, 0, x}, {0, 1, 0, 0}, {0, 0, 1, 0}} }
	fits := []Affine{shifted(0), shifted(11.9), shifted(12.1), shifted(40)}
	if got := agreement(fits, shifted(0), [3]float64{}); got != 0.5 {
		t.Errorf("fits 0, 11.9, 12.1 and 40 mm away: %g of them agree; want the first two", got)
	}
}
