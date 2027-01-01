// SPDX-License-Identifier: Apache-2.0

// Package deface removes the face and ears from a head MR or CT series, so
// that a rendering of the head's surface is harder to match to a photograph
// of the person. It is pure: data sets in, a plan and the changed data sets
// out; it touches no file, database or storage, and draws nothing at
// random.
//
// Decide does the work in these steps:
//
//   - Assembly. go-dicom's volume.Assemble puts the series in stack order and
//     refuses what is not a regular stack (a gap, uneven spacing, a tilt, two
//     slices at one place, mixed or missing geometry). Only MR and CT are
//     taken; a Body Part Examined that names a part no face is in view of (a
//     knee, a hand), a localizer, a stack of fewer than 20 slices, or a field
//     of view too thin for a head is turned down. The pixels are read a frame
//     at a time and averaged into a 2 mm grid as they come.
//   - The look for a head. Body Part Examined is a hint and is often wrong, so
//     a series that names any other part, or whose field of view is larger
//     than a head's, is looked at first on a coarse grid: for a closed skull
//     around soft tissue in CT, or else for an outline that is a head's with
//     a neck under it. Without one the series is left alone; with one the fit
//     is given the head alone, at most 300 mm down from its top, and the mask
//     is written to the whole images. A view that may hold a head none can be
//     told in is Refused with a reason that applies.
//   - Registration. The embedded template, the MNI ICBM152 2009c head at
//     2 mm, is fitted to the series by a 12-parameter affine map that
//     maximizes the normalized mutual information of the two (a joint
//     histogram of 32 by 32 bins, trilinear interpolation), on a pyramid of
//     8, 4 and 2 mm: a fixed search of rigid starts, then Nelder–Mead on the
//     rigid and the affine parameters. The start matches the top and the
//     center of the head outlines; there is no random sampling, and no
//     arithmetic that a processor may round its own way, so the same series
//     gives the same map, and the same bytes, on every run and every machine.
//   - The lie. The outline of a head looks nearly the same from any side, so
//     the template is also fitted facing the other ways, and what the two hold
//     within the head alone is compared: the fit counts only when it is better
//     there than every other way of lying.
//   - The mask. The face-and-ears mask drawn on the template (by
//     scripts/tools/deface-template.py, which explains its geometry) is
//     carried through the map to every pixel of every frame, as runs of
//     pixels in the shape dataset.RedactOptions.Masks takes, less every voxel
//     that reaches within 9 mm (MR) or 12 mm (CT) of the template's brain: an
//     affine fit leaves a real brain up to about 7 mm (MR) or 11 mm (CT) from
//     where it puts the template's. The fill is the background: 0 for MR and air, -1000 HU, for CT, each
//     turned into the stored value through the data set's own rescale.
//     Beside the head the template's grid ends nearer than the ears of a wide
//     head, so the box of the ears, and nothing else of the mask, goes on
//     sideways from the grid's edge (earBeside).
//   - The gate. The head outline is found the same way in the series and
//     the template (tissue above a threshold, -500 HU for CT; thin things
//     opened away; the holes of each slice filled), so the overlap of the
//     two measures the fit and not the scanner. A fit whose head outline
//     does not match the series', that scales, stretches or turns the template
//     beyond any adult head, that other starts do not agree with, or that is
//     no better than another way of lying, and a mask that lies on air, mostly
//     out of view or in the template's brain, are Refused with a Reason; every
//     measure is in the Plan either way. So is a fit that lies off the
//     head's own surface at the face, the forehead or the top (judgeSurface),
//     the one sign of a fit wrong as a whole by a centimeter or two; a head
//     pitched against the template is not told by it. So is a head smaller
//     than the smallest this was proven on, or of a patient whose Patient's
//     Age in the data sets is under 13 years (judgeSize).
//   - The result. What the fill leaves is looked at, not only where it was
//     meant to go (judgeResidue): tissue cut off from the head and left
//     standing at its sides or folded to the far edge of the image, and how
//     far the front of the head moved back at the nose, the lips and the
//     chin, for each in view. What it finds is Refused. It measures against
//     the same fit as the mask, so a fit wrong as a whole is the gate's to
//     find, and the tissue just behind the mask is not judged.
//
// Apply then fills the pixels through go-dicom's redaction, a frame at a
// time; a lossless transfer syntax is kept.
//
// No defacing method makes a head impossible to recognize; this one removes
// the face's surface where an affine fit of an adult template places it.
package deface
