// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"

	"github.com/amrshadid/go-dicom/dataset"
)

// The result is judged, and not the fit alone: what the edits leave of the
// head is looked at on the working grid before the series counts as defaced.
//
//   - No piece cut from the head stays beside it (SideLeft): the rim of an ear
//     that reaches beyond the mask's. What holds or covers a head (a table, a
//     head holder, a pillow, a collar) is larger, or was not cut from what was
//     filled, or lies elsewhere.
//   - No piece of an MR stays at the back edge of the image opposite a face
//     the front edge cuts (FoldLeft): in the direction of the phase encoding,
//     what lies beyond the field of view is drawn at its other side, so the
//     tip of a nose comes to lie behind the head.
//   - The front of the head moved back at the nose, the lips and the chin
//     (Moved): a part of this head's face that lies behind the mask is seen.
//
// All of it is measured where the fit puts the face, so a fit that is wrong as
// a whole carries the judge along with the mask. Whether the fit lies on the
// head's own surface is judged before, without the mask (judgeSurface).
//
// The tissue just behind the mask is not judged: in a head defaced well the
// cut itself lies there, all over the face, and nothing in it tells the
// cheek that is rightly left from one left by a mask a centimeter off.
//
// What lies elsewhere in the volume is not judged either: a neck, a trunk or
// an arm is no leftover of a face.

// Where the judge looks, in the template's coordinates (LPS, millimeters).
const (
	// sideFrom is how far from the middle a piece beside the head lies.
	sideFrom = 66.0
	// earFront and earBack, earLow and earHigh bound the middle of a piece
	// that is an ear's: the mask's ear lies from -5 to 50 and -55 to 5.
	earFront, earBack = -35.0, 85.0
	earLow, earHigh   = -85.0, 40.0
	// maxEarPiece is the longest an ear's piece is along any axis: an ear is
	// about 65 mm high. A head holder's side is longer.
	maxEarPiece = 80.0
	// minCutShare is the share of a piece's voxels that lie at the cut, beside
	// tissue that was filled: a rim a few millimeters wide has a fifth or more
	// of them there. A cloth around the head crosses the cut at its end alone:
	// 5 in 100 on the public scan that has one.
	minCutShare = 0.15
	// standsFrom is how far from the middle an ear stands clear of the head.
	// What was filled out there and the piece left of it are one thing, and
	// more than maxEar of it, in cubic millimeters, is no ear (which has 5 to
	// 10 cubic centimeters) but a pad or a hand beside it.
	standsFrom = 88.0
	maxEar     = 25000.0
	// foldHalf, foldLow and foldHigh bound the columns in which a face that
	// the front edge cuts is looked for behind the head.
	foldHalf          = 40.0
	foldLow, foldHigh = -115.0, 15.0
)

const (
	// filledShare is the share of a working voxel's pixels that have to be
	// filled for its tissue to count as gone.
	filledShare = 0.5
	// maxSideLeft and maxFoldLeft are the most, in cubic millimeters, a piece
	// beside the head and one behind it may hold: a third of a cubic
	// centimeter, a rim of an ear 3 mm wide and 3 cm long. A volume, and not a
	// count of voxels: those of a thick slice hold more each.
	maxSideLeft = 320.0
	maxFoldLeft = 320.0
	// fleshHU is the least CT value, in Hounsfield units, of a solid voxel of a
	// piece beside the head: one mostly of tissue. The sheets and cloths laid
	// around a head are thinner than a voxel, and blend with air to less. In
	// MR a solid voxel is half as bright as what the piece was cut from.
	fleshHU = -300.0
)

// landmark is a part of the face whose surface has to move back.
type landmark struct {
	name string
	// half is how far from the middle it reaches, and low and high its
	// heights, in the template's millimeters.
	half, low, high float64
	// least is how far its surface has to move, in the template's millimeters.
	least float64
}

// landmarks are the nose, the lips and the chin.
var landmarks = [3]landmark{
	{"nose", 8, -50, -38, 10},
	{"lips", 20, -76, -58, 25},
	{"chin", 16, -112, -88, 25},
}

const (
	// rayStep is the distance between the lines along which a surface is
	// looked for, and raySearch the step along them, in millimeters.
	rayStep   = 4.0
	raySearch = 1.0
	// rayTo is where a line ends; it begins at the front of the template's
	// grid, where the mask does. What lies before that, as a tube may, is no
	// face.
	rayTo = 60.0
	// minRayShare is the share of a landmark's lines that have to be judged:
	// fewer, and the field of view holds no such part.
	minRayShare = 0.3
	// minBehindShare is the same with the lines on which tissue begins behind
	// the mask: an open mouth has such lines too, and where the slices end at
	// the lips it may be most of what is in view.
	minBehindShare = 0.5
	// minRaySeen is how much of a line within the mask, in millimeters, the
	// field of view has to hold for tissue met behind the mask to say that the
	// surface there did not move: on a line that enters the view behind the
	// face, it says nothing.
	minRaySeen = 30.0
)

// notInView is Moved of a landmark the field of view does not hold.
const notInView = -1

// residue measures into out what edits leave of the face of h, whose fit to
// the template is m. Only the working grid is read, which may hold a part of
// the stack alone, with what is not of the head not known (NaN).
func residue(h *head, head []bool, tpl *Template, m Affine, edits []Edit, out *Measures) {
	g := h.working
	before, _ := tissueOf(h.modality, g)
	lines := linesOf(h)
	gone := filled(h, edits, lines)
	toTemplate := g.toPatient.then(m)
	out.SideLeft, out.FoldLeft = leftovers(h, before, gone, toTemplate, lines, func(p [3]float64) bool {
		return tpl.fromBrain(tpl.face.toIndex.Apply(p)) < out.Clearance
	})
	out.Moved = moved(g, head, gone, tpl, toTemplate, out.Clearance, h.depth > thickSlice)
}

