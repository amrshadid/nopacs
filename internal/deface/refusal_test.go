// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"
)

// smallSpec is a coarse axial MR of the synthetic head, quick to build: 3 mm
// pixels and 5 mm slices over 240 by 240 by 250 mm.
func smallSpec() seriesSpec {
	s := defaultSpec()
	s.rows, s.cols, s.pixel = 80, 80, 3
	s.slices, s.spacing = 50, 5
	s.origin = [3]float64{-118.5, -118.5, -125}
	return s
}

// decide runs Decide with the synthetic template and fails the test on an
// error.
func decide(t *testing.T, series []*dataset.Dataset, tpl *Template) *Plan {
	t.Helper()
	if tpl == nil {
		tpl = phantomTemplate()
	}
	plan, err := Decide(context.Background(), series, Options{Template: tpl})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// wantRefused fails the test unless plan refuses for reason, with a detail,
// and no edit.
func wantRefused(t *testing.T, plan *Plan, reason Reason) {
	t.Helper()
	if plan.Outcome != Refused || plan.Reason != reason || plan.Detail == "" || len(plan.Edits) != 0 {
		t.Fatalf("the plan is %s (%+v); want refused for %s", plan, plan.Measures, reason)
	}
}

// TestEveryRefusalBeforeTheFit guards the reasons a series is turned down
// for before any registration: each series here is built to have one fault,
// and the plan names that fault's reason.
func TestEveryRefusalBeforeTheFit(t *testing.T) {
	text := func(at tag.Tag, vr dataelem.VR, value string) func(*testing.T, int, *dataset.Dataset) {
		return func(t *testing.T, k int, ds *dataset.Dataset) { setText(t, ds, at, vr, value) }
	}
	onSlice := func(slice int, f func(*testing.T, int, *dataset.Dataset)) func(*testing.T, int, *dataset.Dataset) {
		return func(t *testing.T, k int, ds *dataset.Dataset) {
			if k == slice {
				f(t, k, ds)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		reason Reason
		spec   func(*seriesSpec)
		edit   func(*testing.T, int, *dataset.Dataset)
		series func([]*dataset.Dataset) []*dataset.Dataset
	}{
		{name: "an ultrasound", reason: ReasonNotAHead, edit: text(tagModality, dataelem.CS, "US")},
		{name: "a chest", reason: ReasonNotAHead, edit: text(tagBodyPart, dataelem.CS, "CHEST")},
		{name: "a body's extent", reason: ReasonNotAHead, spec: func(s *seriesSpec) { s.cols, s.rows = 160, 160; s.origin[0], s.origin[1] = -238.5, -238.5 }},
		{name: "a localizer", reason: ReasonLocalizer, edit: text(tagImageType, dataelem.CS, `ORIGINAL\PRIMARY\LOCALIZER`)},
		{name: "a short stack", reason: ReasonNotAVolume, spec: func(s *seriesSpec) { s.slices = 10 }},
		{name: "MR and CT", reason: ReasonNotAVolume, edit: onSlice(7, text(tagModality, dataelem.CS, "CT"))},
		{name: "slices far apart", reason: ReasonNotAVolume, spec: func(s *seriesSpec) { s.slices, s.spacing = 30, 8 }},
		{name: "no position", reason: ReasonMissingGeometry, edit: onSlice(3, func(t *testing.T, k int, ds *dataset.Dataset) {
			ds.Remove(tag.New(0x0020, 0x0032))
		})},
		{name: "another spacing", reason: ReasonMixedGeometry, edit: onSlice(3, text(tag.New(0x0028, 0x0030), dataelem.DS, `2\2`))},
		{name: "one place twice", reason: ReasonDuplicatePosition, edit: onSlice(3, text(tag.New(0x0020, 0x0032), dataelem.DS, `-118.5\-118.5\-115`))},
		{name: "a slice missing", reason: ReasonGap, series: func(s []*dataset.Dataset) []*dataset.Dataset {
			return append(append([]*dataset.Dataset(nil), s[:10]...), s[11:]...)
		}},
		{name: "a slice moved", reason: ReasonUnevenSpacing, edit: onSlice(10, text(tag.New(0x0020, 0x0032), dataelem.DS, `-118.5\-118.5\-74`))},
		{name: "a gantry tilt the positions do not show", reason: ReasonTilt, edit: text(tagGantryTilt, dataelem.DS, "15")},
		{name: "a tilt that is no number", reason: ReasonTilt, edit: text(tagGantryTilt, dataelem.DS, "15.0x")},
		{name: "a tilt other than the positions'", reason: ReasonTilt, spec: func(s *seriesSpec) { s.tilt = 15 }, edit: text(tagGantryTilt, dataelem.DS, "0")},
		{name: "slices stacked beyond any gantry's tilt", reason: ReasonTilt, spec: func(s *seriesSpec) { s.tilt = 40 }},
		{name: "a thin slab", reason: ReasonPartialHead, spec: func(s *seriesSpec) { s.slices, s.spacing = 20, 4 }},
		{name: "color", reason: ReasonUnsupportedPixels, edit: onSlice(0, text(tag.New(0x0028, 0x0004), dataelem.CS, "RGB"))},
		{name: "values that begin above bit 0", reason: ReasonUnsupportedPixels, edit: onSlice(4, func(t *testing.T, k int, ds *dataset.Dataset) {
			for at, v := range map[tag.Tag]byte{tag.New(0x0028, 0x0101): 12, tag.New(0x0028, 0x0102): 15} {
				ds.Remove(at)
				addTo(t, ds, uint32(at), dataelem.US, []byte{v, 0})
			}
		})},
		{name: "pixels cut short", reason: ReasonPixelsUnreadable, edit: onSlice(5, func(t *testing.T, k int, ds *dataset.Dataset) {
			e, _ := ds.Get(tagPixelData)
			b, _ := e.Bytes()
			ds.Remove(tagPixelData)
			if err := ds.Add(dataelem.NewDataElement(tagPixelData, dataelem.OW, b[:len(b)/2])); err != nil {
				t.Fatal(err)
			}
		})},
		{name: "no contrast", reason: ReasonNoHead, spec: func(s *seriesSpec) { s.phantom.sphere = 0.1 }},
		{name: "air cannot be stored", reason: ReasonFillNotRepresentable, spec: func(s *seriesSpec) { s.modality = "CT"; s.ctIntercept = 0 }},
		{name: "nothing", reason: ReasonNoSlices, series: func([]*dataset.Dataset) []*dataset.Dataset { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := smallSpec()
			if tc.spec != nil {
				tc.spec(&s)
			}
			if tc.edit != nil {
				s.edit = func(k int, ds *dataset.Dataset) { tc.edit(t, k, ds) }
			}
			series := buildSeries(t, s)
			if tc.series != nil {
				series = tc.series(series)
			}
			plan := decide(t, series, nil)
			wantRefused(t, plan, tc.reason)
			if plan.Measures.Evaluations != 0 {
				t.Errorf("a series turned down before the fit was fitted: %d evaluations", plan.Measures.Evaluations)
			}
		})
	}
}

// TestTooLargeIsRefusedUnread guards the bound on a series' size: a stack
// of more than 2³⁰ voxels is turned down from its attributes, before a pixel
// is read (these data sets have none).
func TestTooLargeIsRefusedUnread(t *testing.T) {
	s := seriesSpec{modality: "MR", rows: 2048, cols: 2048, slices: 257, pixel: 0.1, spacing: 0.4,
		origin: [3]float64{-102.4, -102.4, -51}}
	series := make([]*dataset.Dataset, s.slices)
	for k := range series {
		series[k] = sliceDataset(t, s, k, nil)
	}
	wantRefused(t, decide(t, series, nil), ReasonTooLarge)
}

// TestRefusalsAfterTheFit guards the gate: a ball is no head (the fit has
// to shrink the template past any head), a head with no face where the
// template has one leaves the mask on air, and a template whose mask covers
// its brain has that part cut away before the mask is placed.
func TestRefusalsAfterTheFit(t *testing.T) {
	t.Run("a ball", func(t *testing.T) {
		t.Parallel()
		s := smallSpec()
		s.phantom.sphere = 45
		wantRefused(t, decide(t, buildSeries(t, s), nil), ReasonFitTooPoor)
	})
	t.Run("no face", func(t *testing.T) {
		t.Parallel()
		s := smallSpec()
		s.phantom.noFace = true
		wantRefused(t, decide(t, buildSeries(t, s), nil), ReasonMaskOutsideHead)
	})
	t.Run("a mask over the brain", func(t *testing.T) {
		t.Parallel()
		// The clearance from the brain cuts such a mask back before it is
		// placed: no masked voxel is the template's brain, and the series
		// is defaced with what is left.
		bad := buildPhantomTemplate(func(p [3]float64) bool { return phantomFace(p) || phBrain.contains(p) })
		plan := decide(t, buildSeries(t, smallSpec()), bad)
		if plan.Outcome != Defaced || plan.Measures.VoxelsInBrain != 0 {
			t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
		}
	})
}

// TestReasonsSayWhetherTheyApply guards the split a setting that requires
// defacing relies on: a series out of scope is not held as a head that
// failed, and images that may show a face the engine did not remove are. A
// localizer is of the second kind: a sagittal scout shows the profile, and
// one read as out of scope would let the head series it is filed in be
// archived with its face. Every reason is on one side.
func TestReasonsSayWhetherTheyApply(t *testing.T) {
	out := []Reason{ReasonNoSlices, ReasonNotAHead, ReasonNotAVolume}
	held := []Reason{ReasonLocalizer, ReasonMissingGeometry, ReasonMixedGeometry, ReasonDuplicatePosition, ReasonGap,
		ReasonUnevenSpacing, ReasonTilt, ReasonTooLarge, ReasonPartialHead, ReasonUnsupportedPixels,
		ReasonPixelsUnreadable, ReasonNoHead, ReasonFitTooPoor, ReasonMaskOutsideHead, ReasonMaskInBrain,
		ReasonOutsideProvenSize,
		ReasonFaceLeft,
		ReasonFillNotRepresentable}
	for _, r := range out {
		if r.Applies() {
			t.Errorf("%s applies; it is out of scope", r)
		}
	}
	for _, r := range held {
		if !r.Applies() {
			t.Errorf("%s does not apply; it may show a face that was not removed", r)
		}
	}
	if len(out)+len(held) != len(Reasons()) {
		t.Errorf("%d reasons are judged here, of %d", len(out)+len(held), len(Reasons()))
	}
}

// TestReasonsListsEveryReason guards the closed list: each constant of type
// Reason the package declares is in Reasons once, read from the source
// itself, so a reason added without the list fails here and is not left out
// of what the pipeline is checked to do for every reason.
func TestReasonsListsEveryReason(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "gate.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []Reason
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		if typ, ok := spec.Type.(*ast.Ident); !ok || typ.Name != "Reason" {
			return true
		}
		word, err := strconv.Unquote(spec.Values[0].(*ast.BasicLit).Value)
		if err != nil {
			t.Fatal(err)
		}
		declared = append(declared, Reason(word))
		return true
	})
	if len(declared) == 0 || !slices.Equal(declared, Reasons()) {
		t.Fatalf("the reasons declared are %v; listed are %v", declared, Reasons())
	}
}

// TestCorpusSlicesAreNotVolumes guards a real file from the public pydicom
// corpus: a single MR slice and a single CT slice are each refused as not a
// volume, the reason for a series out of scope.
func TestCorpusSlicesAreNotVolumes(t *testing.T) {
	for _, name := range []string{"MR_small.dcm", "CT_small.dcm"} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name)) // #nosec G304 -- a test's own file names.
			if err != nil {
				t.Fatal(err)
			}
			df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			plan := decide(t, []*dataset.Dataset{df.GetDataset()}, nil)
			wantRefused(t, plan, ReasonNotAVolume)
			if plan.Reason.Applies() {
				t.Errorf("a single slice is held as a head that failed")
			}
			if !hasWord(plan.Detail, "1 slices") {
				t.Errorf("the detail %q does not say how many slices", plan.Detail)
			}
		})
	}
}
