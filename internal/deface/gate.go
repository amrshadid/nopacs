// SPDX-License-Identifier: Apache-2.0

package deface

import "fmt"

// Reason is why a series was not defaced, as one word a record, a metric or
// a person can match on.
type Reason string

// The reasons. A series out of the engine's scope (not a head, a localizer,
// too few slices to be a volume) is told apart from a head volume the
// engine could not deface by Applies.
const (
	// ReasonNoSlices is a series with no image.
	ReasonNoSlices Reason = "no_slices"
	// ReasonNotAHead is a series that is not MR or CT, or names a part of
	// the body other than the head, or is larger than a head and neck.
	ReasonNotAHead Reason = "not_a_head"
	// ReasonLocalizer is a localizer (scout) series.
	ReasonLocalizer Reason = "localizer"
	// ReasonNotAVolume is a single image, a short stack, slices too far
	// apart, or a series that mixes MR and CT.
	ReasonNotAVolume Reason = "not_a_volume"
	// ReasonMissingGeometry is a slice without a well-formed Image Position,
	// Image Orientation, Pixel Spacing, Rows or Columns.
	ReasonMissingGeometry Reason = "missing_geometry"
	// ReasonMixedGeometry is slices that differ in size, spacing,
	// orientation or pixel padding.
	ReasonMixedGeometry Reason = "mixed_geometry"
	// ReasonDuplicatePosition is two slices at one position.
	ReasonDuplicatePosition Reason = "duplicate_position"
	// ReasonGap is a stack with a slice or more missing.
	ReasonGap Reason = "gap"
	// ReasonUnevenSpacing is slices at uneven distances.
	ReasonUnevenSpacing Reason = "uneven_spacing"
	// ReasonTilt is a gantry or detector tilt, or slices stacked off their
	// normal.
	ReasonTilt Reason = "tilt"
	// ReasonTooLarge is a series of more voxels than the engine reads.
	ReasonTooLarge Reason = "too_large"
	// ReasonPartialHead is a stack too thin along an axis to hold a head
	// whole enough to fit.
	ReasonPartialHead Reason = "partial_head"
	// ReasonUnsupportedPixels is pixels in a layout the engine does not
	// read or fill: color, floating point, or an unusual bit depth.
	ReasonUnsupportedPixels Reason = "unsupported_pixels"
	// ReasonPixelsUnreadable is pixels that do not decode.
	ReasonPixelsUnreadable Reason = "pixels_unreadable"
	// ReasonNoHead is a volume in which no head stands out from the
	// background.
	ReasonNoHead Reason = "no_head"
	// ReasonFitTooPoor is a fit of the template that does not match the
	// head's outline, or that stretches the template beyond any head.
	ReasonFitTooPoor Reason = "fit_too_poor"
	// ReasonMaskOutsideHead is a face mask that, once placed, lies where the
	// series has no tissue the template says is face.
	ReasonMaskOutsideHead Reason = "mask_outside_head"
	// ReasonMaskInBrain is a face mask that, once placed, reaches into the
	// template's brain.
	ReasonMaskInBrain Reason = "mask_in_brain"
	// ReasonFillNotRepresentable is a fill value (MR 0, CT air) the pixels
	// cannot hold through their rescale.
	ReasonFillNotRepresentable Reason = "fill_not_representable"
)

// Applies reports whether a series turned down for this reason is a head
// volume the defacing is for and failed on, as against one outside its
// scope. A setting that requires defacing holds the first kind and archives
// the second as it is.
func (r Reason) Applies() bool {
	switch r {
	case ReasonNoSlices, ReasonNotAHead, ReasonLocalizer, ReasonNotAVolume:
		return false
	}
	return true
}