// gridLines are, for each axis of a stack, the working grid's index each of
// its pixels falls in, -1 for one the grid does not hold.
type gridLines [3][]int

// linesOf are the gridLines of h. The working grid's axes are the stack's:
// it is the stack, or a part of it, averaged.
func linesOf(h *head) gridLines {
	size := [3]int{h.volume.Columns, h.volume.Rows, len(h.volume.Frames)}
	toGrid := h.toPatient.then(h.working.toIndex)
	var out gridLines
	for a := range 3 {
		out[a] = make([]int, size[a])
		step := toGrid[a][a]
		for i := range out[a] {
			// A cell's index is that of its middle; its first pixel's is less by
			// half a cell but half a pixel. The last term is for the rounding.
			t := math.Floor(float64(step*float64(i)) + toGrid[a][3] + 0.5 - float64(step/2) + 1e-6)
			out[a][i] = -1
			if t >= 0 && t < float64(h.working.n[a]) {
				out[a][i] = int(t)
			}
		}
	}
	return out
}

// filled is the voxels of the working grid of whose pixels edits fill at least
// filledShare. They are counted a plane at a time: the frames are in the
// stack's order.
func filled(h *head, edits []Edit, lines gridLines) []bool {
	type frameOf struct{ source, index int }
	runs := map[frameOf][]dataset.PixelRun{}
	for _, e := range edits {
		for _, mask := range e.Masks {
			at := frameOf{e.Source, mask.Frame}
			runs[at] = append(runs[at], mask.Runs...)
		}
	}
	n := h.working.n
	var pixels [3][]float32
	for a := range 3 {
		pixels[a] = make([]float32, n[a])
		for _, cell := range lines[a] {
			if cell >= 0 {
				pixels[a][cell]++
			}
		}
	}
	out := make([]bool, len(h.working.data))
	plane := make([]float32, n[0]*n[1])
	for k, frame := range h.volume.Frames {
		ck := lines[2][k]
		if ck < 0 {
			continue
		}
		for _, run := range runs[frameOf{frame.Source, frame.Index}] {
			cj := lines[1][run.Y]
			if cj < 0 {
				continue
			}
			row := plane[n[0]*cj : n[0]*(cj+1)]
			for _, ci := range lines[0][run.X : run.X+run.Length] {
				if ci >= 0 {
					row[ci]++
				}
			}
		}
		if k+1 < len(lines[2]) && lines[2][k+1] == ck {
			continue
		}
		for at, count := range plane {
			if count > 0 {
				out[at+len(plane)*ck] = count >= filledShare*pixels[0][at%n[0]]*pixels[1][at/n[0]]*pixels[2][ck]
				plane[at] = 0
			}
		}
	}
	return out
}

// moved is, for each of the landmarks, how far back the front of the head
// lies once its voxels are gone, in the template's millimeters: the median of
// its lines. A line on which the head begins behind the mask, with the mask in
// view, did not move; one that meets no tissue, or comes into view behind the
// face, is not judged.
func moved(g *grid, head, gone []bool, tpl *Template, toTemplate Affine, clearance float64, thick bool) [3]float64 {
	out := [3]float64{notInView, notInView, notInView}
	toGrid, ok := toTemplate.inverse()
	if !ok {
		return out
	}
	front := tpl.front()
	for l, mark := range landmarks {
		var all, behind int
		var steps []float64
		for z := mark.low; z <= mark.high; z += rayStep {
			for x := -mark.half; x <= mark.half; x += rayStep {
				all++
				first, seen := math.Inf(1), 0.0
				for y := front; y <= rayTo; y += raySearch {
					at, known := g.at(toGrid.Apply([3]float64{x, y, z}))
					if !known {
						continue
					}
					within := math.IsInf(first, 1) && tpl.faceAt(tpl.face.toIndex.Apply([3]float64{x, y, z}), clearance, thick)
					if within {
						seen += raySearch
					}
					if !head[at] {
						continue
					}
					if math.IsInf(first, 1) {
						first = y
						if !within {
							if seen >= minRaySeen {
								behind++
							}
							break
						}
					}
					if !gone[at] {
						steps = append(steps, y-first)
						break
					}
				}
			}
		}
		if float64(len(steps)+behind) >= minBehindShare*float64(all) {
			steps = append(steps, make([]float64, behind)...)
		}
		if float64(len(steps)) >= minRayShare*float64(all) {
			slices.Sort(steps)
			out[l] = steps[len(steps)/2]
		}
	}
	return out
}

// judgeResidue turns down a result that leaves a part of the face.
func judgeResidue(m Measures) *refusal {
	if m.SideLeft > maxSideLeft {
		return refuse(ReasonFaceLeft, "a piece of %.0f mm³ stays beside the head, cut from an ear; at most %g", m.SideLeft, maxSideLeft)
	}
	if m.FoldLeft > maxFoldLeft {
		return refuse(ReasonFaceLeft, "a piece of %.0f mm³ stays at the back edge of the image, opposite a face the front edge cuts; at most %g",
			m.FoldLeft, maxFoldLeft)
	}
	for l, mark := range landmarks {
		if d := m.Moved[l]; d != notInView && d < mark.least {
			return refuse(ReasonFaceLeft, "the surface at the %s moved back by %.0f mm; at least %g", mark.name, d, mark.least)
		}
	}
	return nil
}
