// SPDX-License-Identifier: Apache-2.0

package deface

import "fmt"

// Reason is why a series was not defaced, as one word a record, a metric or
// a person can match on.
type Reason string

// The reasons, each listed by Reasons. A series out of the engine's scope
// (not a head, too few slices to be a volume) is told apart from images that
// may show a face the engine could not remove by Applies.
const (
	// ReasonNoSlices is a series with no image.
	ReasonNoSlices Reason = "no_slices"
	// ReasonNotAHead is a series that is not MR or CT, that names a part of
	// the body that cannot show a face, or in which, labeled as another part
	// than the head or larger than a head and neck, no head was found.
	ReasonNotAHead Reason = "not_a_head"
	// ReasonLocalizer is a localizer (a scout image, IsLocalizer): one plane,
	// or a few, which no template fits, and which shows the profile of a face
	// when it is a sagittal one through a head.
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
	// whole enough to fit, or one that holds too little of the face.
	ReasonPartialHead Reason = "partial_head"
	// ReasonUnsupportedPixels is pixels in a layout the engine does not
	// read or fill: color, floating point, or an unusual bit depth.
	ReasonUnsupportedPixels Reason = "unsupported_pixels"
	// ReasonPixelsUnreadable is pixels that do not decode.
	ReasonPixelsUnreadable Reason = "pixels_unreadable"
	// ReasonNoHead is a volume in which no head stands out from the
	// background.
	ReasonNoHead Reason = "no_head"
	// ReasonHeadNotFoundInView is a field of view larger than a head and
	// neck, or a series labeled as another part, that may hold a head which
	// cannot be told from what lies around it.
	ReasonHeadNotFoundInView Reason = "head_not_found_in_view"
	// ReasonFitTooPoor is a fit of the template that does not match the
	// head's outline, or that stretches the template beyond any head.
	ReasonFitTooPoor Reason = "fit_too_poor"
	// ReasonOutsideProvenSize is a head smaller than those the removal was
	// proven on, or a patient whose recorded age is a child's (judgeSize).
	ReasonOutsideProvenSize Reason = "outside_proven_size"
	// ReasonMaskOutsideHead is a face mask that, once placed, lies where the
	// series has no tissue the template says is face.
	ReasonMaskOutsideHead Reason = "mask_outside_head"
	// ReasonMaskInBrain is a face mask that, once placed, reaches into the
	// template's brain.
	ReasonMaskInBrain Reason = "mask_in_brain"
	// ReasonFaceLeft is a result that, once filled, still shows a part of the
	// face or of an ear (residue).
	ReasonFaceLeft Reason = "face_left"
	// ReasonFillNotRepresentable is a fill value (MR 0, CT air) the pixels
	// cannot hold through their rescale.
	ReasonFillNotRepresentable Reason = "fill_not_representable"
)

// Reasons returns every reason, in the order they are declared.
func Reasons() []Reason {
	return []Reason{ReasonNoSlices, ReasonNotAHead, ReasonLocalizer, ReasonNotAVolume, ReasonMissingGeometry, ReasonMixedGeometry,
		ReasonDuplicatePosition, ReasonGap, ReasonUnevenSpacing, ReasonTilt, ReasonTooLarge, ReasonPartialHead, ReasonUnsupportedPixels,
		ReasonPixelsUnreadable, ReasonNoHead,
		ReasonHeadNotFoundInView,
		ReasonFitTooPoor,
		ReasonOutsideProvenSize,
		ReasonMaskOutsideHead, ReasonMaskInBrain,
		ReasonFaceLeft,
		ReasonFillNotRepresentable}
}

