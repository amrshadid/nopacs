// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
)

// drawing is a made-up head for the judge of the result: the embedded
// template's own, with the tip of the nose, the jaw and the neck it does not
// hold, the ears where asked for, and what may lie on or around a head.
type drawing struct {
	modality string
	spacing  float64
	// lo and hi are the field of view, in the patient's millimeters.
	lo, hi [3]float64
	tilt   float64
	// scale is the head's size against the template's, drawnHead's for 0.
	scale float64
	// ears is how far from the middle the ears reach; 0 for none.
	ears float64
	// setBack draws the chin so far back that it lies behind the mask, which
	// stands in air there.
	setBack bool
	// mouth opens the mouth, as far back as the mask reaches and farther.
	mouth bool
	// fold draws what lies in front of the field of view at the image's back.
	fold bool
	// more is what else is there at a point of the template's coordinates, as
	// a share of full tissue; 0 for nothing.
	more func(q [3]float64) float64
}

// drawnHead is how the drawn head lies.
var drawnHead = placement{rotate: [3]float64{4, -3, 6}, scale: [3]float64{0.9, 0.9, 0.9}}

var (
	drawnNose = ellipsoid{[3]float64{0, -92, -42}, [3]float64{13, 22, 16}}
	drawnJaw  = ellipsoid{[3]float64{0, -18, -84}, [3]float64{60, 76, 46}}
)

// wholeView is a field of view around the whole drawn head.
func wholeView(modality string) drawing {
	return drawing{modality: modality, spacing: 3, ears: 90, lo: [3]float64{-128, -140, -130}, hi: [3]float64{128, 130, 112}}
}

// tissueAt is the drawn head's share of full tissue at q.
func (d drawing) tissueAt(tpl *Template, q [3]float64) float64 {
	if d.mouth && math.Abs(q[0]) < 18 && q[1] < 5 && q[2] < -57 {
		return 0
	}
	v, known := tpl.intensity.trilinear(tpl.intensity.toIndex.Apply(q))
	if d.modality == "CT" {
		// The skull, dark in the template's MR, is no air in CT.
		if at, known := tpl.intensity.at(tpl.intensity.toIndex.Apply(q)); known && tpl.headOutline()[at] {
			return max(v, 0.5)
		}
	}
	if known && v > 0.1 {
		return v
	}
	x, y, z := q[0], q[1], q[2]
	if d.setBack && z < -79 {
		if drawnJaw.contains([3]float64{x, y - 95, z}) {
			return 0.6
		}
		return 0
	}
	switch {
	case drawnNose.contains(q), drawnJaw.contains(q):
		return 0.6
	case z < -70 && x*x/3000+(y-15)*(y-15)/3600 <= 1:
		return 0.5
	case d.ears > 0 && ellipsoid{[3]float64{0, 22, -25}, [3]float64{d.ears, 14, 24}}.contains(q) && math.Abs(x) > 60:
		return 0.5
	}
	if d.more != nil {
		return d.more(q)
	}
	return 0
}

// series draws d as a series of 2 mm pixels, and returns where it lies.
func (d drawing) series(t *testing.T) ([]*dataset.Dataset, Affine) {
	t.Helper()
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	lies := drawnHead
	if d.scale > 0 {
		lies.scale = [3]float64{d.scale, d.scale, d.scale}
	}
	toTemplate, _ := lies.affine().inverse()
	s := seriesSpec{modality: d.modality, pixel: 2, spacing: d.spacing, ctIntercept: -1024, origin: d.lo, tilt: d.tilt}
	s.cols, s.rows, s.slices = int((d.hi[0]-d.lo[0])/2), int((d.hi[1]-d.lo[1])/2), int((d.hi[2]-d.lo[2])/d.spacing)
	series := make([]*dataset.Dataset, s.slices)
	for k := range series {
		px := make([]byte, 2*s.rows*s.cols)
		for j := range s.rows {
			for i := range s.cols {
				p := s.stackPoint(i, j, k)
				v := d.tissueAt(tpl, toTemplate.Apply(p))
				if before := p; d.fold && v == 0 {
					before[1] -= float64(s.rows) * s.pixel
					v = d.tissueAt(tpl, toTemplate.Apply(before))
				}
				stored := math.Round(1000 * v)
				if d.modality == "CT" {
					// Air, a mixture with air, or tissue.
					stored = 24 + math.Round(1000*math.Min(1, v/0.5)) + math.Round(60*v)
				}
				binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(stored))
			}
		}
		series[k] = sliceDataset(t, s, k, px)
	}
	return series, toTemplate
}

