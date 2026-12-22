// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
)

// TestTiltedStackIsFittedByItsTrueGeometry guards a CT taken with its gantry
// tilted, whose slices are not stacked along their normal: the head is
// fitted where it is, the nose filled, and no voxel of the brain changed. A
// stack placed along its normal instead would lean the head by the tilt.
func TestTiltedStackIsFittedByItsTrueGeometry(t *testing.T) {
	t.Parallel()
	for _, tilt := range []float64{-19.5, 6, 28} {
		s := defaultSpec()
		s.modality, s.ctIntercept, s.tilt = "CT", -1024, tilt
		s.slices, s.spacing = 50, 5
		s.rows, s.cols = 240, 170
		s.origin = [3]float64{-127, -180 - 125*math.Tan(tilt*math.Pi/180), -125}
		series := buildSeries(t, s)
		plan := decide(t, series, nil)
		if plan.Outcome != Defaced {
			t.Fatalf("tilt %g: the plan is %s (%+v)", tilt, plan, plan.Measures)
		}
		if e := pointError(plan.Transform, mapOf(make([]float64, paramAffine), [3]float64{}, [3]float64{})); e > 5 {
			t.Errorf("tilt %g: the fit is off by %.1f mm", tilt, e)
		}
		out, err := Apply(series, plan)
		if err != nil {
			t.Fatal(err)
		}
		brain, brainChanged := changedWithin(t, s, series, out, phBrain)
		nose, noseChanged := changedWithin(t, s, series, out, ellipsoid{[3]float64{0, -102, -30}, [3]float64{8, 8, 8}})
		if brain == 0 || brainChanged != 0 {
			t.Errorf("tilt %g: %d of %d brain voxels changed", tilt, brainChanged, brain)
		}
		if nose == 0 || noseChanged != nose {
			t.Errorf("tilt %g: %d of %d voxels of the nose are filled", tilt, noseChanged, nose)
		}
	}
}

// templateSeries is a CT or MR series of the embedded template's own head, a
// little smaller and turned about the patient's long axis by yaw degrees, as
// the series' geometry sees it. The slices stop at z = lowest, as a head
// CT's stop at the base of the skull.
func templateSeries(t *testing.T, modality string, yaw, lowest float64) ([]*dataset.Dataset, Affine) {
	t.Helper()
	place := placement{rotate: [3]float64{4, -3, yaw}, scale: [3]float64{0.9, 0.9, 0.88}}
	toTemplate, _ := place.affine().inverse()
	return viewOfTemplate(t, modality, toTemplate, [3]float64{-128, -128, lowest}, [3]float64{128, 128, 100}), toTemplate
}

// viewOfTemplate is a CT or MR series of the embedded template's own head,
// where toTemplate says it lies, over the field of view from lo to hi: 2 mm
// pixels and 4 mm axial slices.
func viewOfTemplate(t *testing.T, modality string, toTemplate Affine, lo, hi [3]float64) []*dataset.Dataset {
	t.Helper()
	return viewOfTemplateAt(t, modality, toTemplate, lo, hi, 4)
}

// viewOfTemplateAt is viewOfTemplate with its axial slices spacing
// millimeters apart.
func viewOfTemplateAt(t *testing.T, modality string, toTemplate Affine, lo, hi [3]float64, spacing float64) []*dataset.Dataset {
	t.Helper()
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	s := seriesSpec{modality: modality, pixel: 2, spacing: spacing, ctIntercept: -1024, origin: [3]float64{lo[0] + 1, lo[1] + 1, lo[2]}}
	s.cols, s.rows, s.slices = int((hi[0]-lo[0])/s.pixel), int((hi[1]-lo[1])/s.pixel), int((hi[2]-lo[2])/s.spacing)
	series := make([]*dataset.Dataset, s.slices)
	for k := range series {
		px := make([]byte, 2*s.rows*s.cols)
		for j := range s.rows {
			for i := range s.cols {
				v, known := tpl.intensity.trilinear(tpl.intensity.toIndex.Apply(toTemplate.Apply(s.stackPoint(i, j, k))))
				if !known {
					v = 0
				}
				stored := math.Round(1000 * v)
				if modality == "CT" {
					// Air, or soft tissue from 0 to 100 HU.
					stored = 24
					if v > 0.1 {
						stored = math.Round(1024 + float64(100*v))
					}
				}
				binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(stored))
			}
		}
		series[k] = sliceDataset(t, s, k, px)
	}
	return series
}

