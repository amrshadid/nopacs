// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// How far from the template's brain, in the template's millimeters, the
// nearest point of a voxel of the face mask has to lie for the voxel to be
// filled. The mask is drawn 6 mm clear of the brain, but an affine fit of an
// average head is not that close everywhere: at the frontal pole and above
// the ears a real brain lies beyond where the fitted template puts it, as
// measured against outside brain masks of public head scans (which reach
// the inner table of the skull).
//
// The two modalities differ. In MR the fit follows the brain's own contrast
// (gray matter, white matter, the fluid around them), and a real brain lay
// at most 7 mm beyond the template's. In CT the brain is nearly one value,
// so the fit follows the skull and the scalp, and the brain within them is
// placed less closely: up to 11 mm, in a swollen brain. Each clearance keeps
// about 2 to 3 mm more than that. A larger one gives up more than it needs:
// the clearance spares the brow and the upper rim of the orbits next to the
// brain, and at 12 to 13 mm in MR what was left standing there was enough
// for a face detector to find a face in a rendering of the defaced head.
//
// A CT of thick slices is fitted less closely still: each slice averages
// what lies along its thickness, and the skull and scalp the fit follows lose
// their edge across slices. On 5 mm slices a real brain needed 14.1 mm, where
// 12 mm and the voxel's reach (voxelReach, 2.9 mm there) gave 14.9: too
// narrow a spare. The CT clearance grows by brainClearanceCTPerMM for each
// millimeter of a slice's depth (the distance between slices, or the
// slices' median thickness when more; sliceDepth) beyond brainClearanceCTFrom, so
// 13.7 mm on 5 mm slices, 16.6 with the reach: 2.5 mm to spare, about what
// MR keeps.
// More gives up the face: at 15 mm (17.9 with the reach) on 5 mm slices, and
// at 13.5 mm on 3 mm slices, enough of the brow and the rims of the orbits
// stayed for a face detector to find a face in a rendering of the defaced
// head. Up to 3 mm it stays 12 mm: on 3 mm slices that left the brain
// whole, and on thin slices 11.0 mm was the most a brain needed.
const (
	brainClearanceMR      = 9.0
	brainClearanceCT      = 12.0
	brainClearanceCTPerMM = 0.85
	brainClearanceCTFrom  = 3.0
)

// thickSlice is the depth of a slice (sliceDepth), in millimeters, beyond
// which a stack's slices are thick: a voxel then reaches far enough along the stack
// that an ear's rim beyond the mask's ear box fills voxels whose centers are
// outside it, and the template's ear layer for thick slices is used.
const thickSlice = 2.5

// brainClearance is the clearance for a series of the modality given whose
// slices reach depth millimeters along the stack (sliceDepth).
func brainClearance(modality string, depth float64) float64 {
	if modality == "CT" {
		return brainClearanceCT + brainClearanceCTPerMM*max(0, depth-brainClearanceCTFrom)
	}
	return brainClearanceMR
}

// clearance is the distance of each of the template's voxels from its
// brain (brain share at least brainShare), in millimeters on its grid, 0 in
// the brain; found once.
func (t *Template) clearance() *grid {
	t.clearOnce.Do(func() {
		g, _ := newGrid(t.brain.n, t.brain.toPatient)
		brain := make([]bool, len(t.brain.data))
		for at, share := range t.brain.data {
			brain[at] = share >= brainShare
		}
		distanceTransform(g.n, g.spacing(), brain, g.data)
		t.clear = g
	})
	return t.clear
}

// faceAt reports whether the template's voxel index q is face to be
// filled: the mask's share there at least faceShare (or, for a stack of
// thick slices, the share of the ears grown for them), and at least
// clearance millimeters from the brain. The ears are filled with the face
// under the Clean Recognizable Visual Features option (PS3.15 E.3.2): a
// rendering of the head's surface draws an ear's shape as it draws the face's.
//
// To either side of the template's grid the ears go on (earBeside): the grid
// ends where an average head does, and an ear may stand out farther. The
// distance from the brain is then that of the grid's edge beside it.
func (t *Template) faceAt(q [3]float64, clearance float64, thick bool) bool {
	if last := float64(t.face.n[0] - 1); q[0] < 0 || q[0] > last {
		if !earBeside(t.face.toPatient.Apply(q), thick) {
			return false
		}
	} else {
		face, _ := t.face.read(q)
		if face < faceShare && thick && t.thickEars != nil {
			face, _ = t.thickEars.read(q)
		}
		if face < faceShare {
			return false
		}
	}
	return t.fromBrain(q) >= clearance
}

// fromBrain is how far the template's voxel index q lies from its brain, in
// millimeters; beside the grid, that of the grid's edge.
func (t *Template) fromBrain(q [3]float64) float64 {
	q[0] = math.Max(0, math.Min(float64(t.face.n[0]-1), q[0]))
	d, _ := t.clearance().read(q)
	return d
}

// front is the template's front-to-back coordinate at the front of its grid.
func (t *Template) front() float64 {
	n := t.face.n
	a, b := t.face.toPatient.Apply([3]float64{}), t.face.toPatient.Apply([3]float64{0, float64(n[1] - 1), 0})
	return math.Min(a[1], b[1])
}