// shiftedBy is m with what it gives moved by d.
func shiftedBy(m Affine, d [3]float64) Affine {
	for a := range 3 {
		m[a][3] += d[a]
	}
	return m
}

// judgedResult places the mask on a series by fit, changes the edits by change,
// and judges the fit by the head's surface and the result by what the edits
// leave, as Decide does with the fit it finds: with the head's own place, a
// defaced head without the work of finding it. crop, when given, cuts the
// working grid as for a head found in a larger view.
func judgedResult(t *testing.T, series []*dataset.Dataset, fit Affine, change func(*head, []Edit) []Edit, crop func(*grid)) (Measures, []Edit, *refusal) {
	t.Helper()
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	h, err := assemble(context.Background(), series)
	if err != nil {
		t.Fatal(err)
	}
	if crop != nil {
		crop(h.working)
	}
	head, _ := outline(h.modality, h.working)
	var m Measures
	surfaces(h.working, head, tpl, fit, &m)
	if r := judgeSurface(m); r != nil {
		return m, nil, r
	}
	edits, err := masks(context.Background(), h, series, tpl, h.toPatient.then(fit).then(tpl.face.toIndex), &m)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		edits = change(h, edits)
	}
	residue(h, head, tpl, fit, edits, &m)
	return m, edits, judgeResidue(m)
}

// TestFitOffTheHeadIsRefused guards the fit against the head's own surface: the
// template a centimeter or two ahead of the face, far behind it, and 2 cm too
// high or too low is refused, and a good fit measures near nothing. Without it
// the series were recorded defaced: the mask and the judge of its result lie by
// the same fit, so neither sees that the face is elsewhere.
func TestFitOffTheHeadIsRefused(t *testing.T) {
	t.Parallel()
	for _, modality := range []string{"MR", "CT"} {
		series, at := wholeView(modality).series(t)
		good, _, r := judgedResult(t, series, at, nil, nil)
		if r != nil || math.Abs(good.ForeheadBehind) > 4 || math.Abs(good.TopAbove) > 4 || good.FaceBehind > 5 {
			t.Errorf("%s: a good fit is %v: face %.1f, forehead %.1f, top %.1f", modality, r, good.FaceBehind, good.ForeheadBehind, good.TopAbove)
		}
		for name, by := range map[string][3]float64{"10 mm ahead": {0, 10, 0}, "15 mm ahead": {0, 15, 0}, "20 mm ahead": {0, 20, 0},
			"20 mm behind": {0, -20, 0}, "20 mm too low": {0, 0, 20}, "20 mm too high": {0, 0, -20}} {
			m, _, r := judgedResult(t, series, shiftedBy(at, by), nil, nil)
			t.Logf("%s, %s: face %.1f, forehead %.1f, top %.1f: %v", modality, name, m.FaceBehind, m.ForeheadBehind, m.TopAbove, r)
			if r == nil || r.reason != ReasonFitTooPoor {
				t.Errorf("%s: a template %s is %v; want fit_too_poor", modality, name, r)
			}
		}
	}
}

// TestSurfaceLimits guards the limits of the fit's distance from the head's
// surface by their numbers, written out: what the heads of public scans
// measure passes, what they measure once moved does not, and a distance that
// the field of view does not show turns nothing down.
func TestSurfaceLimits(t *testing.T) {
	none := math.NaN()
	for _, tc := range []struct {
		face, forehead, top float64
		refused             bool
	}{
		{4.8, 3.5, 2, false}, {2, 0.5, -4.5, false}, {none, none, none, false}, {-25, 1, 0, false},
		{12, 3, 0, true}, {2, 10.5, 0, true}, {2, -16.5, 0, true}, {2, 1, 15.5, true}, {2, 1, -18, true},
	} {
		if r := judgeSurface(Measures{FaceBehind: tc.face, ForeheadBehind: tc.forehead, TopAbove: tc.top}); (r != nil) != tc.refused {
			t.Errorf("%+v is %v", tc, r)
		}
	}
}

