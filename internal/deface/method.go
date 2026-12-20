// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"strings"

	"github.com/amrshadid/nopacs/internal/version"
)

// methodTemplate is the short name of the template, for the method's one
// value: TemplateName is longer than a value of De-identification Method
// holds beside the build's version.
const methodTemplate = "MNI ICBM152 2009c"

// maxMethod is the most characters a value of VR LO holds (PS3.5 6.2), the
// VR of De-identification Method (0012,0063).
const maxMethod = 64

// Method returns the defacing method and its version as one value of
// De-identification Method (0012,0063) names it, and a series' record of
// defacing with it: "NoPACs <version> defacing, MNI ICBM152 2009c". The
// version is the build's, since the method is this package's code and its
// compiled-in template; a version that does not fit, or holds a character
// LO does not take, is left out rather than cut.
func Method() string {
	v := version.Get().Version
	// The capitals are those of the files archived since the first release, so
	// one search finds every file.
	s := "NoPACs " + v + " defacing, " + methodTemplate
	if v == "" || len(s) > maxMethod || strings.ContainsAny(s, "\\\x00\n\r") || !printable(s) {
		return "NoPACs defacing, " + methodTemplate
	}
	return s
}

// printable reports whether s is printable ASCII, the default repertoire.
func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

// Intensity returns the template's head intensity at p, a point in the
// template's coordinates (MNI space, millimeters), trilinear between its
// 2 mm voxels, and false outside the template's field of view. A series
// rendered from it is a head the template fits by construction, with a
// face where the mask expects one: what a proof of the reception path is
// built from, since no face of a person may enter a test.
func (t *Template) Intensity(p [3]float64) (float64, bool) {
	v, known := t.intensity.trilinear(t.intensity.toIndex.Apply(p))
	if !known || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

// Region returns how much of the template's voxel at p, a point in the
// template's coordinates, is face (the mask drawn to be removed) and how
// much brain, each 0 to 1, trilinear between voxels; 0 outside the grid. A
// proof checks a defaced series against it: the face filled, the brain
// left as it was.
func (t *Template) Region(p [3]float64) (face, brain float64) {
	q := t.face.toIndex.Apply(p)
	if v, ok := t.face.trilinear(q); ok && !math.IsNaN(v) {
		face = v
	}
	if v, ok := t.brain.trilinear(q); ok && !math.IsNaN(v) {
		brain = v
	}
	return face, brain
}
