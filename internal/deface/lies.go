// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
	"slices"
)

// A series' geometry says how the patient lies: which way the front and the
// top of the head point. When it is wrong (a patient position entered wrong
// at the scanner, or lost in a conversion) the head still has an outline
// that the template can be laid on, and the mask is placed on the nape or
// the crown. So the template is fitted to the head lying every other way as
// well, and the way the geometry says has to be the one that fits best.
//
// The ways are the 24 turns that put each of the patient's axes on one of
// them: six for the front, and four for the top with each. A geometry that
// mirrors the head needs none of its own, as a head's left and right are
// alike: mirrored from front to back it is a head facing backward, and from
// top to bottom one with its feet where its head should be.

// The fit of each other way has the starts of the way stated (coarseFit), so
// that neither is favored by them. It stays at the coarsest level, over every
// other voxel, and stops sooner: it has to come close, not to place a mask.
const (
	// lieStartsRefined is how many starts of each scale are fitted.
	lieStartsRefined = 2
	// lieRigidBudget and lieAffineBudget are rigidBudget and affineBudget8.
	lieRigidBudget  = 150
	lieAffineBudget = 300
	// apartTurn is how far, in degrees, the front or the top of a fit has to
	// be from the stated one's for it to be another way the head may lie and
	// not the same fit reached from a neighboring start.
	apartTurn = 45.0
)

// lies are the turns of a patient's coordinates that make a head lying each
// other way one that faces the front, its top up.
func lies() []Affine {
	axes := [][3]float64{{0, -1, 0}, {0, 1, 0}, {0, 0, 1}, {0, 0, -1}, {1, 0, 0}, {-1, 0, 0}}
	var out []Affine
	for _, front := range axes {
		for _, top := range axes {
			if dot3(front, top) != 0 || front == axes[0] && top == axes[2] {
				continue
			}
			back := [3]float64{-front[0], -front[1], -front[2]}
			var a Affine
			for r, row := range [3][3]float64{cross3(back, top), back, top} {
				copy(a[r][:3], row[:])
			}
			out = append(out, a)
		}
	}
	return out
}

// turned is g as lie turns the patient it is in. The values are g's own.
func (g *grid) turned(lie Affine) *grid {
	back, _ := lie.inverse()
	return &grid{n: g.n, toPatient: g.toPatient.then(lie), toIndex: back.then(g.toIndex), data: g.data}
}

// apart is the angle, in degrees, between the ways a and b, two maps to the
// template, have the head lie: the larger of the angles between their fronts
// and between their tops.
func apart(a, b Affine) float64 {
	back, ok := b.inverse()
	if !ok {
		return 0
	}
	return back.then(a).turn()
}

// rivalOf fits the template to the head lying every other way and returns
// the similarity within the head (withinHead) of the best of those fits: of
// the ones that are a head's shape and lie apart from stated, the fit to the
// way the geometry says. It is 0, less than any similarity, when there is none.
func (l *levels) rivalOf(ctx context.Context, stated Affine, within func(Affine) float64, shaped func(Affine) bool) (float64, error) {
	all := lies()
	found := make([]float64, len(all))
	err := inParallel(len(all), func(i int) error {
		lie := all[i]
		way := *l
		way.fixed = map[float64]*grid{}
		for level, g := range l.fixed {
			way.fixed[level] = g.turned(lie)
		}
		cf, ok := anchorOf(way.fixed[2], l.head)
		if !ok {
			return nil
		}
		way.cf = cf
		fits, err := way.coarseFit(ctx, lieStartsRefined, lieRigidBudget, lieAffineBudget, searching)
		if err != nil {
			return err
		}
		for _, f := range fits {
			m := lie.then(mapOf(f.p, way.cf, way.ct))
			if apart(m, stated) <= apartTurn {
				continue
			}
			if v := within(m); v > found[i] && shaped(m) {
				found[i] = v
			}
		}
		return nil
	})
	return slices.Max(found), err
}

// withinHead is the similarity of the series and the template over the
// voxels of the series' head alone. The outline of a head is nearly the same
// from any side, so over the whole volume, where the outline weighs most, a
// template laid the wrong way round may be as similar as one laid right, and
// even more; what is inside the head is not the same from any side.
func withinHead(fixed *grid, head []bool, tpl *Template, lo, hi float64) func(Affine) float64 {
	inside := known(fixed, func(at int) bool { return head[at] })
	all := newSimilarity(inside, tpl.intensity, lo, hi, sideways)
	return func(m Affine) float64 {
		// The samples are read by every caller, the histogram is each one's own.
		s := similarity{fixed: all.fixed, template: all.template, samples: all.samples, serial: true}
		return -s.cost(m)
	}
}

// aroundHead is how far from the head, in millimeters, the fit still looks.
const aroundHead = 20.0

// near is g around the head alone. How much air a field of view holds beside
// the head, and what else lies in it, says nothing about how the head lies.
func near(g *grid, head []bool) *grid {
	from := make([]float32, len(head))
	distanceTransform(g.n, g.spacing(), head, from)
	return known(g, func(at int) bool { return from[at] <= aroundHead })
}

// known is g with only the voxels keep holds for known.
func known(g *grid, keep func(at int) bool) *grid {
	out := *g
	out.data = slices.Clone(g.data)
	for at := range out.data {
		if !keep(at) {
			out.data[at] = float32(math.NaN())
		}
	}
	return &out
}
