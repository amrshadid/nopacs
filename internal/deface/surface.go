// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"
)

// The fit is held against the head's own surface, without the mask: everything
// the mask and the judge of its result say is said where the fit puts the
// face, so neither sees a template that lies a centimeter off. The overlap of
// the two outlines (minHeadOverlap) is spread over the whole head and hardly
// falls for it: 0.92 at 10 mm, 0.89 at 15 mm. So the distance between the two
// surfaces is measured along lines, where the face is filled from and where a
// head differs least from another, and its median judged.
//
// The limits. On 13 public series (7 MR, T1 and T2, and 6 CT, of 12 people)
// with a good fit, and on the same with the fit moved afterwards:
//
//	                   as fitted      moved 10 mm     moved 20 mm
//	face behind        2.0 to 4.8     12.0 to 14.8    22.0 to 24.8
//	forehead behind    0.5 to 4.0     10.5 to 13.5    20.5 to 23.5
//	forehead ahead     none           6.5 to 9.5      16.5 to 19.5
//	top too high       at most 2.0    5.5 to 12.0     15.5 to 22.0
//	top too low        at most 4.5    8.0 to 14.5     18.0 to 24.5
//
// Each limit keeps at least 4 mm of room above the good heads. They are few:
// the limits are to be confirmed on several hundred open scans, and stand here
// alone so that a change of one is a change of a line.
//
// A head pitched by 15 degrees against the template is not told apart. The
// slope of the face against the template's was from -6.7 to 0 degrees as fitted
// and -3.8 to 1.2 pitched one way, and the forehead's distance less the lower
// face's from -11 to 1 mm and from -20 to -5: a receding chin, a beard and a
// heavy jaw look the same.
const (
	// maxFaceBehind is how far, in the template's millimeters, this head's
	// face may lie behind the template's (the median from the brow to the
	// lips): farther, and the mask ends in front of it. A beard, a tube or a
	// full face lie ahead of it, which the mask fills, and are not limited.
	maxFaceBehind = 10.0
	// maxForeheadBehind is the same of the forehead, which has no nose, beard
	// or jaw and differs least, and maxForeheadAhead how far it may lie ahead,
	// where the brain lies ahead of the clearance kept from the template's: a
	// bandage or a fringe of hair is there in a good head.
	maxForeheadBehind = 8.0
	maxForeheadAhead  = 13.0
	// maxTopOff is how far the top of the head may lie above or below the
	// template's. Braids and caps lie above it, in CT.
	maxTopOff = 12.0
)

// Where the surfaces are compared, in the template's coordinates (LPS,
// millimeters), and along which lines.
const (
	surfaceHalf       = 45.0
	faceLow, faceHigh = -70.0, 10.0
	browLow, browHigh = 10.0, 45.0
	topHalf           = 40.0
	topFront, topBack = -30.0, 60.0
	// surfaceStep is the distance between the lines, and surfaceSearch the step
	// along them.
	surfaceStep   = 5.0
	surfaceSearch = 0.5
	// surfaceEdge is how soon after a line comes into view the head is taken
	// for cut by the edge of the view: its surface there is not known.
	surfaceEdge = 2.0
	// minSurfaceShare is the share of the lines on which both surfaces have to
	// be known for the median to be judged: a field of view that cuts the top
	// of the head still holds its sides, where the lines graze it.
	minSurfaceShare = 0.15
)

// surfaces measures into out how far the surface of head, on the series'
// working grid g, lies from the template's under the fit m.
func surfaces(g *grid, head []bool, tpl *Template, m Affine, out *Measures) {
	out.FaceBehind, out.ForeheadBehind, out.TopAbove = math.NaN(), math.NaN(), math.NaN()
	toPatient, ok := m.inverse()
	if !ok {
		return
	}
	toGrid := toPatient.then(g.toIndex)
	tplHead := tpl.headOutline()
	// behind is how much later along the axis a the head begins than the
	// template's, over lines at the points from lo to hi of the other axes.
	behind := func(a int, from, to float64, lo, hi [3]float64) float64 {
		lo[a], hi[a] = from, from
		var all int
		var apart []float64
		for z := lo[2]; z <= hi[2]; z += surfaceStep {
			for y := lo[1]; y <= hi[1]; y += surfaceStep {
				for x := lo[0]; x <= hi[0]; x += surfaceStep {
					all++
					p := [3]float64{x, y, z}
					series, known := surfaceOn(g, head, toGrid, p, a, to)
					if !known {
						continue
					}
					if template, known := surfaceOn(tpl.intensity, tplHead, tpl.intensity.toIndex, p, a, to); known {
						apart = append(apart, series-template)
					}
				}
			}
		}
		if float64(len(apart)) < minSurfaceShare*float64(all) {
			return math.NaN()
		}
		slices.Sort(apart)
		return apart[len(apart)/2]
	}
	const before, beyond = -170.0, 170.0
	out.FaceBehind = behind(1, before, 10, [3]float64{-surfaceHalf, 0, faceLow}, [3]float64{surfaceHalf, 0, faceHigh})
	out.ForeheadBehind = behind(1, before, 10, [3]float64{-topHalf, 0, browLow}, [3]float64{topHalf, 0, browHigh})
	out.TopAbove = behind(2, beyond, 0, [3]float64{-topHalf, topFront, 0}, [3]float64{topHalf, topBack, 0})
}

// surfaceOn is where the line through p along the axis a, followed to the value
// to, first meets the mask in on the grid g, which toIndex carries a point to;
// false where it does not, or where the head begins at the edge of the view.
func surfaceOn(g *grid, in []bool, toIndex Affine, p [3]float64, a int, to float64) (float64, bool) {
	step := math.Copysign(surfaceSearch, to-p[a])
	seen := 0.0
	for ; (to-p[a])*step > 0; p[a] += step {
		at, known := g.at(toIndex.Apply(p))
		if !known {
			continue
		}
		if in[at] {
			return p[a], seen >= surfaceEdge
		}
		seen += surfaceSearch
	}
	return 0, false
}

// judgeSurface turns down a fit that lies off the head's own surface.
func judgeSurface(m Measures) *refusal {
	// A distance not known is NaN, and no comparison with it holds.
	switch {
	case m.FaceBehind > maxFaceBehind:
		return refuse(ReasonFitTooPoor, "the face lies %.1f mm behind the template's; at most %g", m.FaceBehind, maxFaceBehind)
	case m.ForeheadBehind > maxForeheadBehind:
		return refuse(ReasonFitTooPoor, "the forehead lies %.1f mm behind the template's; at most %g", m.ForeheadBehind, maxForeheadBehind)
	case m.ForeheadBehind < -maxForeheadAhead:
		return refuse(ReasonFitTooPoor, "the forehead lies %.1f mm ahead of the template's; at most %g", -m.ForeheadBehind, maxForeheadAhead)
	case math.Abs(m.TopAbove) > maxTopOff:
		return refuse(ReasonFitTooPoor, "the top of the head lies %.1f mm above the template's; at most %g either way", m.TopAbove, maxTopOff)
	}
	return nil
}
