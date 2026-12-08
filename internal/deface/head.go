// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// The head's outline is found the same way in a series and in the template,
// so the two can be compared whatever the modality: tissue is what lies
// above tissueThreshold, thin things (a CT table, a head holder's straps,
// noise) are cut off by an opening, the largest piece is kept, and the holes
// inside it (the skull and sinuses, dark in T1) are filled, in each slice
// along each axis and then whole (fillPlaneHoles says why).
//
// CT is the exception to the threshold, not to the rest: its values are
// Hounsfield units (PS3.3 C.8.2.1.1.4), so air and tissue are known without
// looking at the volume (ctTissueHU).
const (
	// openingVoxels is how far the opening erodes and grows back, in voxels
	// of the 2 mm grid: 4 mm cuts a table or a strap from the head and keeps
	// the head.
	openingVoxels = 2
	// vertexMinVoxels is how many head voxels of 2 mm a plane across the top
	// of the head has to hold to be called its top: about 1.2 cm², so a few
	// voxels of noise above the head are not.
	vertexMinVoxels = 30
	// anchorDepth is how far below the top of the head the anchor lies, in
	// millimeters: about where the middle of an adult brain is, so the start
	// rotates the head about its middle and not its top.
	anchorDepth = 75.0
	// anchorSlab is how deep a slab from the top of the head the anchor's
	// left-right and front-back place is the center of: the cranium, not the
	// neck or shoulders a field of view may hold.
	anchorSlab = 80.0
	// tissueShare is how far up the robust range tissue begins.
	tissueShare = 0.1
	// ctTissueHU is the CT value, in Hounsfield units, above which a voxel
	// is tissue: halfway between air (-1000) and fat (about -100). A
	// threshold taken from the volume's own range fails on CT: the pixels
	// outside the reconstructed circle hold a padding value far below air
	// (-2000 stored, -3024 HU, in common scanners), which becomes the low
	// end of the range and puts the threshold below air, so the whole
	// circle reads as head.
	ctTissueHU = -500.0
)

// seriesThreshold is the value above which a series of the modality given,
// on the grid g, holds tissue.
func seriesThreshold(modality string, g *grid) float64 {
	if modality == "CT" {
		return ctTissueHU
	}
	return tissueThreshold(g)
}

// tissueThreshold is the value above which g holds tissue: a tenth of the
// way from its 2nd to its 98th percentile (the robust range of Smith's brain
// extraction method, Hum. Brain Mapp. 17, 2002). Background
// fills much of a field of view and the brightest tissue little, so the two
// percentiles are air and bright tissue whatever the MR contrast: the
// threshold sits just above air in T1, where Otsu's split falls between
// gray and white matter.
func tissueThreshold(g *grid) float64 {
	lo, hi := percentiles(g, 0.02, 0.98)
	return lo + tissueShare*(hi-lo)
}

// headMask is the head in g: see the constants above. A voxel whose value is
// not known is not head.
func headMask(g *grid, threshold float64) []bool {
	n := len(g.data)
	tissue := make([]bool, n)
	for at, v := range g.data {
		tissue[at] = float64(v) >= threshold
	}
	opened := tissue
	for range openingVoxels {
		opened = erode(g.n, opened)
	}
	opened = largestPiece(g.n, opened)
	for range openingVoxels {
		opened = grow(g.n, opened)
	}
	for at := range opened {
		opened[at] = opened[at] && tissue[at]
	}
	// The largest piece again: growing back can reach tissue the opening
	// had cut away only where it touches the head.
	head := largestPiece(g.n, opened)
	return fillHoles(g.n, fillPlaneHoles(g.n, head))
}

// neighbors calls f with each of the six face neighbors of voxel at.
func neighbors(n [3]int, at int, f func(int)) {
	i := at % n[0]
	j := (at / n[0]) % n[1]
	k := at / (n[0] * n[1])
	if i > 0 {
		f(at - 1)
	}
	if i < n[0]-1 {
		f(at + 1)
	}
	if j > 0 {
		f(at - n[0])
	}
	if j < n[1]-1 {
		f(at + n[0])
	}
	if k > 0 {
		f(at - n[0]*n[1])
	}
	if k < n[2]-1 {
		f(at + n[0]*n[1])
	}
}

// erode clears every voxel with a clear face neighbor or on the grid's edge.
func erode(n [3]int, in []bool) []bool {
	out := make([]bool, len(in))
	for at, set := range in {
		if !set {
			continue
		}
		keep := true
		count := 0
		neighbors(n, at, func(b int) {
			count++
			if !in[b] {
				keep = false
			}
		})
		out[at] = keep && count == 6
	}
	return out
}

// grow sets every voxel with a set face neighbor.
func grow(n [3]int, in []bool) []bool {
	out := make([]bool, len(in))
	for at, set := range in {
		if set {
			out[at] = true
			neighbors(n, at, func(b int) { out[b] = true })
		}
	}
	return out
}

