// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"context"
	"math"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// The patients the tests scan.
var (
	// onTable is a whole patient on his back, his head in a holder.
	onTable = scene{trunk: true, table: &[3]float64{0, 130, 0}, holder: true}
	// armsUp is the same with the arms stretched above the head, apart from
	// it, and armsBeside with them lying against it.
	armsUp     = scene{trunk: true, table: &[3]float64{0, 130, 0}, holder: true, arms: "up"}
	armsBeside = scene{trunk: true, table: &[3]float64{0, 130, 0}, holder: true, arms: "beside"}
	// handsUp is the patient with his hands held at his ears.
	handsUp = scene{trunk: true, table: &[3]float64{0, 130, 0}, arms: "hands"}
	// prone lies face down and onSide on his right side, the table there.
	prone  = scene{trunk: true, table: &[3]float64{0, -135, 0}}
	onSide = scene{trunk: true, table: &[3]float64{-240, 0, 0}}
)

// neckView is a view of 260 mm a side from the upper chest to above the head.
func neckView(modality, part string, spacing float64) view {
	return view{modality: modality, part: part, lo: [3]float64{-130, -130, -200}, hi: [3]float64{130, 130, 120}, pixel: 3, spacing: spacing}
}

// legView is an axial view, side millimeters to each side, from under the foot
// to highest above the ankle.
func legView(modality, part string, side, highest float64) view {
	return view{modality: modality, part: part, lo: [3]float64{-side, -side - 20, -90}, hi: [3]float64{side, side - 20, highest}, pixel: 4, spacing: 5}
}

// turnedView is v with its images' rows and columns along those given.
func turnedView(v view, row, column [3]float64, reversed bool) view {
	v.row, v.column, v.reversed = row, column, reversed
	return v
}

// TestHeadIsFoundWhateverTheLabelAndTheView guards heads that were archived
// with their face because the series names another part of the body or its
// field of view is wider than a head's: each is found, fitted where it lies
// and defaced. Each is refused as not_a_head without the look for a head.
func TestHeadIsFoundWhateverTheLabelAndTheView(t *testing.T) {
	for i, tc := range []struct {
		name string
		sc   scene
		v    view
	}{
		{"head and neck, 500 mm", onTable, wideView("CT", "HEADNECK", -300, 140)},
		{"whole body, MR, no label", onTable, wideView("MR", "", -900, 160)},
		{"whole body, CT", onTable, wideView("CT", "WHOLEBODY", -900, 160)},
		{"cervical spine", onTable, neckView("MR", "CSPINE", 3)},
		{"chest with the head, thick slices", onTable, wideView("CT", "CHEST", -450, 140)},
		{"a label not known, 500 mm", onTable, wideView("CT", "KOPF", -300, 140)},
		{"arms above the head", armsUp, wideView("MR", "CHEST", -450, 260)},
		{"arms against the head", armsBeside, wideView("CT", "CHEST", -450, 260)},
		{"hands at the ears, CT", handsUp, wideView("CT", "CHEST", -450, 160)},
		{"hands at the ears, MR", handsUp, wideView("MR", "", -450, 160)},
		{"prone, feet first", prone, turnedView(wideView("CT", "CHEST", -400, 140), [3]float64{1, 0, 0}, [3]float64{0, -1, 0}, false)},
		{"on a side", onSide, turnedView(wideView("CT", "ABDOMEN", -400, 140), [3]float64{0, 1, 0}, [3]float64{-1, 0, 0}, true)},
		{"sagittal", onTable, turnedView(neckView("MR", "SPINE", 3), [3]float64{0, 1, 0}, [3]float64{0, 0, -1}, false)},
		{"oblique", onTable, turnedView(neckView("CT", "CSPINE", 3), [3]float64{1, 0, 0}, [3]float64{0, 0.9396926, 0.3420201}, false)},
	} {
		if slowBuild && i != 0 {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			series := scan(t, tc.sc, tc.v)
			plan, err := Decide(context.Background(), series, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if e := pointError(plan.Transform, sceneToTemplate()); plan.Outcome != Defaced || e > 5 {
				t.Fatalf("the plan is %s, the fit off by %.1f mm: %+v", plan, e, plan.Measures)
			}
			wantOnlyTheMaskFilled(t, series, plan)
		})
	}
}

