// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"
)

// addTo adds an element to ds, its text padded to an even length.
func addTo(t testing.TB, ds *dataset.Dataset, at uint32, vr dataelem.VR, value any) {
	t.Helper()
	if s, ok := value.(string); ok {
		if len(s)%2 == 1 {
			s += " "
		}
		value = []byte(s)
	}
	if err := ds.Add(dataelem.NewDataElement(tag.Tag(at), vr, value)); err != nil {
		t.Fatal(err)
	}
}

// enhancedCT is the CT series s lays out as one Enhanced CT image, a frame a
// slice. Frame k is stored under an intercept of its own, intercepts[k mod
// len(intercepts)], in its Pixel Value Transformation functional group (PS3.3
// C.7.6.16.2.9).
func enhancedCT(t testing.TB, s seriesSpec, intercepts []float64) *dataset.Dataset {
	t.Helper()
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	ds := sliceDataset(t, s, 0, nil)
	for _, at := range []uint32{0x00080016, 0x00200032, 0x00200037, 0x00280030, 0x00281052, 0x00281053} {
		ds.Remove(tag.Tag(at))
	}
	addTo(t, ds, 0x00080016, dataelem.UI, "1.2.840.10008.5.1.4.1.1.2.1\x00")
	addTo(t, ds, 0x00280008, dataelem.IS, strconv.Itoa(s.slices))
	group := func(in *dataset.Dataset, at uint32, fill func(*dataset.Dataset)) {
		inner := dataset.NewDataset()
		fill(inner)
		addTo(t, in, at, dataelem.SQ, sequence.NewFromItems(inner))
	}
	shared := dataset.NewDataset()
	group(shared, 0x00209116, func(in *dataset.Dataset) { addTo(t, in, 0x00200037, dataelem.DS, `1\0\0\0\1\0`) })
	group(shared, 0x00289110, func(in *dataset.Dataset) {
		addTo(t, in, 0x00180050, dataelem.DS, f(s.spacing))
		addTo(t, in, 0x00280030, dataelem.DS, f(s.pixel)+`\`+f(s.pixel))
	})
	var pixels []byte
	var frames []sequence.Item
	for k, slice := range buildSeries(t, s) {
		intercept := intercepts[k%len(intercepts)]
		px, err := slice.DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at < len(px); at += 2 {
			hu := float64(binary.LittleEndian.Uint16(px[at:])) + s.ctIntercept
			pixels = binary.LittleEndian.AppendUint16(pixels, uint16(math.Round(hu-intercept))) // #nosec G115 -- the head's values are -1000 to 1200.
		}
		item := dataset.NewDataset()
		pos := s.stackPoint(0, 0, k)
		group(item, 0x00209113, func(in *dataset.Dataset) {
			addTo(t, in, 0x00200032, dataelem.DS, f(pos[0])+`\`+f(pos[1])+`\`+f(pos[2]))
		})
		group(item, 0x00289145, func(in *dataset.Dataset) {
			addTo(t, in, 0x00281052, dataelem.DS, f(intercept))
			addTo(t, in, 0x00281053, dataelem.DS, "1")
		})
		frames = append(frames, item)
	}
	addTo(t, ds, 0x52009229, dataelem.SQ, sequence.NewFromItems(shared))
	addTo(t, ds, 0x52009230, dataelem.SQ, sequence.NewFromItems(frames...))
	addTo(t, ds, 0x7FE00010, dataelem.OW, pixels)
	return ds
}

// runsByFrame is the plan's masked runs by frame of a multi-frame image (by
// data set when the series is one image a slice), whatever edit they are in.
func runsByFrame(plan *Plan, multi bool) map[int][]dataset.PixelRun {
	out := map[int][]dataset.PixelRun{}
	for _, e := range plan.Edits {
		for _, m := range e.Masks {
			at := e.Source
			if multi {
				at = m.Frame
			}
			out[at] = append(out[at], m.Runs...)
		}
	}
	return out
}

// TestEachFrameIsReadAndFilledByItsOwnRescale guards an enhanced image whose
// frames have rescales of their own: it is fitted and masked as the same
// head in single frames is, and every masked pixel reads -1000 HU under its
// own frame's rescale, no other pixel changed. The same holds for the image
// compressed, which keeps its lossless syntax.
func TestEachFrameIsReadAndFilledByItsOwnRescale(t *testing.T) {
	t.Parallel()
	s := smallSpec()
	s.modality, s.ctIntercept, s.phantom.drift = "CT", -1024, -0.6
	single := decide(t, buildSeries(t, s), nil)
	intercepts := []float64{-1024, -3000}
	native := enhancedCT(t, s, intercepts)
	rle := native.Clone()
	if err := rle.CompressRLELosslessInPlace(); err != nil {
		t.Fatal(err)
	}
	for name, ds := range map[string]*dataset.Dataset{"native": native, "RLE": rle} {
		plan := decide(t, []*dataset.Dataset{ds}, nil)
		if plan.Outcome != Defaced {
			t.Fatalf("%s: the plan is %s (%+v)", name, plan, plan.Measures)
		}
		runs := runsByFrame(plan, true)
		if !reflect.DeepEqual(runs, runsByFrame(single, false)) || plan.Measures != single.Measures {
			t.Errorf("%s: the enhanced image is masked otherwise than its single frames: %+v, %+v", name, plan.Measures, single.Measures)
		}
		out, err := Apply([]*dataset.Dataset{ds}, plan)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := out[0].TransferSyntaxUID(), ds.TransferSyntaxUID(); got != want {
			t.Errorf("%s: the defaced image is written as %s, not %s", name, got, want)
		}
		before, _ := ds.DecodedPixelData()
		after, err := out[0].DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		masked := make([]bool, len(before)/2)
		for k, rs := range runs {
			for _, r := range rs {
				for i := range r.Length {
					masked[(k*s.rows+r.Y)*s.cols+r.X+i] = true
				}
			}
		}
		var wrong, filled int
		for at, in := range masked {
			was, is := binary.LittleEndian.Uint16(before[2*at:]), binary.LittleEndian.Uint16(after[2*at:])
			if !in {
				if was != is {
					wrong++
				}
				continue
			}
			filled++
			if float64(is)+intercepts[at/(s.rows*s.cols)%2] != fillCT {
				wrong++
			}
		}
		if filled == 0 || wrong != 0 {
			t.Errorf("%s: %d pixels are wrong, %d filled", name, wrong, filled)
		}
	}
}

// TestTooManyFillsAreRefused guards the bound on the work a hostile image
// can ask for: one whose every frame stores air as another value is turned
// down past maxFills, before a pixel is read.
func TestTooManyFillsAreRefused(t *testing.T) {
	s := smallSpec()
	s.modality, s.ctIntercept = "CT", -1024
	s.rows, s.cols, s.pixel = 48, 48, 5
	s.slices, s.spacing = maxFills+1, 1.2
	intercepts := make([]float64, s.slices)
	for k := range intercepts {
		intercepts[k] = -1024 - float64(k)
	}
	plan := decide(t, []*dataset.Dataset{enhancedCT(t, s, intercepts)}, nil)
	wantRefused(t, plan, ReasonUnsupportedPixels)
	if !hasWord(plan.Detail, fmt.Sprint(maxFills)) {
		t.Errorf("the detail %q does not give the bound", plan.Detail)
	}
}

// TestTiltOfAFrameIsComparedWithThePositions guards the tilt an Enhanced CT
// image declares for its frames: it has to be the one their positions show, in
// size and, where the patient's position says what was up, in sign (PS3.3
// C.8.15.3.3: negative when the top of the gantry leans away from where the
// table enters it). The slices here step toward the back as they go up the
// patient: the top of the gantry leans toward the feet, where the table enters
// for a patient lying head first.
func TestTiltOfAFrameIsComparedWithThePositions(t *testing.T) {
	s := smallSpec()
	s.modality, s.ctIntercept, s.tilt = "CT", -1024, 10
	s.rows, s.cols, s.pixel = 48, 48, 5
	for _, tc := range []struct {
		position, tilt string
		shared         bool
		ok             bool
	}{
		{"HFS", "10", false, true},
		{"HFS", "10.4", false, true},
		{"HFS", "-10", false, false},
		{"HFS", "0", false, false},
		{"HFS", "15", false, false},
		{"HFP", "-10", false, true},
		{"HFP", "10", false, false},
		{"FFS", "-10", false, true},
		{"FFS", "10", false, false},
		{"FFP", "10", false, true},
		{"", "10", false, true},
		{"", "-10", false, true},
		{"HFDR", "-10", false, true},
		{"", "0", false, false},
		{"HFS", "10", true, true},
		{"HFS", "-10", true, false},
	} {
		ds := enhancedCT(t, s, []float64{-1024})
		if tc.position != "" {
			addTo(t, ds, 0x00185100, dataelem.CS, tc.position)
		}
		items := ds.Items(tagPerFrameGroups)[20:21]
		if tc.shared {
			items = ds.Items(tagSharedGroups)
		}
		details := dataset.NewDataset()
		addTo(t, details, uint32(tagGantryTilt), dataelem.DS, tc.tilt)
		addTo(t, items[0], uint32(tagCTDetails), dataelem.SQ, sequence.NewFromItems(details))
		_, r := assembled([]*dataset.Dataset{ds})
		if tc.ok && r != nil || !tc.ok && (r == nil || r.reason != ReasonTilt) {
			t.Errorf("position %q, tilt %s, shared %t: %v; want it taken %t", tc.position, tc.tilt, tc.shared, r, tc.ok)
		}
	}
}