// TestLeftoverOfAFaceIsRefused guards the judge of the result: a head whose
// edits leave a part of the face, each in another way, is refused face_left,
// and by the measure meant for it. Without the judge each was recorded
// defaced: the fit and the mask of every one pass the gate.
func TestLeftoverOfAFaceIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		draw   func(*drawing)
		change func(*head, []Edit) []Edit
		seen   func(Measures) bool
	}{
		{name: "ears cut off at the template's sides", draw: func(d *drawing) { d.ears = 105 }, change: withinSides,
			seen: func(m Measures) bool { return m.SideLeft > maxSideLeft }},
		{name: "ears cut off, thick slices", draw: func(d *drawing) { d.ears, d.spacing = 105, 5 }, change: withinSides,
			seen: func(m Measures) bool { return m.SideLeft > maxSideLeft }},
		{name: "chin kept", change: withoutSlicesUnder(-85),
			seen: func(m Measures) bool { return m.Moved[2] == 0 && m.Moved[0] > 2*landmarks[0].least }},
		{name: "chin behind the mask", draw: func(d *drawing) { d.setBack = true },
			seen: func(m Measures) bool { return m.Moved[2] == 0 && m.Moved[0] > 2*landmarks[0].least }},
		{name: "folded nose", draw: func(d *drawing) { d.lo[1], d.hi[1], d.fold = -88, 130, true },
			seen: func(m Measures) bool { return m.FoldLeft > 2*maxFoldLeft }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := wholeView("MR")
			if tc.draw != nil {
				tc.draw(&d)
			}
			series, at := d.series(t)
			m, _, r := judgedResult(t, series, at, tc.change, nil)
			t.Logf("side %.0f, fold %.0f, moved %v: %v", m.SideLeft, m.FoldLeft, m.Moved, r)
			if r == nil || r.reason != ReasonFaceLeft {
				t.Fatalf("the result is %v; want face_left", r)
			}
			if !tc.seen(m) {
				t.Errorf("the measures do not show what is left: %+v", m)
			}
		})
	}
}

// inBox is whether q lies between lo and hi, on either side of the middle.
func inBox(q, lo, hi [3]float64) bool {
	x := math.Abs(q[0])
	return x >= lo[0] && x <= hi[0] && q[1] >= lo[1] && q[1] <= hi[1] && q[2] >= lo[2] && q[2] <= hi[2]
}

// TestWhatLiesBesideAHeadIsLeft guards what may lie beside a head, farther out
// than the template reaches: raised arms, shoulders, a hand at the ear and a
// pad. Nothing beyond the template's sides is filled but the box of the ears,
// so arms and shoulders keep every voxel, and the rest of a pad or a hand is
// not taken for an ear's. Without the box the whole mask went on sideways, and
// took hundreds of cubic centimeters of them.
func TestWhatLiesBesideAHeadIsLeft(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		more func(q [3]float64) bool
		// whole says none of it reaches the box of the ears.
		whole bool
	}{
		{"raised arms", func(q [3]float64) bool { return inBox(q, [3]float64{125, -50, -110}, [3]float64{190, 40, 90}) }, true},
		{"shoulders", func(q [3]float64) bool { return inBox(q, [3]float64{97, -60, -140}, [3]float64{190, 90, -75}) }, true},
		{"a hand at the ear", func(q [3]float64) bool { return inBox(q, [3]float64{96, -50, -70}, [3]float64{124, 50, 60}) }, false},
		{"a pad", func(q [3]float64) bool { return inBox(q, [3]float64{100, -20, -45}, [3]float64{122, 58, 15}) }, false},
	} {
		for _, modality := range []string{"MR", "CT"} {
			for _, spacing := range []float64{3, 5} {
				d := wholeView(modality)
				d.spacing = spacing
				d.lo[0], d.hi[0] = -180, 180
				d.more = func(q [3]float64) float64 {
					if tc.more(q) {
						return 0.6
					}
					return 0
				}
				series, at := d.series(t)
				m, edits, r := judgedResult(t, series, at, nil, nil)
				if r != nil {
					t.Errorf("%s, %s of %g mm: a good result is refused: %v", tc.name, modality, spacing, r)
				}
				s := seriesSpec{pixel: 2, spacing: d.spacing, origin: d.lo}
				filled := 0
				for _, e := range edits {
					for _, run := range e.Masks[0].Runs {
						for x := range run.Length {
							q := at.Apply(s.stackPoint(run.X+x, run.Y, e.Source))
							if math.Abs(q[0]) < 97 {
								continue
							}
							if !inBox(q, [3]float64{97, -16, -66}, [3]float64{123, 61, 16}) {
								t.Fatalf("%s: the voxel at %v, beside the ears, is filled", tc.name, q)
							}
							if tc.more(q) {
								filled++
							}
						}
					}
				}
				if (filled == 0) != tc.whole {
					t.Errorf("%s, %s of %g mm: %d voxels of it are filled", tc.name, modality, spacing, filled)
				}
				t.Logf("%s, %s of %g mm: %d voxels filled, side %.0f", tc.name, modality, spacing, filled, m.SideLeft)
			}
		}
	}
}

