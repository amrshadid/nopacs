// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// What is read for the fit around a head that was found.
const (
	// aroundSection is how much beyond a head's sections is read on every
	// side, in millimeters: what they were cut back by, the nose and the ears,
	// and the air the fit looks at around them (aroundHead).
	aroundSection = sectionCut + 28
	// wallAndScalp is how far the vault's inside lies from the head's surface.
	wallAndScalp = 20.0
	// maxHalfAcross and maxHalfDeep bound the box from the head's middle.
	maxHalfAcross, maxHalfDeep = 130.0, 165.0
	// capAbove is how far above its first section, or the vault's, the top of
	// the head may lie, with some air over it.
	capAbove = 40.0
	// aboveShoulders is how far above the plane the shoulders join the neck in
	// the reading stops: their tops rise beside it.
	aboveShoulders = 20.0
	// besideHead is how far to a side, in millimeters, the middle of a piece
	// lies that is none of the head's: the jaw and the neck are two pieces
	// of one head, and lie under each other.
	besideHead = 90.0
)

// placeOf is the place of the head whose path is p and whose own sections,
// or whose vault, are like.
func (s *sections) placeOf(g *grid, p path, like []*section) *place {
	lo := [2]float64{math.Inf(1), math.Inf(1)}
	hi := [2]float64{math.Inf(-1), math.Inf(-1)}
	var middle [2]float64
	count := 0.0
	top := like[0].plane
	for _, in := range like {
		if float64(top-in.plane)*lookSpacing > maxHeadHeight*2/3 {
			break
		}
		count++
		for a := range 2 {
			lo[a], hi[a] = min(lo[a], float64(in.lo[a])), max(hi[a], float64(in.hi[a]))
			middle[a] += in.center[a]
		}
	}
	at := &place{look: g}
	for a, most := range [2]float64{maxHalfAcross, maxHalfDeep} {
		center := g.toPatient[a][3] + float64(middle[a]/count*lookSpacing)
		at.lo[a] = max(center-most, g.toPatient[a][3]+float64(lo[a]*lookSpacing)-aroundSection)
		at.hi[a] = min(center+most, g.toPatient[a][3]+float64(hi[a]*lookSpacing)+aroundSection)
	}
	height := func(k int) float64 { return g.toPatient[2][3] + float64(float64(k)*lookSpacing) }
	at.hi[2] = height(top) + capAbove
	at.lo[2] = at.hi[2] - maxHeadHeight
	above := p.shoulders()
	if above < len(p.sections) && height(top)-height(p.sections[above].plane) >= maxHeadHeight*3/5 {
		// The shoulders say nothing of the head, and the step to them from the
		// neck looks like slices out of their order (sliceOrder).
		at.lo[2] = max(at.lo[2], height(p.sections[above].plane)+aboveShoulders)
	}
	at.beside = s.besidePath(p.sections[:above], middle[0]/count)
	return at
}

// placeOfVault is the place of the head whose vault is v: by the path that
// goes through it, when one does.
func (s *sections) placeOfVault(g *grid, v []*section, paths []path) *place {
	// The sections of a place are cut back by sectionCut; the vault's inside
	// lies deeper by what is added here.
	grown := make([]*section, len(v))
	const more = int((wallAndScalp - sectionCut) / lookSpacing)
	for i, in := range v {
		out := *in
		for a := range 2 {
			out.lo[a], out.hi[a] = in.lo[a]-more, in.hi[a]+more
		}
		grown[i] = &out
	}
	middle := v[len(v)/2]
	label := s.at(int(middle.center[0]+0.5), int(middle.center[1]+0.5), middle.plane)
	var through path
	for _, p := range paths {
		for i, in := range p.sections {
			if in.plane == middle.plane && in.label == label && len(through.sections) == 0 {
				// From the vault's top: an arm over the head is none of it.
				through = path{sections: p.sections[max(0, i-(v[0].plane-middle.plane)):]}
			}
		}
	}
	return s.placeOf(g, through, grown)
}

// besidePath marks the cells nearer to a piece that lies to a side of the
// head, whose middle is at x, than to the head: its own sections are own.
func (s *sections) besidePath(own []*section, x float64) []bool {
	size := s.n[0] * s.n[1]
	out := make([]bool, len(s.labels))
	p := newPlane(s.n[0], s.n[1])
	for _, head := range own {
		whose := make([]int8, size)
		var edge []int
		labels := s.labels[head.plane*size : (head.plane+1)*size]
		others := false
		for at, label := range labels {
			if label == 0 {
				continue
			}
			if label == head.label {
				whose[at] = 1
			} else if math.Abs(s.planes[head.plane][label-1].center[0]-x)*lookSpacing > besideHead {
				whose[at] = 2
				others = true
			} else {
				continue
			}
			edge = append(edge, at)
		}
		if !others {
			continue
		}
		// Both grow by a cell at a time, the head first, somewhat further than
		// they were cut back.
		for range cutSteps + 2 {
			var next []int
			for _, side := range [2]int8{1, 2} {
				for _, at := range edge {
					if whose[at] != side {
						continue
					}
					p.around(at, false, func(b int) {
						if whose[b] == 0 {
							whose[b] = side
							next = append(next, b)
						}
					})
				}
			}
			edge = next
		}
		for at, w := range whose {
			out[head.plane*size+at] = w == 2
		}
	}
	return out
}

// within is the part of a stack of n pixels that holds the place, as its
// first pixels and the ones after its last.
func (p *place) within(toStack Affine, n [3]int) (lo, hi [3]int) {
	least := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
	most := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for corner := range 8 {
		q := p.lo
		for a := range 3 {
			if corner>>a&1 == 1 {
				q[a] = p.hi[a]
			}
		}
		q = toStack.Apply(q)
		for a := range 3 {
			least[a], most[a] = min(least[a], q[a]), max(most[a], q[a])
		}
	}
	for a := range 3 {
		size := float64(n[a])
		lo[a] = int(max(0, min(size, math.Floor(least[a]))))
		hi[a] = max(lo[a], int(max(0, min(size, math.Ceil(most[a])+1))))
	}
	return lo, hi
}

// keep makes what lies outside the place, and what belongs to something
// beside the head, not known in g.
func (p *place) keep(g *grid) {
	nan := float32(math.NaN())
	for at := range g.data {
		q := g.toPatient.Apply(indexOf(g.n, at))
		out := false
		for a := range 3 {
			out = out || q[a] < p.lo[a] || q[a] > p.hi[a]
		}
		if out || nearest(p.look, p.beside, atLeastZero(p.look.toIndex.Apply(q))) {
			g.data[at] = nan
		}
	}
}

// atLeastZero is q with every index at least zero, as nearest reads it.
func atLeastZero(q [3]float64) [3]float64 {
	return [3]float64{max(0, q[0]), max(0, q[1]), max(0, q[2])}
}
