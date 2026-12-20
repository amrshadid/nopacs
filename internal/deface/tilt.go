// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"strconv"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/volume"
)

// Where a gantry's tilt is declared: in the data set (PS3.3 C.8.2.1, CT
// Image) or, for a frame of an Enhanced CT image, in its CT Acquisition Details
// functional group (PS3.3 C.8.15.3.3); and how the patient lay in the gantry
// (PS3.3 C.7.3.1.1.2).
var (
	tagGantryTilt      = tag.New(0x0018, 0x1120)
	tagCTDetails       = tag.New(0x0018, 0x9304)
	tagSharedGroups    = tag.New(0x5200, 0x9229)
	tagPerFrameGroups  = tag.New(0x5200, 0x9230)
	tagPatientPosition = tag.New(0x0018, 0x5100)
)

// The tilt of a stack the fit takes, in degrees.
const (
	// maxTilt is the greatest: a CT's gantry tilts by at most 30 degrees, so
	// more is slices stacked some other way.
	maxTilt = 32.0
	// tiltAgreement is how far the angle the slices' positions show may be
	// from the one declared: positions are written rounded.
	tiltAgreement = 1.0
)

// tiltOf turns down a stack whose tilt cannot be trusted: one beyond any
// gantry's, or one the positions show otherwise than it is declared, in a data
// set or for a frame. Two accounts of where the slices lie would put the mask
// beside the face.
func tiltOf(series []*dataset.Dataset, v *volume.Volume) *refusal {
	if v.Sheared && v.Tilt > maxTilt {
		return refuse(ReasonTilt, "the slices are stacked %.1f degrees off their normal; a gantry tilts by at most %g", v.Tilt, maxTilt)
	}
	for i, ds := range series {
		// The standard gives no sign to the tilt of a CT Image, and scanners
		// differ in it: only its size is compared.
		if text := textOf(ds, tagGantryTilt); text != "" {
			if tilt, err := strconv.ParseFloat(text, 64); err != nil || !agree(math.Abs(tilt), v.Tilt) {
				return refuse(ReasonTilt, "data set %d has Gantry/Detector Tilt %s; the slices are stacked %.1f degrees off their normal", i, text, v.Tilt)
			}
		}
		shared := ds.FirstItem(tagSharedGroups)
		for k, item := range ds.Items(tagPerFrameGroups) {
			details := dataset.FrameGroup(item, shared, tagCTDetails)
			if details == nil {
				continue
			}
			text := textOf(details, tagGantryTilt)
			if text == "" {
				continue
			}
			tilt, err := strconv.ParseFloat(text, 64)
			shown, signed := enhancedTilt(v, textOf(ds, tagPatientPosition))
			if !signed {
				tilt = math.Abs(tilt)
			}
			if err != nil || !agree(tilt, shown) {
				return refuse(ReasonTilt, "data set %d, frame %d has Gantry/Detector Tilt %s; the slices' positions show %.1f degrees", i, k, text, shown)
			}
		}
	}
	return nil
}

// agree is whether a declared tilt is the one the positions show.
func agree(declared, shown float64) bool { return math.Abs(declared-shown) <= tiltAgreement }

// enhancedTilt is the tilt v's positions show, with the sign PS3.3 C.8.15.3.3
// gives that of an Enhanced CT frame: negative when the top of the gantry
// leans away from where the table enters it. That takes how the patient lay:
// false, and the tilt without a sign, for a position that does not say what
// was up and which end of the patient the table came from.
func enhancedTilt(v *volume.Volume, position string) (float64, bool) {
	// Up, in the patient's coordinates, and whether the table enters from the
	// side of the feet.
	var up [3]float64
	var feet bool
	switch position {
	case "HFS", "FFS":
		up = [3]float64{0, -1, 0}
	case "HFP", "FFP":
		up = [3]float64{0, 1, 0}
	default:
		return v.Tilt, false
	}
	feet = position[0] == 'H'
	// The table runs along the stack: toward the head is toward superior.
	along := v.Step
	if along[2] < 0 {
		along = [3]float64{-along[0], -along[1], -along[2]}
	}
	// Going up within a slice goes toward the head or the feet by this much.
	off := dot3(up, v.Normal)
	rise := dot3(up, along) - float64(off*dot3(v.Normal, along))
	if (rise > 0) == feet {
		return -v.Tilt, true
	}
	return v.Tilt, true
}
