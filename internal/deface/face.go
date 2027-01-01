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
//     neck, or names no part this package knows (absent, a local word, a
//     language other than English). The defacing judges an unnamed part by
//     the extent of the whole volume; one image cannot show that, so it is
//     taken as a head. It is the same reading of the attributes as the one
//     that decides what is defaced, so a series the defacing turns down as
//     another part is never held back as a face;
//   - an image with no Modality, or one of OT or SC (a workstation's volume
//     rendering or reformat saved as a secondary capture), whose Body Part
//     Examined names the head or the neck: a rendering of the skin is the
//     plainest picture of a face there is.
func MayShowFace(ds *dataset.Dataset) bool {
	if ds == nil {
		return false
	}
	part := textOf(ds, tagBodyPart)
	modality := textOf(ds, tagModality)
	if modality == "" {
		return headParts[part]
	}
	for _, m := range strings.Split(modality, `\`) {
		switch strings.TrimSpace(m) {
		case "MR", "CT":
			return !bodyParts[part]
		case "OT", "SC":
			return headParts[part]
		}
	}
	return false
}