// largestPiece keeps the largest set of voxels joined by faces; of two of
// one size, the one found first in index order.
func largestPiece(n [3]int, in []bool) []bool {
	label := make([]int32, len(in))
	var sizes []int
	queue := make([]int, 0, 1024)
	for start, set := range in {
		if !set || label[start] != 0 {
			continue
		}
		id := int32(len(sizes) + 1) // #nosec G115 -- fewer pieces than voxels, and a grid holds fewer than 2³¹ (maxVoxels).
		label[start] = id
		queue = append(queue[:0], start)
		size := 0
		for len(queue) > 0 {
			at := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			size++
			neighbors(n, at, func(b int) {
				if in[b] && label[b] == 0 {
					label[b] = id
					queue = append(queue, b)
				}
			})
		}
		sizes = append(sizes, size)
	}
	out := make([]bool, len(in))
	if len(sizes) == 0 {
		return out
	}
	best := 0
	for id, size := range sizes {
		if size > sizes[best] {
			best = id
		}
	}
	for at, l := range label {
		out[at] = l == int32(best+1)
	}
	return out
}

// fillHoles sets every voxel that cannot be reached from the grid's edge
// without crossing a set one.
func fillHoles(n [3]int, in []bool) []bool {
	outside := make([]bool, len(in))
	queue := make([]int, 0, 1024)
	for at, set := range in {
		i := at % n[0]
		j := (at / n[0]) % n[1]
		k := at / (n[0] * n[1])
		edge := i == 0 || j == 0 || k == 0 || i == n[0]-1 || j == n[1]-1 || k == n[2]-1
		if edge && !set {
			outside[at] = true
			queue = append(queue, at)
		}
	}
	for len(queue) > 0 {
		at := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		neighbors(n, at, func(b int) {
			if !in[b] && !outside[b] {
				outside[b] = true
				queue = append(queue, b)
			}
		})
	}
	out := make([]bool, len(in))
	for at := range out {
		out[at] = !outside[at]
	}
	return out
}

// fillPlaneHoles sets every voxel that, in a plane across one of the
// grid's axes, cannot be reached from that plane's edge without crossing a
// set one: the holes of each slice, along all three axes. In three
// dimensions the skull and the space around the brain, both dark in MR, are
// joined to the air outside through the sinuses and the nose, so fillHoles
// alone leaves them out and the outline holds the scalp and the brain with
// a gap between them; within a slice above the face the scalp closes around
// them.
func fillPlaneHoles(n [3]int, in []bool) []bool {
	out := append([]bool(nil), in...)
	stride := [3]int{1, n[0], n[0] * n[1]}
	for normal := range 3 {
		a, b := (normal+1)%3, (normal+2)%3
		outside := make([]bool, n[a]*n[b])
		queue := make([]int, 0, 1024)
		for s := range n[normal] {
			clear(outside)
			queue = queue[:0]
			at := func(u, v int) int { return s*stride[normal] + u*stride[a] + v*stride[b] }
			for u := range n[a] {
				for v := range n[b] {
					if (u == 0 || v == 0 || u == n[a]-1 || v == n[b]-1) && !in[at(u, v)] {
						outside[u+n[a]*v] = true
						queue = append(queue, u+n[a]*v)
					}
				}
			}
			for len(queue) > 0 {
				c := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				u, v := c%n[a], c/n[a]
				for _, d := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
					uu, vv := u+d[0], v+d[1]
					if uu < 0 || vv < 0 || uu >= n[a] || vv >= n[b] {
						continue
					}
					if c2 := uu + n[a]*vv; !outside[c2] && !in[at(uu, vv)] {
						outside[c2] = true
						queue = append(queue, c2)
					}
				}
			}
			for u := range n[a] {
				for v := range n[b] {
					if !outside[u+n[a]*v] {
						out[at(u, v)] = true
					}
				}
			}
		}
	}
	return out
}

// anchorOf is the point of g's head that the start of the fit matches to
// the template's: anchorDepth below the top of the head, at the center of
// the cranium's slab. The top is the highest plane along the patient's
// superior axis, in 2 mm steps, that holds vertexMinVoxels head voxels.
// False when the head is too small to have one.
func anchorOf(g *grid, head []bool) ([3]float64, bool) {
	planes := map[int]int{}
	top := math.MinInt
	for at, set := range head {
		if !set {
			continue
		}
		z := int(math.Floor(g.toPatient.Apply(indexOf(g.n, at))[2] / 2))
		planes[z]++
	}
	for z, count := range planes {
		if count >= vertexMinVoxels && z > top {
			top = z
		}
	}
	if top == math.MinInt {
		return [3]float64{}, false
	}
	vertex := float64(top+1) * 2
	var sx, sy float64
	var count int
	for at, set := range head {
		if !set {
			continue
		}
		p := g.toPatient.Apply(indexOf(g.n, at))
		if p[2] >= vertex-anchorSlab && p[2] <= vertex {
			sx += p[0]
			sy += p[1]
			count++
		}
	}
	if count == 0 {
		return [3]float64{}, false
	}
	return [3]float64{sx / float64(count), sy / float64(count), vertex - anchorDepth}, true
}

// indexOf is the voxel index of position at in a grid of n.
func indexOf(n [3]int, at int) [3]float64 {
	return [3]float64{float64(at % n[0]), float64((at / n[0]) % n[1]), float64(at / (n[0] * n[1]))}
}
