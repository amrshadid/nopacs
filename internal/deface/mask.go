// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"github.com/amrshadid/go-dicom/dataset"
)

// faceShare is the share of a voxel, from the template's face layer, at and
// above which it is face: the layer holds the share of each 2 mm voxel the
// mask drawn at 1 mm covers, so one half is the mask's edge.
const faceShare = 0.5

// brainShare is the same for the template's brain layer.
const brainShare = 0.5

// headOutline is the template's head outline, found as a series' is, at
// the template's grid (true where head; false beyond its known block).
func (t *Template) headOutline() []bool {
	t.headOnce.Do(func() {
		t.head, _ = outline("MR", t.intensity)
	})
	return t.head
}

// overlaps measures, on the series' working grid, how well the placed
// template's outline matches the series' (HeadOverlap) and how well tissue
// matches within the face mask (FaceOverlap, FaceVoxels). seriesHead is the
// series' head outline on its working grid; m maps the series' patient
// coordinates to the template's.
func overlaps(h *head, seriesHead []bool, tpl *Template, m Affine, out *Measures) {
	tplHead := tpl.headOutline()
	toTemplate := h.working.toPatient.then(m).then(tpl.intensity.toIndex)
	// The fit is judged at the clearance of thin slices the gate's
	// thresholds were measured with, and over the face alone, whatever the
	// stack's slices fill.
	clearance := brainClearance(h.modality, 0)
	var both, series, template int
	var faceBoth, faceSeries, faceTemplate int
	n := h.working.n
	for at, inSeries := range seriesHead {
		q := toTemplate.Apply(indexOf(n, at))
		if _, known := tpl.intensity.trilinear(q); !known {
			// Beyond the template's grid, or where its intensity is not
			// known, there is no outline to compare with.
			continue
		}
		inTemplate := nearest(tpl.intensity, tplHead, q)
		if inSeries && inTemplate {
			both++
		}
		if inSeries {
			series++
		}
		if inTemplate {
			template++
		}
		if tpl.faceAt(q, clearance, false) {
			if inSeries && inTemplate {
				faceBoth++
			}
			if inSeries {
				faceSeries++
			}
			if inTemplate {
				faceTemplate++
			}
			out.FaceVoxels++
		}
	}
	out.HeadOverlap = dice(both, series, template)
	out.FaceOverlap = dice(faceBoth, faceSeries, faceTemplate)
}

// nearest is the mask's value at the voxel nearest q.
func nearest(g *grid, mask []bool, q [3]float64) bool {
	i, j, k := int(q[0]+0.5), int(q[1]+0.5), int(q[2]+0.5)
	if i < 0 || j < 0 || k < 0 || i >= g.n[0] || j >= g.n[1] || k >= g.n[2] {
		return false
	}
	return mask[i+g.n[0]*(j+g.n[1]*k)]
}

// dice is 2|A∩B| / (|A| + |B|), and 1 when both are empty.
func dice(both, a, b int) float64 {
	if a+b == 0 {
		return 1
	}
	return 2 * float64(both) / float64(a+b)
}

// maskInView is the share of the template's face (mask voxels where the
// template's head is) that falls inside the series' field of view, once
// mapped by inverse, the map from the template's patient coordinates to the
// series' stack pixels.
func maskInView(h *head, tpl *Template, inverse Affine) float64 {
	tplHead := tpl.headOutline()
	distance := tpl.clearance().data
	clearance := brainClearance(h.modality, 0)
	toStack := tpl.face.toPatient.then(inverse)
	var face, inView int
	n := tpl.face.n
	cols, rows, slices := float64(h.volume.Columns), float64(h.volume.Rows), float64(len(h.volume.Frames))
	for at, share := range tpl.face.data {
		if float64(share) < faceShare || float64(distance[at]) < clearance || !tplHead[at] {
			continue
		}
		face++
		p := toStack.Apply(indexOf(n, at))
		if p[0] >= -0.5 && p[1] >= -0.5 && p[2] >= -0.5 && p[0] < cols-0.5 && p[1] < rows-0.5 && p[2] < slices-0.5 {
			inView++
		}
	}
	if face == 0 {
		return 0
	}
	return float64(inView) / float64(face)
}

// frameMask is the runs of one frame's pixels that the face mask covers (the
// drawn mask, with the ears grown when thick, less what lies within
// clearance millimeters of the template's brain, Template.faceAt), and the
// counts of masked pixels and of those in the template's brain. toTemplate
// maps a pixel of the stack to the template's voxel indexes.
func frameMask(tpl *Template, toTemplate Affine, clearance float64, thick bool, slice, rows, cols int) (
	runs []dataset.PixelRun, masked, inBrain int64) {
	step := [3]float64{toTemplate[0][0], toTemplate[1][0], toTemplate[2][0]}
	for j := range rows {
		q := toTemplate.Apply([3]float64{0, float64(j), float64(slice)})
		start := -1
		for i := range cols {
			if tpl.faceAt(q, clearance, thick) {
				masked++
				if brain, _ := tpl.brain.read(q); brain >= brainShare {
					inBrain++
				}
				if start < 0 {
					start = i
				}
			} else if start >= 0 {
				runs = append(runs, dataset.PixelRun{Y: j, X: start, Length: i - start})
				start = -1
			}
			q[0] += step[0]
			q[1] += step[1]
			q[2] += step[2]
		}
		if start >= 0 {
			runs = append(runs, dataset.PixelRun{Y: j, X: start, Length: cols - start})
		}
	}
	return runs, masked, inBrain
}

// changedIn counts the pixels of runs that hold another value than fill in
// stored, a frame's stored values in rows of cols.
func changedIn(runs []dataset.PixelRun, stored []int64, cols int, fill int64) int64 {
	var changed int64
	for _, run := range runs {
		at := run.Y*cols + run.X
		for _, v := range stored[at : at+run.Length] {
			if v != fill {
				changed++
			}
		}
	}
	return changed
}
