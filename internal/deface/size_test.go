// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
)

// decideDrawn runs Decide with the embedded template on d, whose first data
// set gives its patient the age, when one is given.
func decideDrawn(t *testing.T, d drawing, age string) ([]*dataset.Dataset, Affine, *Plan) {
	t.Helper()
	series, at := d.series(t)
	if age != "" {
		setText(t, series[0], tagPatientAge, dataelem.AS, age)
	}
	plan, err := Decide(context.Background(), series, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return series, at, plan
}

// TestHeadOutsideTheProvenSizeIsRefused guards a head smaller than any adult
// the removal was proven on, which was taken and filled by an adult's mask,
// and a child's whose head is as large as an adult's: both are refused, in the
// same words, so that the answer does not tell a withheld age.
func TestHeadOutsideTheProvenSizeIsRefused(t *testing.T) {
	t.Parallel()
	small := wholeView("MR")
	small.scale = 0.8
	_, _, bySize := decideDrawn(t, small, "")
	wantRefused(t, bySize, ReasonOutsideProvenSize)
	if s := bySize.Measures.VolumeScale; s < minVolumeScale || s >= minProvenScale {
		t.Errorf("the small head scales the template by %.3f; want one only this limit refuses", s)
	}
	_, _, byAge := decideDrawn(t, wholeView("MR"), "012Y")
	wantRefused(t, byAge, ReasonOutsideProvenSize)
	if s := byAge.Measures.VolumeScale; s < minProvenScale {
		t.Errorf("the child's head scales the template by %.3f; want one its size would let pass", s)
	}
	if byAge.Detail != bySize.Detail || strings.Contains(byAge.Detail, "12") {
		t.Errorf("the details tell a child from a small head: %q and %q", byAge.Detail, bySize.Detail)
	}
}

// TestProvenSizeLimit guards the limit by its number, written out: the
// smallest head of the public scans, 0.548, passes, and one under 0.54 does
// not.
func TestProvenSizeLimit(t *testing.T) {
	for scale, refused := range map[float64]bool{0.539: true, 0.541: false, 0.548: false, 0.86: false} {
		if r := judgeSize(Measures{VolumeScale: scale}, false); (r != nil) != refused {
			t.Errorf("a head of scale %g: %v", scale, r)
		}
	}
}

// TestAgeOnlyAddsCaution guards the reading of Patient's Age (an Age String,
// PS3.5 6.2): under 13 years in any of its units is a child, with or without
// its leading zeros and in any data set of the series; an adult's, none and one not well formed change nothing; and
// a child's scan of another part of the body is still not a head.
func TestAgeOnlyAddsCaution(t *testing.T) {
	for age, want := range map[string]bool{"012Y": true, "000Y": true, "12Y": true, "7Y": true, "6M": true, "90D": true, "018M": true, "155M": true, "030W": true, "100D": true, "999D": true,
		"013Y": false, "156M": false, "676W": false, "080Y": false,
		"": false, "13Y": false, "80Y": false, "Y": false, "7": false, "7 Y": false, "7y": false, "012": false, "12 Y": false, "0012Y": false, "-12Y": false, "012X": false, "1.2Y": false} {
		if got := youngerThan(age, provenAge); got != want {
			t.Errorf("age %q is a child's: %v; want %v", age, got, want)
		}
	}
	s := smallSpec()
	s.slices = 20
	s.edit = func(k int, ds *dataset.Dataset) {
		if k == 7 {
			setText(t, ds, tagPatientAge, dataelem.AS, "018M")
		}
		setText(t, ds, tagBodyPart, dataelem.CS, "CHEST")
	}
	series := buildSeries(t, s)
	if !child(series) {
		t.Error("an age in one data set alone is not seen")
	}
	wantRefused(t, decide(t, series, nil), ReasonNotAHead)
}

// TestEarsBeyondTheTemplateAreFilled guards the mask beyond the sides of the
// template's grid, 96 mm from its middle: ears that reach 105 mm are filled
// to their rims, and every voxel outside the mask, the brain among them, is
// byte for byte what it was.
func TestEarsBeyondTheTemplateAreFilled(t *testing.T) {
	t.Parallel()
	d := wholeView("MR")
	d.ears = 105
	series, toTemplate, plan := decideDrawn(t, d, "")
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	s := seriesSpec{pixel: 2, spacing: d.spacing, origin: d.lo}
	cols, rows := int((d.hi[0]-d.lo[0])/2), int((d.hi[1]-d.lo[1])/2)
	tpl, _ := Embedded()
	var rims int
	masked := make([][]bool, len(series))
	for k := range masked {
		masked[k] = make([]bool, rows*cols)
	}
	for _, e := range plan.Edits {
		for _, run := range e.Masks[0].Runs {
			for x := range run.Length {
				masked[e.Source][run.Y*cols+run.X+x] = true
			}
		}
	}
	for k := range series {
		was, _ := series[k].DecodedPixelData()
		is, err := out[k].DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		for at, set := range masked[k] {
			q := toTemplate.Apply(s.stackPoint(at%cols, at/cols, k))
			if brain, _ := tpl.brain.read(tpl.brain.toIndex.Apply(q)); set && brain >= brainShare {
				t.Fatalf("a voxel of the brain at %v is masked", q)
			}
			if !set && !bytes.Equal(was[2*at:2*at+2], is[2*at:2*at+2]) {
				t.Fatalf("the voxel at %v outside the mask changed", q)
			}
			if (q[0] > 98 || q[0] < -98) && was[2*at]|was[2*at+1] != 0 {
				rims++
				if is[2*at]|is[2*at+1] != 0 {
					t.Fatalf("the ear at %v keeps its tissue", q)
				}
			}
		}
	}
	if rims < 50 {
		t.Errorf("%d voxels of the ears lie beyond the template; the test needs some", rims)
	}
}

// TestMaskBesideTheTemplateIsTheEars guards how far the mask goes beyond the
// template's sides: where an ear stands out it is filled, and in front of it,
// above and below it, and farther out it is not.
func TestMaskBesideTheTemplateIsTheEars(t *testing.T) {
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[[3]float64]bool{{104, 20, -25}: true, {-118, 20, -25}: true, {104, 20, 60}: false, {140, -60, -130}: false,
		{104, -40, -25}: false, {104, 20, -90}: false, {124, 20, -25}: false} {
		if got := tpl.faceAt(tpl.face.toIndex.Apply(q), brainClearanceCT, false); got != want {
			t.Errorf("the mask holds %v: %v; want %v", q, got, want)
		}
	}
}

// TestDecideRefusesALeftover guards that the result is judged before a series
// is called defaced: a head whose nose is folded to the back of the image,
// which fits and is filled well, is refused face_left with no edit.
func TestDecideRefusesALeftover(t *testing.T) {
	t.Parallel()
	d := wholeView("MR")
	d.lo[1], d.fold = -88, true
	_, _, plan := decideDrawn(t, d, "")
	wantRefused(t, plan, ReasonFaceLeft)
	if plan.Measures.FoldLeft <= maxFoldLeft {
		t.Errorf("the nose behind the head is not what was seen: %+v", plan.Measures)
	}
}
