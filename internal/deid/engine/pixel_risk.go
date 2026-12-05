// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// tagImageType is Image Type (0008,0008).
const tagImageType = 0x00080008

// BurnedInRisk reports whether an image's pixels may carry burned-in text,
// by its header (as received, when a reception judges it; as archived,
// when the server judges a picture a masked key asks for), and why, as a fixed word that is part of the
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
//
// It is the one judgment of the risk: a reception holds an image by it, and
// the server refuses a masked key the picture of an archived image it finds
// at risk, so the two never disagree on what is at risk.
func BurnedInRisk(ds *dataset.Dataset) (bool, string) {
	if risk, code := anonymize.BurnedInRiskReason(ds); risk {
		return true, riskCause(code)
	}
	return false, ""
}

// screenImageTypes are the values of Image Type (0008,0008) that say an
// image is a picture of a screen or a page rather than of the patient: a
// vendor's screen save or capture, a dose page or a report (PS3.3
// C.8.2.1.1.1 and C.7.6.1.1.2 name them as written by scanners). Such an
// image is stored under the scanner's own SOP class (CT or MR Image
// Storage), which BurnedInRisk does not judge at risk, and is drawn with
// the person's name and dates on it.
var screenImageTypes = map[string]bool{"SCREEN SAVE": true, "SCREEN CAPTURE": true, "DOSE INFO": true, "DOSE REPORT": true, "REPORT": true}

// ScreenImageRisk reports whether an image's Image Type names it a screen
// save, a screen capture, a dose page or a report, and the value that does,
// unless its Burned In Annotation (0028,0301) is NO. It is a stricter
// judgment than BurnedInRisk, made only where a picture leaves the site for
// a service that sees what is drawn (a masked key's rendered picture);
// a reception does not hold images by it, so a scanner's dose pages are
// still archived and sent as before.
func ScreenImageRisk(ds *dataset.Dataset) (string, bool) {
	if ds == nil || strings.EqualFold(strings.TrimSpace(textValue(ds, tagBurnedInAnnotation)), "NO") {
		return "", false
	}
	for _, v := range strings.Split(textValue(ds, tagImageType), `\`) {
		if v = strings.ToUpper(strings.TrimSpace(v)); screenImageTypes[v] {
			return v, true
		}
	}
	return "", false
}

// BurnedInAnnotationAbsent reports whether ds holds no Burned In
// Annotation (0028,0301): a profile that keeps only the attributes it names
// drops it, and an image then cannot say it carries no text.
func BurnedInAnnotationAbsent(ds *dataset.Dataset) bool {
	if ds == nil {
		return true
	}
	_, ok := ds.Get(tag.Tag(tagBurnedInAnnotation))
	return !ok
}

// textValue is an element's value as text, empty when absent or not text.
func textValue(ds *dataset.Dataset, t uint32) string {
	v, err := ds.GetTextValue(tag.Tag(t))
	if err != nil {
		return ""
	}
	return v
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
