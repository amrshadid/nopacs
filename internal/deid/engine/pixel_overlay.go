// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"slices"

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
	overlayComments      = 0x4000
)

// tagHighBit is High Bit (0028,0102), the top bit of the image's stored
// bits (PS3.3 C.7.6.3.1.1).
const tagHighBit = 0x00280102

// The overlay groups: 6000 to 601E, even (PS3.5 7.6); an odd group is
// private. Files hold overlays in the even groups after them too, up to
// 60FE, which no part of the standard defines and no base names.
const (
	firstOverlayGroup = 0x6000
	lastOverlayGroup  = 0x601E
	lastGroup60xx     = 0x60FE
)

// OverlayCleared is an overlay embedded in native pixels (PS3.5 8.1.2)
// that the engine cleared: its group and the bit of every sample that held
// it.
type OverlayCleared struct {
	Group uint16
	Bit   int
}

// isOverlayGroup reports whether g is the group of an overlay plane, one
// outside the groups the standard defines included.
func isOverlayGroup(g uint16) bool {
	return g >= firstOverlayGroup && g <= lastGroup60xx && g%2 == 0
}

// overlayDecision returns what the profile decides for the Overlay Data of
// group g beside the element at loc. A group past 601E has no row in PS3.15
// Table E.1-1, so a base says nothing of it: when no rule names its data, it
// is removed unless the profile keeps the data of every group the standard
// defines.
func (r *run) overlayDecision(g uint16, loc profile.Location) Decision {
	of := func(g uint16) Decision {
		return Decide(r.en.dec, profile.Location{Sequences: loc.Sequences, Tag: uint32(g)<<16 | overlayData, VR: "OW",
			ContentItem: loc.ContentItem, ValueType: loc.ValueType}, r.facts)
	}
	dec := of(g)
	if g <= lastOverlayGroup || dec.Rule >= 0 {
		return dec
	}
	for std := uint16(firstOverlayGroup); std <= lastOverlayGroup; std += 2 {
		if of(std).Action.Kind != ActKeep {
			dec.Action = Action{Kind: ActRemove}
			break
		}
	}
	return dec
}

// overlayGoes reports whether the element at loc belongs to an overlay whose
// Overlay Data the profile does not keep there: at the top level, or in the
// item loc is in. PS3.15 Table E.1-1 names only the data and the comments of
// an overlay group; its Overlay Description (60xx,0022) and Overlay Label
// (60xx,1500) are free text that may name the patient, and its rows, columns
// and origin describe a plane that is no longer there. So what no rule names
// of the group goes with the data.
func (r *run) overlayGoes(loc profile.Location) bool {
	g := tag.Tag(loc.Tag).Group()
	if !isOverlayGroup(g) {
		return false
	}
	if g > lastOverlayGroup && tag.Tag(loc.Tag).Element() == overlayComments {
		// The table names the comments apart from the data, in the standard's
		// groups only: here they go unless the profile keeps them in all.
		for std := uint16(firstOverlayGroup); std <= lastOverlayGroup; std += 2 {
			of := loc
			of.Tag = uint32(std)<<16 | overlayComments
			if Decide(r.en.dec, of, r.facts).Action.Kind != ActKeep {
				return true
			}
		}
	}
	return r.overlayDecision(g, loc).Action.Kind != ActKeep
}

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
		if !isOverlayGroup(g) || seen[g] {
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
		dec := r.overlayDecision(g, profile.Location{})
		switch dec.Action.Kind {
		case ActKeep:
			continue
		case ActQuarantine:
			return nil, &Failure{Cause: CauseRuleQuarantine, Path: formatTag(data), Rule: ruleLabel(dec)}
		}
		if w := r.record.Pixels; w != nil {
			w.OverlaysCleared = append(w.OverlaysCleared, OverlayCleared{Group: g, Bit: int(position)})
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
	if w := r.record.Pixels; w != nil {
		slices.SortFunc(w.OverlaysCleared, func(a, b OverlayCleared) int { return int(a.Group) - int(b.Group) })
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
