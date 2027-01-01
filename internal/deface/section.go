// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"
)

// The axial sections of what a coarse grid shows (look.go): in each plane
// across the patient's long axis, the pieces of tissue thick enough to be a
// part of a body. Each piece is cut back by sectionCut on every side first, so
// that an arm lying against the head, or a head holder, is a piece of its own
// or none.
const (
	// cutSteps is how many cells of the grid a section is cut back by, and
	// sectionCut the same in millimeters.
	cutSteps   = 3
	sectionCut = cutSteps * lookSpacing
	// minSectionCells is the fewest cells of a section cut back: about 3 cm².
	minSectionCells = 20
	// openShare is the share of a section's rows that reach the edge of the
	// view to one side, at and above which it goes on beyond that side.
	openShare = 0.25
)

// section is one piece of tissue of one plane of the grid, cut back.
type section struct {
	// plane is its plane, and label its number in it, from 1.
	plane int
	label int16
	cells int
	// lo and hi are its first and last cells along x and y.
	lo, hi [2]int
	// center is the mean of its cells, in cells.
	center [2]float64
	// openLeft and openRight are the shares of its rows that reach the edge of
	// what is known to either side.
	openLeft, openRight float64
}

// size is the section's extent from left to right and from front to back, in
// millimeters, as it was before it was cut back.
func (s *section) size() (across, deep float64) {
	return float64(s.hi[0]-s.lo[0]+1)*lookSpacing + 2*sectionCut, float64(s.hi[1]-s.lo[1]+1)*lookSpacing + 2*sectionCut
}

// area is about its size in cm²: that of an ellipse of its extent.
func (s *section) area() float64 {
	across, deep := s.size()
	return float64(across*deep) * math.Pi / 400
}

// open reports whether the section goes on beyond the view to the left or to
// the right, as a shoulder's does toward the trunk.
func (s *section) open() bool { return s.openLeft >= openShare || s.openRight >= openShare }

// sections are the sections of every plane of a grid.
type sections struct {
	n [3]int
	// labels are each cell's section in its plane, 0 for none.
	labels []int16
	// planes are the sections of each plane, in the order of their labels.
	planes [][]*section
}

// at is the label of the cell (i, j) of plane k.
func (s *sections) at(i, j, k int) int16 { return s.labels[i+s.n[0]*(j+s.n[1]*k)] }

// sectionsOf finds the sections of g, whose tissue is given. A CT's table is
// a thin shell around foam: it is cut off before anything is filled, or the
// shell would close around the foam. An MR's skull is dark, and filled first
// its scalp stays (outline says the same of the whole head).
func sectionsOf(modality string, g *grid, tissue []bool) *sections {
	out := &sections{n: g.n, labels: make([]int16, len(tissue)), planes: make([][]*section, g.n[2])}
	size := g.n[0] * g.n[1]
	p := newPlane(g.n[0], g.n[1])
	for k := range g.n[2] {
		now := append([]bool(nil), tissue[k*size:(k+1)*size]...)
		known := g.data[k*size : (k+1)*size]
		if modality == "CT" {
			now = p.grow(p.cut(now, false), false)
		}
		now = p.filled(now)
		for step := range cutSteps {
			now = p.cut(now, step%2 == 1)
		}
		out.planes[k] = p.pieces(now, known, out.labels[k*size:(k+1)*size], k)
	}
	return out
}

// plane is the work space of the operations on one plane of a grid.
type plane struct {
	nx, ny int
	queue  []int
}

func newPlane(nx, ny int) *plane { return &plane{nx: nx, ny: ny} }

// around calls f with the cells beside at, the four that share an edge or,
// with corners, all eight, and reports whether every one of them exists.
func (p *plane) around(at int, corners bool, f func(int)) bool {
	i, j, whole := at%p.nx, at/p.nx, true
	for dj := -1; dj <= 1; dj++ {
		for di := -1; di <= 1; di++ {
			if di == 0 && dj == 0 || !corners && di != 0 && dj != 0 {
				continue
			}
			if i+di < 0 || j+dj < 0 || i+di >= p.nx || j+dj >= p.ny {
				whole = false
				continue
			}
			f(at + di + p.nx*dj)
		}
	}
	return whole
}

