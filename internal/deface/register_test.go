// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
	"slices"
	"sync/atomic"
	"testing"
)

// TestRegistrationRecoversPlacement guards the fit: the synthetic head,
// placed in the series by a known map (shifts, rotations up to 20 degrees,
// scales from 0.9 to 1.1), is found again to within 3 mm at points across
// the head, and the plan is to deface it.
func TestRegistrationRecoversPlacement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place placement
	}{
		{"shifted", placement{shift: [3]float64{8, -12, 6}, scale: [3]float64{1, 1, 1}}},
		{"pitched and scaled", placement{shift: [3]float64{-5, 4, -8}, rotate: [3]float64{20, 0, 0}, scale: [3]float64{1.1, 1.05, 1.1}}},
		{"turned and small", placement{shift: [3]float64{3, 6, 2}, rotate: [3]float64{-8, 10, 12}, scale: [3]float64{0.9, 0.92, 0.95}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := defaultSpec()
			s.place = tc.place
			series := buildSeries(t, s)
			plan, err := Decide(context.Background(), series, Options{Template: phantomTemplate()})
			if err != nil {
				t.Fatal(err)
			}
			truth, _ := tc.place.affine().inverse()
			e := pointError(plan.Transform, truth)
			t.Logf("%s; error %.2f mm; measures %+v", plan, e, plan.Measures)
			if plan.Outcome != Defaced {
				t.Fatalf("the plan is %s", plan)
			}
			if e > 3 {
				t.Fatalf("the fit is off by %.2f mm at a point of the head; at most 3", e)
			}
		})
	}
}

// TestFitSetsOutFromTwoScalesAndThreeYaws guards what the coarsest level
// carries on: the three best yaws at the size of a head, and three at the
// template's own. How far their fits agree is judged, and a head whose top is
// cut off is found from the second size only.
func TestFitSetsOutFromTwoScalesAndThreeYaws(t *testing.T) {
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	coarse := pool(pool(tpl.intensity, 4), 8)
	l := &levels{fixed: map[float64]*grid{8: coarse}, template: map[float64]*grid{8: coarse}, hi: 1, evaluations: new(atomic.Int64)}
	// With no work allowed the fits stay within a step of where they set out.
	fits, err := l.coarseFit(context.Background(), startsRefined, 0, 0, sideways)
	if err != nil {
		t.Fatal(err)
	}
	if len(fits) != 6 {
		t.Fatalf("%d fits are carried on; want 6", len(fits))
	}
	for i, f := range fits {
		if scale := f.p[6]; (scale >= 10) != (i < 3) {
			t.Errorf("fit %d sets out with the template scaled by %g hundredths", i, scale)
		}
		for _, other := range fits[i/3*3 : i] {
			if f.p[5] == other.p[5] {
				t.Errorf("two fits of one scale set out at a yaw of %g degrees", f.p[5])
			}
		}
	}
}

// TestCostReadsTheTemplateAsTheGridDoes guards the cost's own reading of the
// template, written out for speed: its histogram is the one made by reading
// each sample through the grid, over samples within the template, beyond it,
// on its last plane and where it is not known. The two may differ by
// rounding: they add the same products in another order.
func TestCostReadsTheTemplateAsTheGridDoes(t *testing.T) {
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	template := pool(tpl.intensity, 4)
	n := template.n
	fixed, _ := newGrid([3]int{n[0] + 8, n[1] + 8, n[2] + 8}, template.toPatient)
	for at := range fixed.data {
		fixed.data[at] = float32(at%31) / 30
	}
	s := newSimilarity(fixed, template, 0, 1, sideways)
	for name, a := range map[string]Affine{
		// Whole steps put samples on the last planes. The other map puts none on an
		// edge of the grid, where the last rounding would say which side it is on.
		"on the voxels": {{1, 0, 0, -4}, {0, 1, 0, -4}, {0, 0, 1, -4}},
		"between":       {{0.97, 0.05, 0, -3.3137}, {-0.05, 0.98, 0.04, -2.6271}, {0.01, -0.04, 1.02, -4.1193}},
	} {
		var beyond, unknown, last int
		for c := range costChunks {
			s.count(a, c)
			var want [fixedBins * templateBins]float64
			for _, at := range s.samples[c*len(s.samples)/costChunks : (c+1)*len(s.samples)/costChunks] {
				q := a.Apply([3]float64{float64(at.i), float64(at.j), float64(at.k)})
				v, known := template.read(q)
				for axis := range 3 {
					if q[axis] == float64(n[axis]-1) {
						last++
					}
				}
				if q[0] < 0 || q[0] > float64(n[0]-1) {
					beyond++
				}
				if !known {
					unknown++
					continue
				}
				pos := math.Max(0, math.Min(templateBins-1, v*(templateBins-1)))
				b := min(int(pos), templateBins-2)
				w := pos - float64(b)
				want[int(at.row)+b] += 1 - w
				want[int(at.row)+b+1] += w
			}
			near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
			if !slices.EqualFunc(want[:], s.hist[c][:], near) {
				t.Fatalf("%s: part %d of the histogram is not the one read through the grid", name, c)
			}
		}
		if beyond == 0 || unknown == 0 || name == "on the voxels" && last == 0 {
			t.Errorf("%s: %d samples beyond, %d unknown, %d on a last plane; want some of each", name, beyond, unknown, last)
		}
	}
}
