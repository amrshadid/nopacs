// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"
)

// How tissue is told from the background of an MR volume. In nearly every MR
// image the background is the darkest thing in it, and tissue is what lies
// above a threshold. The exception is an image made as a ratio of two others
// (the uniform image of an MP2RAGE: Marques et al., NeuroImage 49, 2010):
// where there is no signal the ratio is noise about the middle of the range,
// brighter than the fluid and as bright as gray matter, so a threshold calls
// the whole field of view tissue. There, tissue is what departs from the
// background either way.
const (
	// edgeDepth is how many voxels of the 2 mm grid from two of its sides a
	// voxel may lie to belong to an edge of the volume. A head or a neck
	// reaches the sides of a tight field of view, not the edges where two of
	// them meet, so the edges show the background.
	edgeDepth = 3
	// departure is how many standard deviations of the background a voxel has
	// to lie from its level to be tissue.
	departure = 3.0
	// madToDeviation turns the median absolute deviation of normally
	// distributed values into their standard deviation.
	madToDeviation = 1.4826
)

// tissueOf is the voxels of g, a series of the modality given or the template
// ("MR"), that are tissue, and whether the background lies among its values.
func tissueOf(modality string, g *grid) ([]bool, bool) {
	if modality == "CT" {
		return above(g, ctTissueHU), false
	}
	threshold := tissueThreshold(g)
	if level, deviation, ok := background(g); ok && level > threshold {
		return departing(g, level, departure*deviation), true
	}
	return above(g, threshold), false
}

// outline is the head in g, a series of the modality given or the template
// ("MR"), and whether the background of g lies among its tissue's values.
func outline(modality string, g *grid) ([]bool, bool) {
	tissue, among := tissueOf(modality, g)
	if modality == "CT" {
		return headMask(g, tissue), among
	}
	// The scalp over the dark skull is thinner than what the opening cuts
	// off. Within a slice it closes around the skull and the brain, so filled
	// first it stays. In CT the skull is tissue and nothing is cut, while a
	// head holder closed around air would be filled.
	return headMask(g, fillPlaneHoles(g.n, tissue)), among
}

// above is the voxels of g with a value of at least threshold; one whose
// value is not known is not among them.
func above(g *grid, threshold float64) []bool {
	out := make([]bool, len(g.data))
	for at, v := range g.data {
		out[at] = float64(v) >= threshold
	}
	return out
}

// departing is the voxels of g whose value lies more than by from level. The
// blank part of g is background too, with the voxels around it, which the
// averaging to the working grid mixed with it.
func departing(g *grid, level, by float64) []bool {
	empty := grow(g.n, grow(g.n, blank(g)))
	out := make([]bool, len(g.data))
	for at, v := range g.data {
		out[at] = !empty[at] && math.Abs(float64(v)-level) > by
	}
	return out
}

// blank is the voxels of g that hold its lowest value, as every neighbor of
// theirs does: what a scanner, a resampling or an earlier removal of the face
// filled, and not what was measured.
func blank(g *grid) []bool {
	lowest := float32(math.Inf(1))
	for _, v := range g.data {
		if v < lowest {
			lowest = v
		}
	}
	lows := make([]bool, len(g.data))
	for at, v := range g.data {
		lows[at] = v == lowest
	}
	return erode(g.n, lows)
}

// background is the median and the standard deviation, robustly estimated, of
// what was measured along the edges of g; false when most of the edges is
// blank, or not known.
func background(g *grid) (level, deviation float64, ok bool) {
	lowest := float32(math.Inf(1))
	for _, v := range g.data {
		if v < lowest {
			lowest = v
		}
	}
	var values []float64
	edges := 0
	for at, v := range g.data {
		q, near := indexOf(g.n, at), 0
		for a := range 3 {
			if int(q[a]) < edgeDepth || int(q[a]) >= g.n[a]-edgeDepth {
				near++
			}
		}
		if near < 2 {
			continue
		}
		edges++
		if !math.IsNaN(float64(v)) && v != lowest {
			values = append(values, float64(v))
		}
	}
	if len(values) == 0 || 2*len(values) < edges {
		return 0, 0, false
	}
	slices.Sort(values)
	level = values[len(values)/2]
	for i, v := range values {
		values[i] = math.Abs(v - level)
	}
	slices.Sort(values)
	return level, madToDeviation * values[len(values)/2], true
}

// airOutside is g with the value air in every voxel outside head: a
// background of noise among the tissue's values would share its bins of the
// histogram and hide the head from the fit.
func airOutside(g *grid, head []bool, air float64) *grid {
	out := *g
	out.data = slices.Clone(g.data)
	for at := range out.data {
		if !head[at] && !math.IsNaN(float64(out.data[at])) {
			out.data[at] = float32(air)
		}
	}
	return &out
}
