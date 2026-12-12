// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// Elements of an overlay group (PS3.3 C.9.2), by element number.
const (
	overlayBitsAllocated = 0x0100
	overlayBitPosition   = 0x0102
	overlayData          = 0x3000
)

// tagHighBit is High Bit (0028,0102), the top bit of the image's stored
// bits (PS3.3 C.7.6.3.1.1).
const tagHighBit = 0x00280102

// The overlay groups: 6000 to 601E, even (PS3.5 7.6); an odd group is
// private.
const (
	firstOverlayGroup = 0x6000
	lastOverlayGroup  = 0x601E
)

// embeddedOverlays returns the bits of native Pixel Data that hold an
// overlay the profile removes, with an entry for each in the record.
//
// An overlay need not be a plane of its own: with Overlay Bits Allocated
// above 1 and an Overlay Bit Position outside the bits stored, it is
// a bit of every sample, and the group has no Overlay Data, or an empty
// one (PS3.5 8.1.2, retired). A rule that removes Overlay Data (PS3.15 Table E.1-1, X) then
// finds nothing to remove, and the text the overlay drew stays in the
// pixels, which a renderer that shows overlays draws. So the decision for
// the group's Overlay Data decides its bit: kept when the profile keeps
// the data, the file held when it holds it, and the bit cleared for any
// other action, as nothing short of clearing takes the overlay out.
// Encapsulated pixels carry no such bit (the standard allows it in native
// Pixel Data only).
func (r *run) embeddedOverlays(info *dataset.PixelDataInfo) ([]int, error) {
	ds := r.top
	if compress.IsEncapsulated(ds.TransferSyntaxUID()) {
		return nil, nil
	}
	// The stored bits run from High Bit down Bits Stored bits (PS3.5
	// 8.1.2, PS3.3 C.7.6.3.1.1): the unused bits are below them as well as
	// above them when High Bit is not Bits Stored - 1.
	high := info.BitsStored - 1
	if v, ok := ds.Uint(tag.Tag(tagHighBit)); ok {
		high = int(v)
	}
	low := high - info.BitsStored + 1
	var bits []int
	seen := map[uint16]bool{}
	cleared := map[int]bool{}
	for _, t := range ds.Tags() {
		g := t.Group()
		if g < firstOverlayGroup || g > lastOverlayGroup || g%2 == 1 || seen[g] {
			continue
		}
		seen[g] = true
		// Overlay Data, when the group has it, is not looked at: an empty
		// one is drawn from the bit by a renderer all the same, and
		// clearing a bit no sample uses for the image changes nothing of
		// the image.
		allocated, okA := ds.Uint(tag.New(g, overlayBitsAllocated))
		position, okP := ds.Uint(tag.New(g, overlayBitPosition))
		if !okA || !okP || allocated <= 1 || int(position) >= info.BitsAllocated {
			continue
		}
		if low < 0 || high >= info.BitsAllocated {
			// The header does not say which bits are the image's, so no
			// bit can be cleared without perhaps changing the image.
			return nil, &Failure{Cause: CausePixelsUnsupported, Path: formatTag(tagPixelData)}
		}
		if p := int(position); p >= low && p <= high {
			continue
		}
		data := uint32(g)<<16 | overlayData
		dec := Decide(r.en.dec, profile.Location{Tag: data, VR: "OW"}, r.facts)
		switch dec.Action.Kind {
		case ActKeep:
			continue
		case ActQuarantine:
			return nil, &Failure{Cause: CauseRuleQuarantine, Path: formatTag(data), Rule: ruleLabel(dec)}
		}
		if cleared[int(position)] {
			continue
		}
		cleared[int(position)] = true
		bits = append(bits, int(position))
		r.record.Entries = append(r.record.Entries, Entry{Path: formatTag(tagPixelData), Tag: tagPixelData, VR: "OW",
			Action: "clean", Rule: dec.Rule, RuleName: dec.Name, Origin: dec.Origin, Changed: true,
			Reason: fmt.Sprintf("bit %d of every sample held the overlay of group %04X, embedded in the pixels (PS3.5 8.1.2), and the profile does not keep that overlay's data (%04X,3000): the bit is cleared", position, g, g)})
	}
	return bits, nil
}

// clearOverlays has the DICOM library clear bits of every sample of the
// native Pixel Data, a chunk at a time as the file is written when the
// pixels are left in the file, and keeps the result for applyPixels.
func (r *run) clearOverlays(w *PixelWork, bits []int) error {
	scratch := imageScratch(r.top)
	if err := scratch.ClearPixelBits(bits...); err != nil {
		return &Failure{Cause: CausePixelsUnsupported, Path: formatTag(tagPixelData)}
	}
	cleared, _ := scratch.Get(tag.Tag(tagPixelData))
	if sv, ok := cleared.GetValue().(*dataelem.StreamedValue); ok {
		cleared.SetValue(undecodable(sv))
	}
	w.pixel, w.syntax = cleared, scratch.TransferSyntaxUID()
	w.OverlayBits = bits
	return nil
}