// The gate's thresholds. They are set from what an affine fit of an adult
// head to the template gives, and checked on public head MR (T1 and T2)
// and CT with faces.
const (
	// minHeadOverlap is the least Dice overlap of the series' head outline
	// and the template's, once placed, over where the template is known. A
	// fit that found the head overlaps it by 0.88 to 0.97 on those scans
	// (the outlines differ by the scalp's thickness and the template's
	// blur); at 0.85 the outlines are off by a centimeter at the face, and
	// the mask by as much.
	minHeadOverlap = 0.85
	// minFaceOverlap is the least Dice overlap of the series' tissue and the
	// template's within the face mask: below it the mask lies on air or on
	// the wrong part of the head.
	minFaceOverlap = 0.6
	// minFaceVoxels is how many voxels of 2 mm the face mask has to cover in
	// the series before minFaceOverlap is judged: fewer is a field of view
	// that holds little of the face, where the overlap of a few voxels says
	// nothing.
	minFaceVoxels = 500
	// minVolumeScale and maxVolumeScale bound how much the fit may scale the
	// template's volume: adult heads differ from it by about ±15% in each
	// direction (a volume of 0.6 to 1.5); beyond 0.45 or 2.2 the fit has
	// failed, or the head is a child's, whom the template does not fit.
	minVolumeScale = 0.45
	maxVolumeScale = 2.2
	// maxStretch bounds how much more the fit may stretch one direction than
	// another: head shapes differ by about 15%; 1.35 is a fit gone wrong.
	maxStretch = 1.35
)

// Measures is what the engine measured of a fit and of the mask it placed.
type Measures struct {
	// Similarity is the normalized mutual information of the series and the
	// template at the finest level, from 1 (nothing shared) to 2 (one
	// determines the other): the fit's cost, negated.
	Similarity float64
	// HeadOverlap is the Dice overlap of the head outlines, 0 to 1.
	HeadOverlap float64
	// FaceOverlap is the Dice overlap of tissue within the face mask, 0 to
	// 1; FaceVoxels is how many voxels of 2 mm it was measured over.
	FaceOverlap float64
	FaceVoxels  int
	// MaskInView is the share, 0 to 1, of the template's face (the mask
	// where the template has tissue) that the series' field of view holds.
	MaskInView float64
	// VoxelsMasked is how many voxels of the series the mask covers, and
	// VoxelsChanged how many of them held another value than the fill.
	VoxelsMasked, VoxelsChanged int64
	// VoxelsInBrain is how many masked voxels the template calls brain:
	// anything but zero turns the series down.
	VoxelsInBrain int64
	// VolumeScale is how much the fit scales the template's volume, and
	// Stretch how much more it stretches one direction than another.
	VolumeScale, Stretch float64
	// Evaluations is how many times the fit's cost was computed.
	Evaluations int
}

// judgeFit turns down a fit whose shape or outline is not a head's.
func judgeFit(m Measures) *refusal {
	if m.VolumeScale < minVolumeScale || m.VolumeScale > maxVolumeScale {
		return refuse(ReasonFitTooPoor, "the fit scales the template's volume by %.2f; a head is between %g and %g",
			m.VolumeScale, minVolumeScale, maxVolumeScale)
	}
	if m.Stretch > maxStretch {
		return refuse(ReasonFitTooPoor, "the fit stretches one direction %.2f times another; at most %g", m.Stretch, maxStretch)
	}
	if m.HeadOverlap < minHeadOverlap {
		return refuse(ReasonFitTooPoor, "the head outlines overlap by %.3f; at least %g", m.HeadOverlap, minHeadOverlap)
	}
	return nil
}

// judgeMask turns down a mask that reaches the brain or lies off the face.
func judgeMask(m Measures) *refusal {
	if m.VoxelsInBrain > 0 {
		return refuse(ReasonMaskInBrain, "%d masked voxels lie in the template's brain", m.VoxelsInBrain)
	}
	if m.FaceVoxels >= minFaceVoxels && m.FaceOverlap < minFaceOverlap {
		return refuse(ReasonMaskOutsideHead, "tissue within the mask overlaps the template's by %.3f over %d voxels; at least %g",
			m.FaceOverlap, m.FaceVoxels, minFaceOverlap)
	}
	return nil
}

// String is the reason and its detail, for a log line.
func (p *Plan) String() string {
	if p.Outcome == Defaced {
		return fmt.Sprintf("defaced: %d voxels masked, %d changed", p.Measures.VoxelsMasked, p.Measures.VoxelsChanged)
	}
	return fmt.Sprintf("refused: %s: %s", p.Reason, p.Detail)
}