// TestFaceLeftInAWideViewIsSeen guards the look at the result and at the head's
// surface where the head is a part of a wider view: with the trunk, the arms
// and the hands around it a chin left is still seen, and so is a template 2 cm
// ahead of the face, while a good result passes.
func TestFaceLeftInAWideViewIsSeen(t *testing.T) {
	at := sceneToTemplate()
	for name, sc := range map[string]scene{"arms up": armsUp, "hands at the ears": handsUp} {
		for _, modality := range []string{"CT", "MR"} {
			series := scan(t, sc, wideView(modality, "CHEST", -450, 160))
			if m, _, r := judgedResult(t, series, at, nil, nil); r != nil || m.Moved[2] < 2*landmarks[2].least {
				t.Errorf("%s, %s: a good result is %v: %+v", name, modality, r, m)
			}
			if m, _, r := judgedResult(t, series, at, withoutSlicesUnder(-85), nil); r == nil || r.reason != ReasonFaceLeft || m.Moved[2] != 0 {
				t.Errorf("%s, %s: a chin left is %v: %+v", name, modality, r, m)
			}
			if m, _, r := judgedResult(t, series, shiftedBy(at, [3]float64{0, 20, 0}), nil, nil); r == nil || r.reason != ReasonFitTooPoor {
				t.Errorf("%s, %s: a template 20 mm ahead is %v: %+v", name, modality, r, m)
			}
		}
	}
}

// wantOnlyTheMaskFilled applies plan to series and fails the test unless the
// pixels under its masks hold the fill and every other byte is as it was.
func wantOnlyTheMaskFilled(t *testing.T, series []*dataset.Dataset, plan *Plan) {
	t.Helper()
	out, err := Apply(series, plan)
	if err != nil {
		t.Fatal(err)
	}
	bytesOf := func(ds *dataset.Dataset) []byte {
		px, err := ds.DecodedPixelData()
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Clone(px)
	}
	want := make([][]byte, len(series))
	for i, ds := range series {
		want[i] = bytesOf(ds)
	}
	filled := 0
	for _, e := range plan.Edits {
		info, err := series[e.Source].GetPixelDataInfo()
		if err != nil {
			t.Fatal(err)
		}
		for _, mask := range e.Masks {
			for _, run := range mask.Runs {
				for x := run.X; x < run.X+run.Length; x++ {
					at := 2 * (run.Y*info.Columns + x)
					want[e.Source][at], want[e.Source][at+1] = byte(e.Fill), byte(e.Fill>>8) // #nosec G115 -- the two bytes of a 16 bit value.
					filled++
				}
			}
		}
	}
	if filled == 0 {
		t.Error("nothing is filled")
	}
	for i := range out {
		if !bytes.Equal(bytesOf(out[i]), want[i]) {
			t.Errorf("image %d differs from the received one outside the mask, or is not filled under it", i)
		}
	}
}