// Applies reports whether a series turned down for this reason may show a
// face the defacing is for and failed to remove, as against one outside its
// scope. A setting that requires defacing holds the first kind; it archives
// the second as it is with the reason recorded, or, for a stack too short to
// be judged, holds it until the rest of its series comes. A localizer is of
// the first kind: it is no volume, but it may show the profile.
func (r Reason) Applies() bool {
	switch r {
	case ReasonNoSlices, ReasonNotAHead, ReasonNotAVolume:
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
	// the wrong part of the head. Public heads measure 0.73 to 0.94; those of
	// them with a part cut off whose mask fell short of the face, 0.69 or less.
	minFaceOverlap = 0.7
	// minFaceVoxels is how many voxels of 2 mm the face mask has to cover in
	// the series before minFaceOverlap is judged: fewer is a field of view
	// that holds little of the face, where the overlap of a few voxels says
	// nothing.
	minFaceVoxels = 500
	// minVolumeScale and maxVolumeScale bound how much the fit may scale the
	// template's volume. The template is an average in the space of a larger
	// head, about a tenth longer along each axis, so an adult head scales it to
	// about 0.75. The heads of public scans measure from 0.55 to 0.86; 0.5 is a
	// head a fifth shorter than the template along every axis. Below it the fit
	// has shrunk the template into a part of the head, or the head is a child's,
	// whom the template does not fit.
	minVolumeScale = 0.5
	maxVolumeScale = 2.2
	// maxStretch bounds how much more the fit may stretch one direction than
	// another: head shapes differ by about 15%; 1.35 is a fit gone wrong.
	maxStretch = 1.35
	// maxTurn bounds, in degrees, how far the fit may turn the head from the
	// way the series' geometry says the patient lies: a head turns and nods by
	// up to about 45.
	maxTurn = 50.0
	// minMargin is the least Margin. The closest a public head came that was
	// given a geometry it does not lie by (turned over, upside down, on its side
	// or mirrored, whole or with a part cut off, over a thousand copies) is
	// 0.002, and most are below -0.005; those heads as they lie measure 0.008 or
	// more but for two, at 0.004 and 0.005, which are refused. It proves nothing
	// of the next head: one that holds little to tell its front from its back
	// may measure anything.
	minMargin = 0.006
	// minAgreement is the least Agreement: four of the six starts. On a whole
	// head every start ends at one fit; where the field of view cuts off so much
	// that each ends at its own, the one that looks best may be any of them.
	minAgreement = 0.6
	// minMaskInView is the least share of the template's face that has to lie
	// in the series' field of view. A routine head CT, which stops at the base
	// of the skull, holds 0.7 of it. Where less than a third is in view the
	// little that is gives nothing to judge the mask by, and a fit gone wrong
	// puts the face outside.
	minMaskInView = 0.3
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
	// FaceBehind and ForeheadBehind are how far, in the template's
	// millimeters, the surface of the series' face and forehead lies behind
	// the template's, and TopAbove how far the top of the head lies above it:
	// medians, negative the other way, and NaN where the field of view holds
	// too little of the part (surfaces).
	FaceBehind, ForeheadBehind, TopAbove float64
	// SideLeft is the volume, in cubic millimeters, of the largest piece that
	// stays beside the head once filled, cut from an ear, and FoldLeft that of
	// one at the back edge of an MR opposite a face its front edge cuts.
	SideLeft, FoldLeft float64
	// Moved is how far back, in the template's millimeters, the surface at
	// the nose, the lips and the chin lies once filled; -1 for one the field
	// of view does not hold.
	Moved [3]float64
	// SliceDepth is how far along the stack a slice reaches, in
	// millimeters: the distance between slices, or their median Slice
	// Thickness when more. It sets the CT clearance and the ears of thick
	// slices. Clearance is the distance kept from the template's brain, in
	// its millimeters, from each voxel's center: the modality's clearance
	// and the voxel's reach.
	SliceDepth, Clearance float64
	// VolumeScale is how much the fit scales the template's volume, and
	// Stretch how much more it stretches one direction than another.
	VolumeScale, Stretch float64
	// Turn is how far, in degrees, the fit turns the head's front or top from
	// the patient's, the larger of the two.
	Turn float64
	// Within is the similarity over the voxels of the series' head alone, and
	// Margin how much more that is for the head lying as the series' geometry
	// says than for it lying any other way: below zero, the head lies another
	// way than its geometry says. It is infinite when no other way gives a
	// head's shape.
	Within, Margin float64
	// Agreement is the share, 0 to 1, of the fits begun from different starts
	// that ended at this one.
	Agreement float64
	// Evaluations is how many times the fit's cost was computed.
	Evaluations int
}

// judgeShape turns down a fit whose size, shape or outline is not a head's.
func judgeShape(m Measures) *refusal {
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

// judgeFit turns down a fit that is not a head's (judgeShape), or whose head
// does not lie the way the series' geometry says.
func judgeFit(m Measures) *refusal {
	if r := judgeShape(m); r != nil {
		return r
	}
	if m.Turn > maxTurn {
		return refuse(ReasonFitTooPoor, "the fit turns the head by %.0f degrees; at most %g", m.Turn, maxTurn)
	}
	if m.Agreement < minAgreement {
		return refuse(ReasonFitTooPoor, "%.0f%% of the fits begun from different starts agree; at least %g%%", 100*m.Agreement, 100*minAgreement)
	}
	if m.Margin < minMargin {
		return refuse(ReasonFitTooPoor, "the head fits another way of lying than the series' geometry says as well or better: by %.4f in favor of the geometry; at least %g",
			m.Margin, minMargin)
	}
	return nil
}

// judgeMask turns down a mask that reaches the brain or lies off the face.
func judgeMask(m Measures) *refusal {
	if m.VoxelsInBrain > 0 {
		return refuse(ReasonMaskInBrain, "%d masked voxels lie in the template's brain", m.VoxelsInBrain)
	}
	if m.MaskInView < minMaskInView {
		return refuse(ReasonPartialHead, "the field of view holds %.2f of the template's face; at least %g", m.MaskInView, minMaskInView)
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
