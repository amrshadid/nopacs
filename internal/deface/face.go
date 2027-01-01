// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
)

// IsLocalizer reports whether ds, one image's header, is a localizer (a
// scout image): a value of its Image Type (0008,0008) is LOCALIZER (PS3.3
// C.7.6.1.1.2; value 3 of a CT or MR image, C.8.2.1.1.1 and C.8.3.1.1.1).
// A scanner may file the scouts of a scan in the scan's own series, where
// they are no slice of its stack. Only what the image says of itself
// counts: an image of another orientation or matrix than its series that is
// not typed so leaves the stack in doubt, and the series is refused whole.
func IsLocalizer(ds *dataset.Dataset) bool {
	if ds == nil {
		return false
	}
	return slices.ContainsFunc(strings.Split(textOf(ds, tagImageType), `\`), func(v string) bool {
		return strings.TrimSpace(v) == "LOCALIZER"
	})
}

// MayShowFace reports whether ds, one image's header, may be a picture of a
// head from which a face can be drawn:
//
//   - an MR or CT image (Modality (0008,0060) MR or CT, one value of several
//     included) whose Body Part Examined (0018,0015) names the head or the
//     neck, a part whose ordinary scan reaches the head (the cervical spine,
//     the spine, the whole body), or no part this package knows (absent, a
//     local word, a language other than English). One image cannot show
//     whether a head is in its series, so it is taken as one;
//   - an image with no Modality, or one of OT or SC (a workstation's volume
//     rendering or reformat saved as a secondary capture), whose Body Part
//     Examined names the head or the neck: a rendering of the skin is the
//     plainest picture of a face there is.
//
// The kinds of body part are those the defacing reads (bodyParts). An image
// of a part that is neither near the head nor unable to show a face is not
// held back by its header, as nearly every one is what it says: what its
// series' record says of it is asked beside this (MayReachHead).
func MayShowFace(ds *dataset.Dataset) bool {
	if ds == nil {
		return false
	}
	if textOf(ds, tagModality) == "" {
		return headParts[textOf(ds, tagBodyPart)]
	}
	switch kindOf(ds) {
	case "MR", "CT":
		return partOf(ds) >= partSpine
	case "OT", "SC":
		return headParts[textOf(ds, tagBodyPart)]
	}
	return false
}

// ScoutMayShowFace is MayShowFace for a localizer, and false for one of the
// spine: that label does not say which part of it, most such scouts are of the
// back, and each one held waits for a person. One of the cervical spine or the
// whole body, or that names no part, runs up over the face.
func ScoutMayShowFace(ds *dataset.Dataset) bool {
	return MayShowFace(ds) && partOf(ds) != partSpine
}

// MayReachHead reports whether ds, one image's header, is an MR or CT image
// labeled as a part that seldom shows a face or never does. Where its series'
// record says a head may be in it (Reason.Applies), its label is no reason to
// show it: one image labeled as a knee in a series of a head is of that head.
func MayReachHead(ds *dataset.Dataset) bool {
	if ds == nil {
		return false
	}
	kind := kindOf(ds)
	return (kind == "MR" || kind == "CT") && partOf(ds) < partSpine
}

// kindOf is the first value of ds's Modality that is one a face is looked for
// in, or "".
func kindOf(ds *dataset.Dataset) string {
	for _, m := range strings.Split(textOf(ds, tagModality), `\`) {
		switch m = strings.TrimSpace(m); m {
		case "MR", "CT", "OT", "SC":
			return m
		}
	}
	return ""
}