// withinSides takes from edits what lies beyond the template's sides, as a
// mask that ends with the template's grid leaves it.
func withinSides(h *head, edits []Edit) []Edit {
	toTemplate, _ := drawnHead.affine().inverse()
	m := h.toPatient.then(toTemplate)
	return keepRuns(h, edits, func(p [3]float64) bool { return math.Abs(m.Apply(p)[0]) <= 95 })
}

// withoutSlicesUnder takes from edits what lies under the height z of the
// template's coordinates.
func withoutSlicesUnder(z float64) func(*head, []Edit) []Edit {
	return func(h *head, edits []Edit) []Edit {
		toTemplate, _ := drawnHead.affine().inverse()
		m := h.toPatient.then(toTemplate)
		return keepRuns(h, edits, func(p [3]float64) bool { return m.Apply(p)[2] >= z })
	}
}

// keepRuns is edits with the pixels of the stack for which keep holds alone.
func keepRuns(h *head, edits []Edit, keep func([3]float64) bool) []Edit {
	slice := map[int]int{}
	for k, f := range h.volume.Frames {
		slice[f.Source] = k
	}
	out := make([]Edit, len(edits))
	for e, edit := range edits {
		out[e] = Edit{Source: edit.Source, Fill: edit.Fill}
		for _, mask := range edit.Masks {
			kept := dataset.PixelMask{Frame: mask.Frame}
			for _, run := range mask.Runs {
				for x := run.X; x < run.X+run.Length; x++ {
					if keep([3]float64{float64(x), float64(run.Y), float64(slice[edit.Source])}) {
						kept.Runs = append(kept.Runs, dataset.PixelRun{Y: run.Y, X: x, Length: 1})
					}
				}
			}
			out[e].Masks = append(out[e].Masks, kept)
		}
	}
	return out
}

// shell is whether q lies between two distances from the head's long axis.
func shell(q [3]float64, from, to float64) bool {
	r := math.Hypot(q[0], q[1]-15)
	return r >= from && r < to
}

