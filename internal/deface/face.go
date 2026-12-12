// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
)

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