// TestViewWithoutAHeadIsLeftAlone guards the other cost: ordinary scans of
// other parts, whose end may look round or show the chin, are archived as they
// came. One held here would be held at every site that scans chests.
func TestViewWithoutAHeadIsLeftAlone(t *testing.T) {
	ball := scene{ball: 90}
	one := scene{shoulder: true}
	shoulderView := func(modality string) view {
		return view{modality: modality, part: "SHOULDER", lo: [3]float64{100, -110, -130}, hi: [3]float64{300, 110, 110}, pixel: 3, spacing: 3}
	}
	spineView := func(modality string) view {
		return view{modality: modality, part: "CSPINE", lo: [3]float64{-110, -120, -250}, hi: [3]float64{110, 120, -70}, pixel: 3, spacing: 3}
	}
	for _, tc := range []struct {
		name string
		sc   scene
		v    view
	}{
		{"chest to the shoulders, CT", onTable, wideView("CT", "CHEST", -500, -150)},
		{"chest to the shoulders, MR", onTable, wideView("MR", "CHEST", -500, -150)},
		{"chest to the chin, CT", onTable, wideView("CT", "CHEST", -500, -120)},
		{"chest to the chin, no label", onTable, wideView("MR", "", -500, -120)},
		{"chest to the mouth, CT", onTable, wideView("CT", "CHEST", -500, -90)},
		{"chest with the arms up, CT", armsUp, wideView("CT", "CHEST", -500, -125)},
		{"chest with the arms up, MR", armsUp, wideView("MR", "CHEST", -500, -125)},
		{"abdomen, CT", onTable, wideView("CT", "ABDOMEN", -700, -380)},
		{"abdomen, MR", onTable, wideView("MR", "ABDOMEN", -700, -380)},
		{"pelvis", onTable, wideView("CT", "PELVIS", -900, -500)},
		{"cervical spine, CT", onTable, spineView("CT")},
		{"cervical spine, MR", onTable, spineView("MR")},
		{"shoulder, CT", one, shoulderView("CT")},
		{"shoulder, MR", one, shoulderView("MR")},
		{"round phantom, CT", ball, wideView("CT", "CHEST", -120, 120)},
		{"round phantom, MR", ball, wideView("MR", "", -120, 120)},
		{"chest with the arms at the sides of the neck, MR", armsBeside, wideView("MR", "CHEST", -500, -125)},
		{"an angiography of the chest", scene{trunk: true, vessels: true}, wideView("MR", "CHEST", -500, -150)},
		{"a leg to the calf, CT", scene{legs: 1}, legView("CT", "EXTREMITY", 150, 220)},
		{"a leg to above the calf, CT", scene{legs: 1}, legView("CT", "EXTREMITY", 150, 250)},
		{"a leg to the calf, MR", scene{legs: 1}, legView("MR", "EXTREMITY", 150, 220)},
		{"both legs, CT", scene{legs: 2}, legView("CT", "EXTREMITY", 250, 240)},
		{"both legs to above the knee, CT", scene{legs: 2}, legView("CT", "", 250, 480)},
		{"both legs, MR, no label", scene{legs: 2}, legView("MR", "", 250, 240)},
		{"a slab through the spine", onTable, turnedView(view{modality: "MR", part: "CSPINE", lo: [3]float64{-30, -130, -200}, hi: [3]float64{30, 130, 90},
			pixel: 3, spacing: 3}, [3]float64{0, 1, 0}, [3]float64{0, 0, -1}, false)},
	} {
		t.Run(tc.name, func(t *testing.T) { wantRefused(t, decideEmbedded(t, scan(t, tc.sc, tc.v)), ReasonNotAHead) })
	}
}

