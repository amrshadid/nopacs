// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
	"testing"
)

// TestHeadOutlineHoldsAnOpenSkull guards the head outline of an MR where the
// skull is dark and, through a channel like the sinuses and the nose, open
// to the air outside: the outline still holds the skull and the brain, not
// the scalp alone. A ball of brain is joined to a thick scalp only at the
// bottom; the dark shell between them reaches the outside through a tube.
func TestHeadOutlineHoldsAnOpenSkull(t *testing.T) {
	const size = 72
	n := [3]int{size, size, size}
	g, _ := newGrid(n, Affine{{2, 0, 0, -71}, {0, 2, 0, -71}, {0, 0, 2, -71}})
	for at := range g.data {
		p := g.toPatient.Apply(indexOf(n, at))
		r := math.Sqrt(p[0]*p[0] + p[1]*p[1] + p[2]*p[2])
		stem := math.Abs(p[0]) < 8 && math.Abs(p[1]) < 8 && p[2] < -38 && r < 60
		tube := p[0]*p[0]+p[2]*p[2] < 36 && p[1] > 38
		switch {
		case tube:
		case r < 40, r >= 50 && r < 60, stem:
			g.data[at] = 1
		}
	}
	head := headMask(g, above(g, 0.5))
	at := func(p [3]float64) bool {
		q := g.toIndex.Apply(p)
		return head[int(q[0]+0.5)+n[0]*(int(q[1]+0.5)+n[1]*int(q[2]+0.5))]
	}
	for _, p := range [][3]float64{{0, 0, 0}, {0, 0, 45}, {45, 0, 0}, {0, -45, 0}} {
		if !at(p) {
			t.Errorf("%v, inside the scalp, is not in the head's outline", p)
		}
	}
	if at([3]float64{0, 0, 66}) {
		t.Error("the air above the scalp is in the head's outline")
	}
}

// TestOutlineHoldsAThinScalp guards the outline of an MR whose scalp is a
// line thinner than what the opening cuts off, over a dark skull: the
// outline reaches the scalp, not the brain alone, which would be a
// centimeter short all around.
func TestOutlineHoldsAThinScalp(t *testing.T) {
	const size = 80
	n := [3]int{size, size, size}
	g, _ := newGrid(n, Affine{{2, 0, 0, -79}, {0, 2, 0, -79}, {0, 0, 2, -79}})
	for at := range g.data {
		p := g.toPatient.Apply(indexOf(n, at))
		if r := math.Sqrt(p[0]*p[0] + p[1]*p[1] + p[2]*p[2]); r < 55 || r >= 66 && r < 70 {
			g.data[at] = 1
		}
	}
	head, among := outline("MR", g)
	if among {
		t.Error("a background of zeros is taken to lie among the tissue's values")
	}
	voxels := 0
	for _, set := range head {
		if set {
			voxels++
		}
	}
	if want := 4.0 / 3 * math.Pi * 70 * 70 * 70 / 8; math.Abs(float64(voxels)-want) > 0.05*want {
		t.Errorf("the outline holds %d voxels; the ball within the scalp %.0f", voxels, want)
	}
}

// TestHeadInANoisyBackgroundIsFitted guards an image made as a ratio, whose
// background is noise as bright as the brain: the head is told from it,
// fitted and defaced. Part of the field of view left blank, as a face
// removed before leaves it, is background too.
func TestHeadInANoisyBackgroundIsFitted(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.ratio = true
	s.place = placement{shift: [3]float64{4, -6, 3}, rotate: [3]float64{8, 3, -5}, scale: [3]float64{0.95, 0.97, 1}}
	s.rows, s.origin[1] = 180, -149.25
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
	}
	toTemplate, _ := s.place.affine().inverse()
	if e := pointError(plan.Transform, toTemplate); e > 5 {
		t.Errorf("the fit is off by %.1f mm", e)
	}

	s.blank = 40
	h, err := assemble(context.Background(), buildSeries(t, s))
	if err != nil {
		t.Fatal(err)
	}
	head, among := outline("MR", h.working)
	if !among {
		t.Fatal("a background of noise is not found among the tissue's values")
	}
	for at, set := range head {
		if p := h.working.toPatient.Apply(indexOf(h.working.n, at)); set && p[1] < -149.25+38*s.pixel {
			t.Fatalf("%v, in the blank part, is in the head's outline", p)
		}
	}
}

// TestDistanceTransformIsExact guards the distance from the template's
// brain: on a small grid of unequal spacing, every voxel's distance to the
// nearest set one is the one counted by brute force, and a grid with none
// set is infinitely far.
func TestDistanceTransformIsExact(t *testing.T) {
	n := [3]int{9, 7, 5}
	spacing := [3]float64{1, 2, 3}
	in := make([]bool, n[0]*n[1]*n[2])
	var set [][3]float64
	for _, p := range [][3]int{{1, 1, 1}, {7, 5, 3}, {4, 0, 4}} {
		in[p[0]+n[0]*(p[1]+n[1]*p[2])] = true
		set = append(set, [3]float64{float64(p[0]), float64(p[1]), float64(p[2])})
	}
	out := make([]float32, len(in))
	distanceTransform(n, spacing, in, out)
	for at := range in {
		q := indexOf(n, at)
		want := math.Inf(1)
		for _, s := range set {
			var d float64
			for a := range 3 {
				e := (q[a] - s[a]) * spacing[a]
				d += e * e
			}
			want = math.Min(want, math.Sqrt(d))
		}
		if math.Abs(float64(out[at])-want) > 1e-4 {
			t.Fatalf("voxel %v is %.4f mm from the set ones; %.4f by brute force", q, out[at], want)
		}
	}
	distanceTransform(n, spacing, make([]bool, len(in)), out)
	if !math.IsInf(float64(out[0]), 1) {
		t.Fatalf("with nothing set the distance is %v", out[0])
	}
}