// The box of the mask's ears beyond the sides of the template's grid, in the
// template's coordinates (LPS, millimeters): the one the mask is drawn with
// (EAR_Y, EAR_Z and EAR_GROW_THICK of
// scripts/lib/nopacs_scripts/defacetemplate.py).
// Nothing else of the mask goes on there: an arm beside the head, a shoulder
// and a hand lie in front of the face's plane too, and are no part of a face.
const (
	earBoxFront, earBoxBack = -5.0, 50.0
	earBoxLow, earBoxHigh   = -55.0, 5.0
	earBoxGrow              = 10.0
	// earReach is how far from the middle it goes: 26 mm beyond the grid. An
	// ear stands out from the head by 15 to 25 mm, and the sides of the
	// template's head end at about 80.
	earReach = 122.0
)

// earBeside reports whether p, beyond the sides of the template's grid, lies in
// the box of the ears, grown when the stack's slices are thick.
func earBeside(p [3]float64, thick bool) bool {
	grow := 0.0
	if thick {
		grow = earBoxGrow
	}
	return math.Abs(p[0]) <= earReach && p[1] >= earBoxFront-grow && p[1] <= earBoxBack+grow &&
		p[2] >= earBoxLow-grow && p[2] <= earBoxHigh+grow
}

// voxelReach is how far, in the template's millimeters, the farthest point
// of a voxel of the stack lies from its center, once toTemplate (a stack
// pixel to the template's voxel indexes) carries it: half the longest
// diagonal of the box. A voxel is filled whole while only its center is
// tested, and a thick slice's voxel holds what lies up to half its
// thickness away (the brain's edge, in a 5 mm CT slice, 2.5 mm above or
// below its center), so the clearance from the brain is kept from the
// voxel's nearest point, not its center.
func voxelReach(toTemplate Affine, templateSpacing [3]float64) float64 {
	var reach float64
	for _, s := range [4][3]float64{{1, 1, 1}, {1, 1, -1}, {1, -1, 1}, {-1, 1, 1}} {
		var d2 float64
		for r := range 3 {
			e := dot3(s, [3]float64(toTemplate[r][:3])) * templateSpacing[r]
			d2 += float64(e * e)
		}
		reach = math.Max(reach, math.Sqrt(d2)/2)
	}
	return reach
}

// distanceTransform writes into out the Euclidean distance, in millimeters,
// from each voxel of a grid of n voxels spaced as given to the nearest set
// voxel of in (0 on one; +Inf when none is set). It is exact: the squared
// distance is found one axis after another by the lower envelope of
// parabolas (Felzenszwalb and Huttenlocher, Distance Transforms of Sampled
// Functions, Theory of Computing 8, 2012).
func distanceTransform(n [3]int, spacing [3]float64, in []bool, out []float32) {
	d := make([]float64, len(in))
	for at, set := range in {
		if set {
			d[at] = 0
		} else {
			d[at] = math.Inf(1)
		}
	}
	stride := [3]int{1, n[0], n[0] * n[1]}
	longest := max(n[0], n[1], n[2])
	line := make([]float64, longest)
	result := make([]float64, longest)
	scratch := envelope{v: make([]int, longest), z: make([]float64, longest+1)}
	for axis := range 3 {
		a, b := (axis+1)%3, (axis+2)%3
		for u := range n[a] {
			for w := range n[b] {
				base := u*stride[a] + w*stride[b]
				for i := range n[axis] {
					line[i] = d[base+i*stride[axis]]
				}
				scratch.squared(line[:n[axis]], spacing[axis], result)
				for i := range n[axis] {
					d[base+i*stride[axis]] = result[i]
				}
			}
		}
	}
	for at, v := range d {
		out[at] = float32(math.Sqrt(v))
	}
}

// envelope is the work space of one line of the distance transform.
type envelope struct {
	v []int
	z []float64
}

// squared writes into out, for each sample i of f (squared distances, +Inf
// for none), the least of f[q] + (spacing·(i-q))² over q.
func (e *envelope) squared(f []float64, spacing float64, out []float64) {
	n := len(f)
	s2 := float64(spacing * spacing)
	k := -1
	for q := range n {
		if math.IsInf(f[q], 1) {
			continue
		}
		for k >= 0 {
			p := e.v[k]
			// Where the parabola from q comes below the one from p.
			x := ((f[q] + float64(s2*float64(q*q))) - (f[p] + float64(s2*float64(p*p)))) / (2 * s2 * float64(q-p))
			if x > e.z[k] {
				k++
				e.v[k], e.z[k] = q, x
				e.z[k+1] = math.Inf(1)
				break
			}
			k--
		}
		if k < 0 {
			k = 0
			e.v[0], e.z[0], e.z[1] = q, math.Inf(-1), math.Inf(1)
		}
	}
	if k < 0 {
		for i := range out[:n] {
			out[i] = math.Inf(1)
		}
		return
	}
	j := 0
	for i := range n {
		for e.z[j+1] < float64(i) {
			j++
		}
		p := e.v[j]
		dd := spacing * float64(i-p)
		out[i] = f[p] + float64(dd*dd)
	}
}
