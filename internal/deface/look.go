// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/volume"
)

// A head is looked for on a coarse grid whose axes are the patient's, read
// from a few of the slices: most of the series it is asked of are scans of
// the chest or the abdomen that hold none, and their archiving should not
// wait for it. The slices need not make a regular stack: a scan with a slice
// missing, or with two reconstructions in one series, is looked at like any.
const (
	// lookSpacing is the grid's spacing in millimeters along each axis.
	lookSpacing = 4.0
	// maxLook is, in millimeters, how far down from the top of the view, and
	// how wide, the grid reaches: a head lies within it even below arms
	// stretched above it. It bounds the grid at 8 million voxels, whatever a
	// header says.
	maxLook = 800.0
	// samePlace is how near, in millimeters, two slices lie that are one.
	samePlace = 0.01
	// slabReach is how far, in millimeters, a slice speaks for what lies
	// beside it: half of the 10 mm between the slices of a thick scan.
	slabReach = 5.0
	// maxLooks bounds the orientations of one series that are looked at, the
	// ones of most slices first.
	maxLooks = 4
)

// lookSlice is one image or frame to look at.
type lookSlice struct {
	source, index int
	plane         volume.Plane
	// along is its distance along its group's normal.
	along float64
	// cell is how many pixels a side a cell of values averages, and cells
	// their number along the columns and the rows.
	cell   [2]int
	cells  [2]int
	values []float32
}

// lookGroup is the slices of one orientation.
type lookGroup struct {
	normal [3]float64
	slices []*lookSlice
}

// lookGroups reads the geometry of every frame of series and sorts them by
// orientation, and reports whether an orientation that may hold a head is
// beyond the ones returned. A frame without geometry is left out; with none
// left, there is nothing to look at.
func lookGroups(ctx context.Context, series []*dataset.Dataset, infos []*dataset.PixelDataInfo) (groups []*lookGroup, skipped bool, err error) {
	byWay := map[[6]int]*lookGroup{}
	for i, ds := range series {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		// For every frame at once: each call reads the geometry of them all.
		planes, err := volume.PlanesOf(ds)
		if err != nil {
			continue
		}
		for index, p := range planes[:min(len(planes), max(infos[i].NumberOfFrames, 1))] {
			if !placed(p) {
				continue
			}
			var way [6]int
			for a, v := range p.Orientation {
				way[a] = int(math.Round(v * 100))
			}
			g := byWay[way]
			if g == nil {
				normal := cross3([3]float64(p.Orientation[:3]), [3]float64(p.Orientation[3:]))
				g = &lookGroup{normal: unitOf(normal)}
				byWay[way] = g
				groups = append(groups, g)
			}
			g.slices = append(g.slices, &lookSlice{source: i, index: index, plane: p, along: dot3(p.Position, g.normal)})
		}
	}
	if len(groups) == 0 {
		return nil, false, refuse(ReasonMissingGeometry, "no image says where it lies")
	}
	groups = slices.DeleteFunc(groups, func(g *lookGroup) bool { return g.thin() })
	for _, g := range groups {
		slices.SortStableFunc(g.slices, func(a, b *lookSlice) int { return cmp.Compare(a.along, b.along) })
		// Of slices in one place, two reconstructions or two echoes, the first
		// given shows a head as well as the others.
		g.slices = slices.CompactFunc(g.slices, func(a, b *lookSlice) bool { return math.Abs(b.along-a.along) < samePlace })
	}
	slices.SortStableFunc(groups, func(a, b *lookGroup) int { return cmp.Compare(len(b.slices), len(a.slices)) })
	return groups[:min(len(groups), maxLooks)], len(groups) > maxLooks, nil
}

// thin reports whether the group is too thin along an axis to hold a head's
// width.
func (g *lookGroup) thin() bool {
	lo, hi := g.box()
	return min(hi[0]-lo[0], hi[1]-lo[1], hi[2]-lo[2]) < minHeadExtent-2*lookSpacing
}

// unitOf is v at length one.
func unitOf(v [3]float64) [3]float64 {
	length := math.Sqrt(dot3(v, v))
	return [3]float64{v[0] / length, v[1] / length, v[2] / length}
}

// placed reports whether p is a plane that can be read from: finite numbers,
// two directions at right angles, and a size.
func placed(p volume.Plane) bool {
	for _, v := range slices.Concat(p.Position[:], p.Orientation[:], p.PixelSpacing[:]) {
		if math.IsNaN(v) || math.Abs(v) > 1e5 {
			return false
		}
	}
	row, column := [3]float64(p.Orientation[:3]), [3]float64(p.Orientation[3:])
	return math.Abs(dot3(row, row)-1) < 0.01 && math.Abs(dot3(column, column)-1) < 0.01 && math.Abs(dot3(row, column)) < 0.01 &&
		p.PixelSpacing[0] > 0 && p.PixelSpacing[1] > 0 && p.Rows > 0 && p.Columns > 0
}

// box is the least and the greatest patient coordinates of the group.
func (g *lookGroup) box() (lo, hi [3]float64) {
	for a := range 3 {
		lo[a], hi[a] = math.Inf(1), math.Inf(-1)
	}
	for _, s := range g.slices {
		low, high := s.box()
		for a := range 3 {
			lo[a], hi[a] = min(lo[a], low[a]), max(hi[a], high[a])
		}
	}
	return lo, hi
}