// cut clears every cell beside a clear one or on the plane's edge.
func (p *plane) cut(in []bool, corners bool) []bool {
	out := make([]bool, len(in))
	for at, set := range in {
		if set {
			keep := true
			whole := p.around(at, corners, func(b int) { keep = keep && in[b] })
			out[at] = keep && whole
		}
	}
	return out
}

// grow sets every cell beside a set one.
func (p *plane) grow(in []bool, corners bool) []bool {
	out := append([]bool(nil), in...)
	for at, set := range in {
		if set {
			p.around(at, corners, func(b int) { out[b] = true })
		}
	}
	return out
}

// filled sets every cell that cannot be reached from the plane's edge without
// crossing a set one.
func (p *plane) filled(in []bool) []bool {
	out := make([]bool, len(in))
	for at := range out {
		out[at] = true
	}
	p.queue = p.queue[:0]
	reach := func(at int) {
		if !in[at] && out[at] {
			out[at] = false
			p.queue = append(p.queue, at)
		}
	}
	for i := range p.nx {
		reach(i)
		reach(i + p.nx*(p.ny-1))
	}
	for j := range p.ny {
		reach(p.nx * j)
		reach(p.nx*j + p.nx - 1)
	}
	for len(p.queue) > 0 {
		at := p.queue[len(p.queue)-1]
		p.queue = p.queue[:len(p.queue)-1]
		p.around(at, false, reach)
	}
	return out
}

// pieces labels the pieces of in, those of minSectionCells and more, into
// labels and measures them. known is the grid's values of the plane: NaN
// where the view does not reach.
func (p *plane) pieces(in []bool, known []float32, labels []int16, k int) []*section {
	var out []*section
	done := make([]bool, len(in))
	for start, set := range in {
		if !set || done[start] || len(out) == math.MaxInt16 {
			continue
		}
		s := &section{plane: k, label: int16(len(out) + 1), lo: [2]int{p.nx, p.ny}} // #nosec G115 -- bounded above.
		done[start] = true
		p.queue = append(p.queue[:0], start)
		for next := 0; next < len(p.queue); next++ {
			at := p.queue[next]
			i, j := at%p.nx, at/p.nx
			s.lo = [2]int{min(s.lo[0], i), min(s.lo[1], j)}
			s.hi = [2]int{max(s.hi[0], i), max(s.hi[1], j)}
			s.center[0] += float64(i)
			s.center[1] += float64(j)
			p.around(at, false, func(b int) {
				if in[b] && !done[b] {
					done[b] = true
					p.queue = append(p.queue, b)
				}
			})
		}
		s.cells = len(p.queue)
		if s.cells < minSectionCells {
			continue
		}
		s.center[0] /= float64(s.cells)
		s.center[1] /= float64(s.cells)
		for _, at := range p.queue {
			labels[at] = s.label
		}
		p.open(s, labels, known)
		out = append(out, s)
	}
	return out
}

// open measures how many of the section's rows reach the edge of the view to
// either side: in them nothing but tissue lies between the section cut back
// and what is not known.
func (p *plane) open(s *section, labels []int16, known []float32) {
	beyond := func(i, j int) bool {
		return i < 0 || i >= p.nx || math.IsNaN(float64(known[i+p.nx*j]))
	}
	var rows, left, right int
	for j := s.lo[1]; j <= s.hi[1]; j++ {
		row := labels[p.nx*j : p.nx*(j+1)]
		first := slices.Index(row, s.label)
		if first < 0 {
			continue
		}
		last := first
		for i := first; i <= s.hi[0]; i++ {
			if row[i] == s.label {
				last = i
			}
		}
		rows++
		if beyond(first-cutSteps-1, j) {
			left++
		}
		if beyond(last+cutSteps+1, j) {
			right++
		}
	}
	s.openLeft, s.openRight = float64(left)/float64(rows), float64(right)/float64(rows)
}