// TestGoodResultIsNotRefused guards the heads the judge of the result must let
// pass: what lies on or around a head, a thick or tilted slice and a field of
// view that cuts the top leave every measure at half its limit or better. A
// good head held for its beard or its holder would have people turn the
// removal off.
func TestGoodResultIsNotRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		draw func(*drawing)
	}{
		{"alone, MR", func(d *drawing) { d.modality = "MR" }},
		{"wide ears", func(d *drawing) { d.ears = 105 }},
		{"table", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if q[1] > 118 && q[1] < 122 || q[1] > 134 && q[1] < 138 {
					return 0.6
				}
				return 0
			}
		}},
		{"head holder with sides", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if shell(q, 108, 112) && q[1] > -30 && q[2] > -60 {
					return 0.6
				}
				return 0
			}
		}},
		{"pillow", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if q[1] > 60 && q[2] > -70 && q[2] < 60 && math.Abs(q[0]) < 110 {
					return 0.3
				}
				return 0
			}
		}},
		{"collar", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if shell(q, 82, 88) && q[2] < -70 {
					return 0.45
				}
				return 0
			}
		}},
		{"tube", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if math.Hypot(q[0], q[2]+66) < 6 && q[1] < -60 || math.Hypot(q[1]+120, q[2]+66) < 6 && q[0] > 0 {
					return 0.6
				}
				return 0
			}
		}},
		{"tube from the mouth to in front of the template's grid", func(d *drawing) {
			d.lo[1] = -190
			d.more = func(q [3]float64) float64 {
				if q[1] < -80 && math.Hypot(q[0], q[2]+66) < 20 {
					return 0.6
				}
				return 0
			}
		}},
		{"beard", func(d *drawing) {
			beard := drawnJaw.grown(16)
			d.more = func(q [3]float64) float64 {
				if beard.contains(q) && q[1] < -10 {
					return 0.35
				}
				return 0
			}
		}},
		{"cloth around the head", func(d *drawing) {
			d.more = func(q [3]float64) float64 {
				if shell(q, 104, 106) && q[2] > -60 && math.Mod(math.Abs(q[0])+q[2]+300, 40) > 6 {
					return 0.3
				}
				return 0
			}
		}},
		{"thick slices", func(d *drawing) { d.spacing = 5 }},
		{"tilted gantry", func(d *drawing) { d.tilt = 18; d.lo[1] -= 40; d.hi[1] += 40 }},
		{"top cut off", func(d *drawing) { d.hi[2] = 70 }},
		{"ends at the base of the skull", func(d *drawing) { d.lo[2] = -62 }},
		{"ends at an open mouth", func(d *drawing) { d.lo[2], d.mouth = -62, true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := wholeView("CT")
			tc.draw(&d)
			series, at := d.series(t)
			m, _, r := judgedResult(t, series, at, nil, nil)
			t.Logf("face %.1f, forehead %.1f, top %.1f, side %.0f, fold %.0f, moved %v",
				m.FaceBehind, m.ForeheadBehind, m.TopAbove, m.SideLeft, m.FoldLeft, m.Moved)
			if r != nil {
				t.Fatalf("a good result is refused: %v", r)
			}
			if 2*m.SideLeft > maxSideLeft || 2*m.FoldLeft > maxFoldLeft {
				t.Errorf("a good result is near a limit: %+v", m)
			}
			for l, mark := range landmarks {
				if m.Moved[l] == notInView {
					if d.lo[2] < mark.low {
						t.Errorf("the %s, in view, was not judged", mark.name)
					}
					continue
				}
				if m.Moved[l] < 1.5*mark.least {
					t.Errorf("the %s moved back by %g mm alone", mark.name, m.Moved[l])
				}
			}
		})
	}
}

// TestPartOfALargerViewIsJudgedAlone guards a head found in a larger view,
// whose working grid is known around the head alone: a body under it is no
// leftover, a good result passes, and a chin left is still seen.
func TestPartOfALargerViewIsJudgedAlone(t *testing.T) {
	t.Parallel()
	d := wholeView("CT")
	d.lo = [3]float64{-180, -140, -260}
	d.hi[0] = 180
	d.more = func(q [3]float64) float64 {
		if q[2] < -150 && q[0]*q[0]/40000+(q[1]-15)*(q[1]-15)/10000 <= 1 {
			return 0.55
		}
		return 0
	}
	series, at := d.series(t)
	around := func(g *grid) {
		// Cut from the volume's first slices, and not known at the sides.
		const first = 30
		plane := g.n[0] * g.n[1]
		move := Affine{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, first}}
		cut, ok := newGrid([3]int{g.n[0], g.n[1], g.n[2] - first}, move.then(g.toPatient))
		if !ok {
			t.Fatal("the cut grid cannot be placed")
		}
		copy(cut.data, g.data[first*plane:])
		for at := range cut.data {
			if i := at % cut.n[0]; i < 20 || i >= cut.n[0]-20 {
				cut.data[at] = float32(math.NaN())
			}
		}
		*g = *cut
	}
	if m, _, r := judgedResult(t, series, at, nil, around); r != nil || m.Moved[2] < 2*landmarks[2].least {
		t.Errorf("a good result is %v: %+v", r, m)
	}
	if m, _, r := judgedResult(t, series, at, withoutSlicesUnder(-85), around); r == nil || m.Moved[2] != 0 {
		t.Errorf("a chin left is %v: %+v", r, m)
	}
}
