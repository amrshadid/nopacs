package engine

import (
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
)

// ophthalmicTomography is Ophthalmic Tomography Image Storage (PS3.4 B.5).
// The DICOM library does not list this class among the images commonly
// drawn on, though its devices stamp the patient's name and a date into the
// picture as ophthalmic photography's do, so it is judged here until the
// library lists it.
const ophthalmicTomography = "1.2.840.10008.5.1.4.1.1.77.1.5.4"

// burnedInRisk reports whether an image's pixels may carry burned-in text,
// by its header as received, and why, as a fixed word that is part of the
// API (tenant.BurnedInCauses). The judgment is the DICOM library's
// (anonymize.BurnedInRiskReason): "burned_in_annotation" (Burned In
// Annotation YES), "secondary_capture", "modality" (US, IVUS, ES, GM, XC, SC,
// OT, XA, RF, OP, SM, PX, IO), "sop_class" (ultrasound, the visible light
// family, ophthalmic photography) and "slide_label" (a whole slide's LABEL
// or OVERVIEW image, or one whose Specimen Label in Image is YES, whatever
// Burned In Annotation says; the VOLUME images of a slide are the specimen
// and no risk). An explicit Burned In Annotation NO clears every other
// risk. One class is added to it: Ophthalmic Tomography, "sop_class" unless
// Burned In Annotation says NO.
//
// DX and CR are not at risk: a radiograph's burned-in markers are laterality
// and technique, rarely the person, and holding every radiograph would teach
// people to release without looking. A profile that knows a device stamps
// identity on its radiographs writes a pixel rule for it.
func burnedInRisk(ds *dataset.Dataset) (bool, string) {
	if risk, code := anonymize.BurnedInRiskReason(ds); risk {
		return true, riskCause(code)
	}
	class, _ := topText(ds, 0x00080016)
	if class == ophthalmicTomography {
		if v, _ := topText(ds, tagBurnedInAnnotation); !strings.EqualFold(strings.TrimSpace(v), "NO") {
			return true, "sop_class"
		}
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
