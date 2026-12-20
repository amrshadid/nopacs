// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// faceMargin is how far inside the face, or outside it, a voxel has to lie
// for the tests to call it face or not: the fit is good to about 2 mm, and
// the mask's edge is a voxel of the series.
const faceMargin = 4.0

// filledFace is the part of the synthetic face mask the engine fills in an
// MR: the mask less what lies within the MR clearance of the brain.
func filledFace(p [3]float64) bool {
	return phantomFace(p) && !phBrain.grown(brainClearanceMR).contains(p)
}

// faceDepth is whether p, in the synthetic head's coordinates, lies at least
// margin inside the filled face (true) or at least margin outside it
// (false), and false for known when it is near the edge.
func faceDepth(p [3]float64, margin float64) (inside, known bool) {
	in := filledFace(p)
	for _, d := range [6][3]float64{{margin, 0, 0}, {-margin, 0, 0}, {0, margin, 0}, {0, -margin, 0}, {0, 0, margin}, {0, 0, -margin}} {
		if filledFace([3]float64{p[0] + d[0], p[1] + d[1], p[2] + d[2]}) != in {
			return false, false
		}
	}
	return in, true
}

// TestFaceIsFilledAndBrainUntouched guards what defacing is for: in a head
// placed with a rotation and a scale, every voxel well inside the face takes
// the fill (MR: 0), every voxel well outside it keeps its value, and no
// voxel of the brain changes at all.
func TestFaceIsFilledAndBrainUntouched(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.place = placement{shift: [3]float64{4, -6, 5}, rotate: [3]float64{12, -5, 6}, scale: [3]float64{1.05, 1, 1.08}}
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced || plan.Modality != "MR" {
		t.Fatalf("the plan is %s", plan)
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	toHead, _ := s.place.affine().inverse()
	var faceFilled, faceKept, outsideChanged, brainChanged, brain int
	for k := range s.slices {
		before, _ := series[k].DecodedPixelData()
		after, err := out[k].DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		for j := range s.rows {
			for i := range s.cols {
				at := 2 * (j*s.cols + i)
				was, is := int(before[at])|int(before[at+1])<<8, int(after[at])|int(after[at+1])<<8
				p := toHead.Apply(s.stackPoint(i, j, k))
				if phBrain.contains(p) {
					brain++
					if was != is {
						brainChanged++
					}
				}
				inside, known := faceDepth(p, faceMargin)
				switch {
				case !known:
				case inside && is == 0:
					faceFilled++
				case inside:
					faceKept++
				case was != is:
					outsideChanged++
				}
			}
		}
	}
	t.Logf("face voxels filled %d, kept %d; changed outside %d; brain %d, changed %d", faceFilled, faceKept, outsideChanged, brain, brainChanged)
	if brain == 0 || brainChanged != 0 {
		t.Errorf("%d of %d brain voxels changed", brainChanged, brain)
	}
	if faceFilled == 0 || faceKept != 0 {
		t.Errorf("%d face voxels kept their value; %d were filled", faceKept, faceFilled)
	}
	if outsideChanged != 0 {
		t.Errorf("%d voxels well outside the face changed", outsideChanged)
	}
	if plan.Measures.VoxelsChanged == 0 || plan.Measures.VoxelsChanged > plan.Measures.VoxelsMasked {
		t.Errorf("the measures count %d changed of %d masked", plan.Measures.VoxelsChanged, plan.Measures.VoxelsMasked)
	}
}

// changedWithin counts the voxels of a series inside the ellipsoid e (in the
// synthetic head's coordinates) and those of them that differ after Apply.
func changedWithin(t *testing.T, s seriesSpec, before, after []*dataset.Dataset, e ellipsoid) (inside, changed int) {
	t.Helper()
	toHead, _ := s.place.affine().inverse()
	for k := range s.slices {
		was, _ := before[k].DecodedPixelData()
		is, err := after[k].DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		for j := range s.rows {
			for i := range s.cols {
				if !e.contains(toHead.Apply(s.stackPoint(i, j, k))) {
					continue
				}
				inside++
				at := 2 * (j*s.cols + i)
				if was[at] != is[at] || was[at+1] != is[at+1] {
					changed++
				}
			}
		}
	}
	return inside, changed
}

// TestBrainBeyondTheTemplateIsUntouched guards the clearance kept from the
// template's brain: in a head whose brain reaches 8 mm farther than the
// template's on every side (past the 6 mm the mask is drawn clear of it,
// as a real brain does at the frontal pole and above the ears once an
// average template is fitted), the face is still filled and no voxel of
// that larger brain changes.
func TestBrainBeyondTheTemplateIsUntouched(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.phantom.brainGrow = 8
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	brain, changed := changedWithin(t, s, series, out, phBrain.grown(s.phantom.brainGrow))
	t.Logf("%s; brain %d voxels, %d changed", plan, brain, changed)
	if brain == 0 || changed != 0 {
		t.Fatalf("%d of the %d voxels of the brain changed", changed, brain)
	}
	if plan.Measures.VoxelsChanged == 0 {
		t.Fatal("nothing of the face was filled")
	}
}

// TestThickSlicesKeepTheirClearance guards the clearance from the brain on
// thick slices: a voxel of a CT 6 mm thick holds what lies 3 mm above and
// below its center, so in a head whose brain reaches 10 mm past the
// template's, no voxel any part of which lies in that brain is filled.
func TestThickSlicesKeepTheirClearance(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.modality, s.ctIntercept = "CT", -1024
	s.slices, s.spacing = 42, 6
	s.phantom.brainGrow, s.phantom.drift = 10, -0.6
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	brain := phBrain.grown(s.phantom.brainGrow)
	toHead, _ := s.place.affine().inverse()
	var touching, changed int
	for k := range s.slices {
		was, _ := series[k].DecodedPixelData()
		is, err := out[k].DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		for j := range s.rows {
			for i := range s.cols {
				p := s.stackPoint(i, j, k)
				in := false
				for _, d := range [9][3]float64{{0, 0, -1}, {0, 0, 1}, {0, 0, 0}, {-1, -1, -1}, {1, 1, -1},
					{-1, 1, 1}, {1, -1, 1}, {-1, -1, 1}, {1, 1, 1}} {
					c := [3]float64{p[0] + d[0]*s.pixel/2, p[1] + d[1]*s.pixel/2, p[2] + d[2]*s.spacing/2}
					if brain.contains(toHead.Apply(c)) {
						in = true
						break
					}
				}
				if !in {
					continue
				}
				touching++
				at := 2 * (j*s.cols + i)
				if was[at] != is[at] || was[at+1] != is[at+1] {
					changed++
				}
			}
		}
	}
	t.Logf("%s; %d voxels reach into the brain, %d of them changed", plan, touching, changed)
	if touching == 0 || changed != 0 {
		t.Fatalf("%d of the %d voxels that reach into the brain changed", changed, touching)
	}
	if plan.Measures.VoxelsChanged == 0 {
		t.Fatal("nothing of the face was filled")
	}
}

// TestCTIsFilledWithAir guards the CT fill: -1000 HU through the data set's
// Rescale Intercept, here -1024 on unsigned samples, is the stored value 24,
// and the plan says so for every data set it edits.
func TestCTIsFilledWithAir(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.modality, s.ctIntercept = "CT", -1024
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced || plan.Modality != "CT" || len(plan.Edits) == 0 {
		t.Fatalf("the plan is %s", plan)
	}
	for _, e := range plan.Edits {
		if e.Fill != 24 {
			t.Fatalf("data set %d is filled with %d; air is 24 stored", e.Source, e.Fill)
		}
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	// The tip of the nose is face whatever the fit.
	toSeries := s.place.affine()
	tip := toSeries.Apply([3]float64{0, -108, -30})
	i := int((tip[0] - s.origin[0]) / s.pixel)
	j := int((tip[1] - s.origin[1]) / s.pixel)
	k := int((tip[2]-s.origin[2])/s.spacing + 0.5)
	if before := storedOf(t, series[k], s.cols, i, j); before != 45+1024 {
		t.Fatalf("the nose's tip holds %d before; the test expects soft tissue, %d", before, 45+1024)
	}
	if after := storedOf(t, out[k], s.cols, i, j); after != 24 {
		t.Fatalf("the nose's tip holds %d after defacing; air is 24", after)
	}
}

// TestCTPaddingIsNotHead guards the head outline of a CT whose corners,
// outside the reconstructed circle, hold padding far below air (-3024 HU
// here, the stored 0 under an intercept of -3024): the outline is the head,
// not the circle, so the template's head overlaps it closely and the
// series is defaced.
func TestCTPaddingIsNotHead(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.modality, s.ctIntercept, s.padRadius = "CT", -3024, 118
	plan := decide(t, buildSeries(t, s), nil)
	t.Logf("%s; %+v", plan, plan.Measures)
	if plan.Outcome != Defaced || plan.Measures.HeadOverlap < 0.95 {
		t.Fatalf("the plan is %s, the head outlines overlap by %.3f", plan, plan.Measures.HeadOverlap)
	}
}

// TestFillIsTheBackground guards the fill of each modality through the
// rescale: MR's 0 and CT's -1000 HU, signed and unsigned, and a value the
// samples cannot hold refused.
func TestFillIsTheBackground(t *testing.T) {
	for _, tc := range []struct {
		modality         string
		intercept, slope float64
		signed           int
		want             int64
		refused          bool
	}{
		{"MR", 0, 1, 0, 0, false},
		{"CT", -1024, 1, 0, 24, false},
		{"CT", 0, 1, 1, -1000, false},
		{"CT", -1000, 0.5, 1, 0, false},
		{"CT", 0, 1, 0, 0, true},
	} {
		info := &dataset.PixelDataInfo{BitsAllocated: 16, BitsStored: 16, PixelRepresentation: tc.signed,
			RescaleIntercept: tc.intercept, RescaleSlope: tc.slope, SamplesPerPixel: 1}
		got, err := fillOf(tc.modality, info, 0)
		if tc.refused {
			if err == nil {
				t.Errorf("%+v: filled with %d; want refused", tc, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%+v: fill %d, %v; want %d", tc, got, err, tc.want)
		}
	}
}

// TestSameInputSameBytes guards determinism: two plans of one series, one
// on a single processor and one on all, are equal in every field, and the
// data sets Apply writes from them hold the same pixels.
func TestSameInputSameBytes(t *testing.T) {
	s := smallSpec()
	s.place = placement{rotate: [3]float64{10, 0, -4}, scale: [3]float64{1, 1, 1}}
	series := buildSeries(t, s)
	previous := runtime.GOMAXPROCS(1)
	one := decide(t, series, nil)
	runtime.GOMAXPROCS(previous)
	all := decide(t, series, nil)
	if !reflect.DeepEqual(one, all) {
		t.Fatalf("two plans of one series differ:\n%+v\n%+v", one.Measures, all.Measures)
	}
	a, err := Apply(series, one)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Apply(series, all)
	if err != nil {
		t.Fatal(err)
	}
	for k := range a {
		pa, _ := a[k].DecodedPixelData()
		pb, _ := b[k].DecodedPixelData()
		if !bytes.Equal(pa, pb) {
			t.Fatalf("slice %d differs between two runs", k)
		}
	}
}

// TestCostIsTheSameOnAnyProcessorCount guards the reason the histogram is
// cut into a fixed number of parts: the cost of a noisy volume against the
// real template, whose sums depend on the order they are added in, is the
// same bits on one processor as on eight.
func TestCostIsTheSameOnAnyProcessorCount(t *testing.T) {
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	fixed, _ := newGrid([3]int{60, 70, 60}, Affine{{-3, 0, 0, 90}, {0, -3, 0, 100}, {0, 0, 3, -80}})
	state := uint64(88172645463325252)
	for at := range fixed.data {
		// xorshift: a fixed sequence, the same on every run.
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		fixed.data[at] = float32(state%1000) / 1000
	}
	s := newSimilarity(fixed, pool(tpl.intensity, 4), 0, 1, together)
	m := mapOf([]float64{3, -2, 5, 4, -3, 2, 2, -1, 3, 1, 0, -1}, [3]float64{}, [3]float64{})
	previous := runtime.GOMAXPROCS(1)
	one := s.cost(m)
	runtime.GOMAXPROCS(8)
	eight := s.cost(m)
	runtime.GOMAXPROCS(previous)
	if one != eight || one == 0 {
		t.Fatalf("the cost is %v on one processor and %v on eight", one, eight)
	}
}

// TestApplyKeepsTheSeries guards Apply's contract: the series given is not
// changed, an unedited data set is passed through, a series in a lossless
// syntax keeps it with the same pixels as the native one, and a plan that
// does not deface is refused.
func TestApplyKeepsTheSeries(t *testing.T) {
	t.Parallel()
	s := smallSpec()
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s", plan)
	}
	before := make([][]byte, len(series))
	for k, ds := range series {
		before[k], _ = ds.DecodedPixelData()
	}
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	edited := map[int]bool{}
	for _, e := range plan.Edits {
		edited[e.Source] = true
	}
	for k, ds := range series {
		now, _ := ds.DecodedPixelData()
		if !bytes.Equal(now, before[k]) {
			t.Fatalf("Apply changed data set %d of the series it was given", k)
		}
		if !edited[k] && out[k] != ds {
			t.Errorf("data set %d has no edit and was copied", k)
		}
		if edited[k] && out[k] == ds {
			t.Errorf("data set %d has an edit and was not copied", k)
		}
	}

	compressed := make([]*dataset.Dataset, len(series))
	for k, ds := range series {
		compressed[k] = ds.Clone()
		if err := compressed[k].CompressRLELosslessInPlace(); err != nil {
			t.Fatal(err)
		}
	}
	plan2 := decide(t, compressed, nil)
	if !reflect.DeepEqual(plan.Edits, plan2.Edits) {
		t.Fatal("the plan of the compressed series differs from the native one's")
	}
	out2, err := Apply(compressed, plan2)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range plan.Edits {
		if ts := out2[e.Source].TransferSyntaxUID(); ts != "1.2.840.10008.1.2.5" {
			t.Fatalf("an edited RLE data set is written as %s, not in RLE", ts)
		}
		p1, _ := out[e.Source].DecodedPixelData()
		p2, _ := out2[e.Source].DecodedPixelData()
		if !bytes.Equal(p1, p2) {
			t.Fatalf("data set %d defaced from RLE differs from the native one", e.Source)
		}
	}

	if _, err := Apply(series, &Plan{Outcome: Refused, Reason: ReasonGap}); err == nil {
		t.Error("Apply carried out a refused plan")
	}
	if _, err := Apply(series, &Plan{Outcome: Defaced, Edits: []Edit{{Source: len(series)}}}); err == nil {
		t.Error("Apply edited a data set the series does not have")
	}
}

// TestMarkLossyRecordsTheLoss guards what a defaced image written decoded
// from a lossy syntax records (PS3.3 C.7.6.1.1.5): Lossy Image Compression 01
// and the method of its syntax, a method already present kept; an image of a
// lossless syntax is not marked.
func TestMarkLossyRecordsTheLoss(t *testing.T) {
	text := func(ds *dataset.Dataset, g, e uint16) string {
		v, _ := ds.GetTextValue(tag.New(g, e))
		return strings.TrimSpace(v)
	}
	ds := dataset.NewDataset()
	if err := markLossy(ds, "1.2.840.10008.1.2.4.50"); err != nil {
		t.Fatal(err)
	}
	if text(ds, 0x0028, 0x2110) != "01" || text(ds, 0x0028, 0x2114) != "ISO_10918_1" {
		t.Errorf("JPEG Baseline: %q %q, want 01 ISO_10918_1", text(ds, 0x0028, 0x2110), text(ds, 0x0028, 0x2114))
	}
	kept := dataset.NewDataset()
	if err := kept.Add(dataelem.NewDataElement(tag.New(0x0028, 0x2114), dataelem.CS, "ISO_15444_1 ")); err != nil {
		t.Fatal(err)
	}
	if err := markLossy(kept, "1.2.840.10008.1.2.4.50"); err != nil {
		t.Fatal(err)
	}
	if text(kept, 0x0028, 0x2114) != "ISO_15444_1" {
		t.Errorf("a method present was replaced: %q", text(kept, 0x0028, 0x2114))
	}
	lossless := dataset.NewDataset()
	if err := markLossy(lossless, "1.2.840.10008.1.2.5"); err != nil {
		t.Fatal(err)
	}
	if _, ok := lossless.Get(tag.New(0x0028, 0x2110)); ok {
		t.Error("an RLE image was marked lossy")
	}
}