// decideEmbedded is Decide with the embedded template.
func decideEmbedded(t *testing.T, series []*dataset.Dataset) *Plan {
	t.Helper()
	plan, err := Decide(context.Background(), series, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// TestHeadThatCannotBeToldIsHeld guards the views that may hold a head none
// can be told from the rest of: arms lying against the head in an MR, and a
// wide view labeled as the head or the neck that shows none. The reason is one
// that applies, so they are held where defacing is required.
func TestHeadThatCannotBeToldIsHeld(t *testing.T) {
	for name, series := range map[string][]*dataset.Dataset{
		"arms against the head":     scan(t, armsBeside, wideView("MR", "", -450, 260)),
		"the same, as the chest":    scan(t, armsBeside, wideView("MR", "CHEST", -450, 260)),
		"a neck that shows no head": scan(t, onTable, wideView("CT", "NECK", -500, -120)),
	} {
		plan := decideEmbedded(t, series)
		t.Logf("%s: %s", name, plan)
		wantRefused(t, plan, ReasonHeadNotFoundInView)
		if !plan.Reason.Applies() {
			t.Errorf("%s: %s is out of scope", name, plan.Reason)
		}
	}
}

// TestIrregularStackOfAnotherPartIsLookedAt guards a series labeled as the
// chest whose slices make no regular stack, as one with a slice missing or two
// reconstructions in one: without a head it is archived, and with one it is
// refused for its stack, not archived with the face.
func TestIrregularStackOfAnotherPartIsLookedAt(t *testing.T) {
	missing := func(s []*dataset.Dataset) []*dataset.Dataset { return append(s[:20:20], s[21:]...) }
	twice := func(s []*dataset.Dataset) []*dataset.Dataset { return append(s[:len(s):len(s)], s...) }
	chest, head := wideView("CT", "CHEST", -500, -150), wideView("CT", "CHEST", -300, 140)
	wantRefused(t, decideEmbedded(t, missing(scan(t, onTable, chest))), ReasonNotAHead)
	wantRefused(t, decideEmbedded(t, twice(scan(t, onTable, chest))), ReasonNotAHead)
	wantRefused(t, decideEmbedded(t, missing(scan(t, onTable, head))), ReasonGap)
	wantRefused(t, decideEmbedded(t, twice(scan(t, onTable, head))), ReasonDuplicatePosition)
}

// TestImagesThatCannotBeLookedAtGoByTheirLabel guards a series whose pixels
// do not say whether a head is in it: one labeled as the chest is archived, and
// one labeled as a part scanned with the head in view is refused with why.
func TestImagesThatCannotBeLookedAtGoByTheirLabel(t *testing.T) {
	for part, want := range map[string]Reason{"CHEST": ReasonNotAHead, "CSPINE": ReasonMissingGeometry, "WHOLEBODY": ReasonMissingGeometry} {
		s := smallSpec()
		s.edit = func(_ int, ds *dataset.Dataset) {
			setText(t, ds, tagBodyPart, dataelem.CS, part)
			ds.Remove(tag.New(0x0020, 0x0032))
		}
		wantRefused(t, decide(t, buildSeries(t, s), nil), want)
	}
}

// TestBodyPartsAgreeWithWhatMayShowAFace guards that what a masked key is
// refused and what the defacing looks at read one list: a part near the head
// may show a face in every image, one that is looked at without being near it
// only where its series holds a head, and one that shows no face never.
func TestBodyPartsAgreeWithWhatMayShowAFace(t *testing.T) {
	image := func(part string) *dataset.Dataset {
		ds := dataset.NewDataset()
		setText(t, ds, tagModality, dataelem.CS, "CT")
		if part != "" {
			setText(t, ds, tagBodyPart, dataelem.CS, part)
		}
		return ds
	}
	for part, kind := range bodyParts {
		if headParts[part] {
			t.Errorf("%s is the head's and another part", part)
		}
		ds := image(part)
		if got := MayShowFace(ds); got != (kind >= partSpine) {
			t.Errorf("%s: may show a face %v", part, got)
		}
		if got := MayReachHead(ds); got != (kind < partSpine) {
			t.Errorf("%s: may reach the head %v", part, got)
		}
	}
	for _, tc := range []struct {
		parts []string
		want  bodyPart
	}{
		{[]string{"HEAD", ""}, partHead},
		{[]string{"KNEE", "FOOT"}, partFaceless},
		{[]string{"KNEE", "CHEST"}, partElsewhere},
		{[]string{"CHEST", ""}, partNear},
		{[]string{"KNEE", "HEAD"}, partNear},
	} {
		var series []*dataset.Dataset
		for _, p := range tc.parts {
			series = append(series, image(p))
		}
		if got := seriesPart(series); got != tc.want {
			t.Errorf("a series labeled %q is %d; want %d", tc.parts, got, tc.want)
		}
	}
}

// TestSectorOfAgreesWithTheAngle guards the shares of a turn a skull is
// looked for in against package math's angle.
func TestSectorOfAgreesWithTheAngle(t *testing.T) {
	for degree := range 360 {
		a := (float64(degree) + 0.5) * math.Pi / 180
		if got, want := sectorOf(3*math.Cos(a), 3*math.Sin(a)), degree*ringSectors/360; got != want {
			t.Errorf("%d degrees is sector %d; want %d", degree, got, want)
		}
	}
}
