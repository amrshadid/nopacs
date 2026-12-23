// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
)

// An overlay (PS3.3 C.9.2) is a plane of bits a viewer draws over the image:
// a device writes text and marks there, and no reading of Burned In
// Annotation (0028,0301), which speaks of the image's own samples, says
// anything of it. A picture drawn for a masked key leaves every overlay out,
// but the stored file keeps it, as Overlay Data (60xx,3000) or, retired but
// still received, as a bit of every sample above or below the image's own
// (Overlay Bits Allocated (60xx,0100) above 1, Overlay Bit Position
// (60xx,0102) not 0; PS3.5 8.1.2). An Icon Image Sequence (0088,0200) is a
// small copy of an image, with pixels of its own (PS3.3 C.7.6.1.1.6). So a
// masked key is not handed the stored file of an instance whose archived
// header holds any of them, whether or not the instance has pixels of its
// own. The basic profile removes Overlay Data (PS3.15 Table E.1-1, X) and
// clears an embedded overlay with the data, so only a profile that keeps
// them leaves one; de-identification removes every icon whatever the
// profile, so only an instance archived before that, or as received, holds
// one.

// The overlay groups are the even groups 6000 to 60FE: 6000 to 601E are the
// standard's (PS3.5 7.6), and files hold overlays in the even groups past
// them too.
const (
	firstOverlay60xx = 0x6000
	lastOverlay60xx  = 0x60FE
)

// Elements of an overlay group (PS3.3 C.9.2) the judgment reads.
const (
	elemOverlayBitsAllocated = 0x0100
	elemOverlayBitPosition   = 0x0102
	elemOverlayData          = 0x3000
)

// fixOverlay is what an administrator can do for an instance whose archived
// header keeps an overlay.
const fixOverlay = "an administrator can remove Overlay Data (60xx,3000) in the receiver's profile (nopacs profile edit), which also clears an overlay embedded in the samples, and run de-identification again with that version (nopacs deid rerun --profile)"

// messageOverlayPlane and messageOverlayEmbedded refuse a masked key the
// stored pixels of an instance that keeps an overlay, and say what changes
// it.
const (
	messageOverlayPlane    = "the instance's archived header keeps Overlay Data (60xx,3000), a plane a viewer draws over the image that can hold text, which a picture leaves out and the stored file does not, so the pixels as stored are not given to a masked key; " + fixOverlay
	messageOverlayEmbedded = "the instance's archived header describes an overlay embedded in the samples' unused bits (Overlay Bits Allocated (60xx,0100) above 1 or Overlay Bit Position (60xx,0102) not 0), which can hold text a viewer draws, which a picture leaves out and the stored file does not, so the pixels as stored are not given to a masked key; " + fixOverlay
)

// messageIconImage refuses a masked key the stored file of an instance
// that holds an Icon Image Sequence, and says what changes it.
const messageIconImage = "the instance's archived header holds an Icon Image Sequence (0088,0200), a small copy of an image with pixels of its own, which the file as stored hands out whatever the instance's own pixels are, so the instance as stored is not given to a masked key; de-identification removes every icon from what it writes, so an administrator can run it again over the instance (nopacs deid rerun --profile)"

// maxPictureDepth is how deep in nested sequences storedPictureFault looks
// for an overlay or an icon. A header is bounded by receiver.header-limit
// already; the depth keeps a hostile file's nesting from costing more than
// its bytes. A data set nested deeper is refused, never passed unread.
const maxPictureDepth = 16

// storedPictureFault returns why an instance whose archived header is attrs
// is not handed as stored to a masked key for a picture its file carries
// beside, or in place of, its own pixels; nil when it carries none. It is
// asked of every instance, with Pixel Data or without: a presentation state,
// a standalone overlay or an encapsulated document can hold Overlay Data or
// an icon and no image of its own. It refuses:
//
//   - Overlay Data (60xx,3000), at the top or in a sequence's item;
//   - an overlay embedded in the samples' unused bits, which only the top
//     level's Pixel Data can hold;
//   - an Icon Image Sequence (0088,0200) anywhere (PS3.3 C.7.6.1.1.6), whose
//     item holds Pixel Data of its own.
func storedPictureFault(attrs *dataset.Dataset) *dicomweb.Error {
	if attrs == nil {
		return nil
	}
	for _, t := range attrs.Tags() {
		g := t.Group()
		if g < firstOverlay60xx || g > lastOverlay60xx || g%2 != 0 {
			continue
		}
		switch t.Element() {
		case elemOverlayBitsAllocated:
			if v, ok := attrs.Uint(t); ok && v > 1 {
				return &dicomweb.Error{Status: http.StatusForbidden, Message: messageOverlayEmbedded}
			}
		case elemOverlayBitPosition:
			if v, ok := attrs.Uint(t); ok && v != 0 {
				return &dicomweb.Error{Status: http.StatusForbidden, Message: messageOverlayEmbedded}
			}
		}
	}
	return nestedPictureFault(attrs, 0)
}

// nestedPictureFault returns the refusal of Overlay Data or an Icon Image
// Sequence in ds or in the items of its sequences, depth levels down.
func nestedPictureFault(ds *dataset.Dataset, depth int) *dicomweb.Error {
	if depth > maxPictureDepth {
		return &dicomweb.Error{Status: http.StatusForbidden, Message: messageHeaderUnread}
	}
	for _, t := range ds.Tags() {
		if isOverlayData(t) {
			return &dicomweb.Error{Status: http.StatusForbidden, Message: messageOverlayPlane}
		}
		if t == tagIconImageSequence {
			return &dicomweb.Error{Status: http.StatusForbidden, Message: messageIconImage}
		}
		el, ok := ds.Get(t)
		if !ok {
			continue
		}
		if _, isSeq := el.GetValue().(*sequence.Sequence); !isSeq {
			continue
		}
		for _, item := range ds.Items(t) {
			if item == nil {
				continue
			}
			if perr := nestedPictureFault(item, depth+1); perr != nil {
				return perr
			}
		}
	}
	return nil
}

// isOverlayData reports whether t is the Overlay Data of an overlay group.
func isOverlayData(t tag.Tag) bool {
	g := t.Group()
	return g >= firstOverlay60xx && g <= lastOverlay60xx && g%2 == 0 && t.Element() == elemOverlayData
}
