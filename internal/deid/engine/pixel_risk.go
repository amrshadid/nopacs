// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
)

// burnedInRisk reports whether an image's pixels may carry burned-in text,
// by its header as received, and why, as a fixed word that is part of the
// API (tenant.BurnedInCauses). The judgment is the DICOM library's
// (anonymize.BurnedInRiskReason): "burned_in_annotation" (Burned In
// Annotation YES), "secondary_capture", "modality" (US, IVUS, ES, GM, XC, SC,
// OT, XA, RF, OP, OPT, SM, PX, IO), "sop_class" (ultrasound, the visible
// light family, ophthalmic photography and tomography, OCT en face and
// B-scan volume analysis) and "slide_label" (a whole slide's LABEL
// or OVERVIEW image, or one whose Specimen Label in Image is YES, whatever
// Burned In Annotation says; the VOLUME images of a slide are the specimen
// and no risk). An explicit Burned In Annotation NO clears every other
// risk.
//
// DX and CR are not at risk: a radiograph's burned-in markers are laterality
// and technique, rarely the person, and holding every radiograph would teach
// people to release without looking. A profile that knows a device stamps
// identity on its radiographs writes a pixel rule for it.
func burnedInRisk(ds *dataset.Dataset) (bool, string) {
	if risk, code := anonymize.BurnedInRiskReason(ds); risk {
		return true, riskCause(code)
	}
	return false, ""
}

// riskCause maps the library's code to the fixed word of the API. An
// unknown code, one a later library adds, is a "modality" risk, the most
// general cause: the image is held either way.
func riskCause(code anonymize.BurnedInReason) string {
	switch code {
	case anonymize.BurnedInDeclared:
		return "burned_in_annotation"
	case anonymize.BurnedInSecondaryCapture:
		return "secondary_capture"
	case anonymize.BurnedInSOPClass:
		return "sop_class"
	case anonymize.BurnedInSlideLabel:
		return "slide_label"
	default:
		return "modality"
	}
}