// box is the least and the greatest patient coordinates of the slice.
func (s *lookSlice) box() (lo, hi [3]float64) {
	across := float64(s.plane.Columns-1) * s.plane.PixelSpacing[1]
	down := float64(s.plane.Rows-1) * s.plane.PixelSpacing[0]
	for a := range 3 {
		lo[a], hi[a] = math.Inf(1), math.Inf(-1)
		for _, c := range [4][2]float64{{0, 0}, {across, 0}, {0, down}, {across, down}} {
			v := s.plane.Position[a] + float64(c[0]*s.plane.Orientation[a]) + float64(c[1]*s.plane.Orientation[3+a])
			lo[a], hi[a] = min(lo[a], v), max(hi[a], v)
		}
	}
	return lo, hi
}

// thinned keeps slices about lookSpacing apart, so a thin one is not decoded
// for what its neighbor shows.
func thinned(all []*lookSlice) []*lookSlice {
	var out []*lookSlice
	for i, s := range all {
		if len(out) > 0 {
			last := out[len(out)-1].along
			if s.along-last < lookSpacing-0.1 && (i+1 == len(all) || all[i+1].along-last <= lookSpacing+1) {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// lookAt reads the group into a grid of lookSpacing whose axes are the
// patient's, from the top of the view down.
func (g *lookGroup) lookAt(ctx context.Context, reader *frames) (*grid, error) {
	lo, hi := g.box()
	lo[2] = max(lo[2], hi[2]-maxLook)
	var n [3]int
	for a := range 3 {
		if a < 2 && hi[a]-lo[a] > maxLook {
			return nil, refuse(ReasonMissingGeometry, "the images reach %.0f mm across; at most %g mm", hi[a]-lo[a], maxLook)
		}
		n[a] = int((hi[a]-lo[a])/lookSpacing) + 1
	}
	out, _ := newGrid(n, Affine{{lookSpacing, 0, 0, lo[0]}, {0, lookSpacing, 0, lo[1]}, {0, 0, lookSpacing, lo[2]}})
	var in []*lookSlice
	for _, s := range g.slices {
		if _, high := s.box(); high[2] >= lo[2] {
			in = append(in, s)
		}
	}
	in = thinned(in)
	if len(in) == 0 {
		return nil, nil
	}
	var plane []float32
	for _, s := range in {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		size := s.plane.Rows * s.plane.Columns
		if len(plane) != size {
			plane = make([]float32, size)
		}
		if err := reader.physical(s.source, s.index, plane, nil); err != nil {
			return nil, err
		}
		s.average(plane)
	}
	g.fill(out, in)
	return out, nil
}

// average keeps the means of the blocks of pixels about lookSpacing a side.
func (s *lookSlice) average(plane []float32) {
	size := [2]int{s.plane.Columns, s.plane.Rows}
	for a, spacing := range [2]float64{s.plane.PixelSpacing[1], s.plane.PixelSpacing[0]} {
		s.cell[a] = max(1, int(min(lookSpacing/spacing, float64(size[a]))))
		s.cells[a] = (size[a] + s.cell[a] - 1) / s.cell[a]
	}
	sums := make([]float64, s.cells[0]*s.cells[1])
	counts := make([]int32, len(sums))
	for j := range size[1] {
		base := j / s.cell[1] * s.cells[0]
		row := plane[j*size[0] : (j+1)*size[0]]
		for c := range s.cells[0] {
			block := row[c*s.cell[0] : min((c+1)*s.cell[0], size[0])]
			sum := 0.0
			for _, v := range block {
				sum += float64(v)
			}
			sums[base+c] += sum
			counts[base+c] += int32(len(block)) // #nosec G115 -- a block is a few pixels.
		}
	}
	s.values = make([]float32, len(sums))
	for at := range sums {
		s.values[at] = float32(sums[at] / float64(counts[at]))
	}
}

// fill gives every voxel of out the value of the slice nearest to it along
// the normal, and no value where no slice lies within slabReach or the voxel
// is beyond its edges.
func (g *lookGroup) fill(out *grid, in []*lookSlice) {
	const perMM = 2
	first := in[0].along - slabReach
	nearestAt := make([]int32, int((in[len(in)-1].along+slabReach-first)*perMM)+2)
	at := 0
	for b := range nearestAt {
		along := first + float64(b)/perMM
		for at+1 < len(in) && math.Abs(in[at+1].along-along) <= math.Abs(in[at].along-along) {
			at++
		}
		nearestAt[b] = int32(at) // #nosec G115 -- a series holds far fewer than 2³¹ slices.
		if math.Abs(in[at].along-along) > slabReach {
			nearestAt[b] = -1
		}
	}
	nan := float32(math.NaN())
	for k := range out.n[2] {
		for j := range out.n[1] {
			base := out.n[0] * (j + out.n[1]*k)
			for i := range out.n[0] {
				out.data[base+i] = nan
				p := out.toPatient.Apply([3]float64{float64(i), float64(j), float64(k)})
				b := (dot3(p, g.normal) - first) * perMM
				if !(b >= 0 && b < float64(len(nearestAt)-1)) {
					continue
				}
				if s := nearestAt[int(b+0.5)]; s >= 0 {
					out.data[base+i] = in[s].at(p)
				}
			}
		}
	}
}

// at is the slice's value nearest p, or NaN beyond its edges.
func (s *lookSlice) at(p [3]float64) float32 {
	d := [3]float64{p[0] - s.plane.Position[0], p[1] - s.plane.Position[1], p[2] - s.plane.Position[2]}
	u := dot3(d, [3]float64(s.plane.Orientation[:3]))/s.plane.PixelSpacing[1] + 0.5
	v := dot3(d, [3]float64(s.plane.Orientation[3:]))/s.plane.PixelSpacing[0] + 0.5
	if !(u >= 0 && v >= 0 && u < float64(s.plane.Columns) && v < float64(s.plane.Rows)) {
		return float32(math.NaN())
	}
	return s.values[int(u)/s.cell[0]+s.cells[0]*(int(v)/s.cell[1])]
}