// TestTurnedHeadIsFitted guards a head turned to a side in the scanner, as
// on an emergency CT: up to 45 degrees either way it is fitted to within a
// few millimeters and defaced.
func TestTurnedHeadIsFitted(t *testing.T) {
	t.Parallel()
	for _, yaw := range []float64{-45, -22, 35} {
		series, toTemplate := templateSeries(t, "CT", yaw, -70)
		plan, err := Decide(context.Background(), series, Options{})
		if err != nil {
			t.Fatal(err)
		}
		e := pointError(plan.Transform, toTemplate)
		t.Logf("yaw %g: %s; error %.1f mm; %+v", yaw, plan, e, plan.Measures)
		if plan.Outcome != Defaced || e > 5 {
			t.Errorf("yaw %g: the plan is %s, the fit off by %.1f mm", yaw, plan, e)
		}
	}
}

// liesWrong are the ways a head may lie other than its geometry says: each
// takes the patient's coordinates to where the geometry puts them.
var liesWrong = map[string]Affine{
	"backward":            {{-1, 0, 0, 0}, {0, -1, 0, 0}, {0, 0, 1, 0}},
	"feet first":          {{-1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, -1, 0}},
	"feet first, prone":   {{1, 0, 0, 0}, {0, -1, 0, 0}, {0, 0, -1, 0}},
	"head to foot mirror": {{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, -1, 0}},
	"front to back":       {{1, 0, 0, 0}, {0, -1, 0, 0}, {0, 0, 1, 0}},
	"on its side":         {{0, -1, 0, 0}, {1, 0, 0, 0}, {0, 0, 1, 0}},
	"top to the front":    {{1, 0, 0, 0}, {0, 0, 1, 0}, {0, -1, 0, 0}},
}

// TestHeadLyingOtherwiseThanItsGeometrySaysIsRefused guards a head whose
// geometry says it lies another way than it does: its outline, nearly the
// same from the front and the back, may still match the template's, and a
// mask placed by it would fill the nape, or the brain, and leave the face.
func TestHeadLyingOtherwiseThanItsGeometrySaysIsRefused(t *testing.T) {
	t.Parallel()
	place := placement{rotate: [3]float64{4, -3, 8}, scale: [3]float64{0.9, 0.9, 0.88}}
	toTemplate, _ := place.affine().inverse()
	for name, lie := range liesWrong {
		if slowBuild && name != "backward" {
			continue
		}
		for _, modality := range []string{"MR", "CT"} {
			t.Run(name+", "+modality, func(t *testing.T) {
				t.Parallel()
				back, _ := lie.inverse()
				series := viewOfTemplate(t, modality, back.then(toTemplate), [3]float64{-128, -128, -110}, [3]float64{128, 128, 110})
				plan, err := Decide(context.Background(), series, Options{})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s; %+v", plan, plan.Measures)
				wantRefused(t, plan, ReasonFitTooPoor)
			})
		}
	}
}

// TestHeadWithAPartCutOffIsFittedOrRefused guards a field of view that does
// not hold the whole head: the fit is the true one, to within a centimeter,
// or the series is refused. A template shrunk into the part that is left would
// put the mask over the brain.
func TestHeadWithAPartCutOffIsFittedOrRefused(t *testing.T) {
	t.Parallel()
	place := placement{rotate: [3]float64{4, -3, 8}, scale: [3]float64{0.9, 0.9, 0.88}}
	toTemplate, _ := place.affine().inverse()
	lo, hi := [3]float64{-128, -128, -110}, [3]float64{128, 128, 100}
	for _, tc := range []struct {
		name    string
		axis    int
		at      float64
		above   bool // what lies above at is cut off, not what lies below
		refused bool
	}{
		{"a little of the top", 2, 60, true, false},
		{"the top", 2, 36, true, false},
		{"half of it from the top", 2, 4, true, true},
		{"the back", 1, 50, true, false},
		{"one side", 0, 20, true, false},
		{"the tip of the face", 1, -60, false, false},
		{"the face", 1, -15, false, true},
	} {
		if slowBuild && tc.name != "the top" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lo, hi := lo, hi
			if tc.above {
				hi[tc.axis] = tc.at
			} else {
				lo[tc.axis] = tc.at
			}
			plan, err := Decide(context.Background(), viewOfTemplate(t, "MR", toTemplate, lo, hi), Options{})
			if err != nil {
				t.Fatal(err)
			}
			e := pointError(plan.Transform, toTemplate)
			t.Logf("%s; error %.1f mm; %+v", plan, e, plan.Measures)
			if tc.refused != (plan.Outcome == Refused) || plan.Outcome == Defaced && e > 10 {
				t.Errorf("the plan is %s, the fit off by %.1f mm", plan, e)
			}
		})
	}
}
