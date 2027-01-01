// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"fmt"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestTwoHeadsAreNeverDefacedAsOne guards a view with two heads, as of a
// parent holding a child or of a sheet of test objects: one alone can be
// fitted, so the series is refused. Defaced by the first, it was recorded
// defaced with the other's face in it.
func TestTwoHeadsAreNeverDefacedAsOne(t *testing.T) {
	two := scene{trunk: true, second: &[3]float64{250, 0, 0}}
	for _, modality := range []string{"MR", "CT"} {
		t.Run(modality, func(t *testing.T) {
			v := wideView(modality, "WHOLEBODY", -300, 140)
			v.lo[0], v.hi[0] = -130, 370
			wantRefused(t, decideEmbedded(t, scan(t, two, v)), ReasonHeadNotFoundInView)
		})
	}
}

// slabView is a sagittal view width millimeters wide through the middle of the
// head and the neck, from z lowest to highest.
func slabView(modality string, width, lowest, highest float64) view {
	return turnedView(view{modality: modality, part: "CSPINE", lo: [3]float64{-width / 2, -140, lowest}, hi: [3]float64{width / 2, 130, highest},
		pixel: 3, spacing: 3}, [3]float64{0, 1, 0}, [3]float64{0, 0, -1}, false)
}

// TestSlabNarrowerThanAHeadMayHoldOne guards a stack of the cervical spine
// thick enough to be looked at and narrower than the head, which goes on
// beyond it on both sides: one that reaches the eyes is held, and one that ends
// at the base of the skull, as an ordinary one does, is left alone.
func TestSlabNarrowerThanAHeadMayHoldOne(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    view
		want Reason
	}{
		{"MR to the forehead", slabView("MR", 110, -200, 40), ReasonHeadNotFoundInView},
		{"CT to the forehead", slabView("CT", 110, -200, 40), ReasonHeadNotFoundInView},
		{"CT of the whole head", slabView("CT", 130, -200, 130), ReasonHeadNotFoundInView},
		{"MR of the whole head", slabView("MR", 110, -200, 130), ReasonHeadNotFoundInView},
		{"MR to the skull's base", slabView("MR", 110, -260, -60), ReasonNotAHead},
		{"CT to the skull's base", slabView("CT", 120, -260, -60), ReasonNotAHead},
		{"MR of the trunk", slabView("MR", 110, -700, -380), ReasonNotAHead},
		{"CT of the trunk", slabView("CT", 110, -850, -450), ReasonNotAHead},
	} {
		t.Run(tc.name, func(t *testing.T) { wantRefused(t, decideEmbedded(t, scan(t, onTable, tc.v)), tc.want) })
	}
}

// TestCTThatIsNotInHounsfieldUnitsIsNotJudged guards a CT stored with no
// rescale, air at 0 (PS3.3 C.11.1.1.2 has Rescale Type say HU, and some say
// nothing): every limit the look uses is in HU, so that no head is found says
// nothing. Labeled as a part near the head it is held, and as the chest the
// label stands.
func TestCTThatIsNotInHounsfieldUnitsIsNotJudged(t *testing.T) {
	for part, want := range map[string]Reason{"CSPINE": ReasonHeadNotFoundInView, "": ReasonHeadNotFoundInView, "CHEST": ReasonNotAHead} {
		series := scan(t, onTable, wideView("CT", part, -300, 140))
		for _, ds := range series {
			setText(t, ds, tag.New(0x0028, 0x1052), dataelem.DS, "0")
		}
		wantRefused(t, decideEmbedded(t, series), want)
	}
}

// TestSeriesOfManyOrientationsIsNotJudgedByAFew guards the bound on the
// orientations looked at, and an orientation whose pixels cannot be read: a
// head in one that was not looked at is not said not to be there, and the
// others are looked at all the same.
func TestSeriesOfManyOrientationsIsNotJudgedByAFew(t *testing.T) {
	stack := func(tilt float64, spacing float64) []*dataset.Dataset {
		sin, cos := sincosOf(tilt)
		return scan(t, scene{ball: 40}, turnedView(view{modality: "MR", part: "CSPINE", lo: [3]float64{-60, -60, -60}, hi: [3]float64{60, 60, 60}, pixel: 6, spacing: spacing},
			[3]float64{1, 0, 0}, [3]float64{0, cos, sin}, false))
	}
	var many []*dataset.Dataset
	for i := range maxLooks + 1 {
		many = append(many, stack(float64(10*i), 6)...)
	}
	wantRefused(t, decideEmbedded(t, many), ReasonHeadNotFoundInView)

	broken := stack(20, 2)
	for _, ds := range broken {
		ds.Remove(tagPixelData)
		if err := ds.Add(dataelem.NewDataElement(tagPixelData, dataelem.OW, []byte{0, 0})); err != nil {
			t.Fatal(err)
		}
	}
	head := scan(t, onTable, neckView("MR", "CSPINE", 5))
	wantRefused(t, decideEmbedded(t, append(broken, head...)), ReasonMixedGeometry)
	wantRefused(t, decideEmbedded(t, broken), ReasonPixelsUnreadable)
	for _, ds := range append(broken, head...) {
		setText(t, ds, tagBodyPart, dataelem.CS, "CHEST")
	}
	wantRefused(t, decideEmbedded(t, append(broken, head...)), ReasonMixedGeometry)
}

// TestABackIsNoSlabOfAHead guards ordinary scans of the spine, which are
// tissue from one side of the view to the other as a slab of a head is, and
// get shallower where the back curves or the waist begins: archived as they
// came. The ones with no section free at the sides once ended the engine in a
// panic.
func TestABackIsNoSlabOfAHead(t *testing.T) {
	for _, modality := range []string{"CT", "MR"} {
		for _, part := range []string{"SPINE", "CSPINE", "WHOLEBODY"} {
			for _, back := range [][3]float64{{190, 150, 1}, {160, 120, 1}, {160, 125, 200}, {155, 125, 200}, {170, 150, 150}, {200, 150, 200}, {185, 130, 250}} {
				t.Run(fmt.Sprintf("%s %s %v", modality, part, back), func(t *testing.T) {
					sc := scene{back: &back}
					slab := turnedView(view{modality: modality, part: part, lo: [3]float64{-60, -180, -180}, hi: [3]float64{60, 100, 180}, pixel: 4, spacing: 5},
						[3]float64{0, 1, 0}, [3]float64{0, 0, -1}, false)
					wantRefused(t, decideEmbedded(t, scan(t, sc, slab)), ReasonNotAHead)
					axial := view{modality: modality, part: part, lo: [3]float64{-80, -150, -180}, hi: [3]float64{80, 90, 180}, pixel: 4, spacing: 5}
					wantRefused(t, decideEmbedded(t, scan(t, sc, axial)), ReasonNotAHead)
				})
			}
		}
	}
}
