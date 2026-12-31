// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// GivenLabels are the labels given to one study of a retrieve, before the
// study's UID is made its digests.
type GivenLabels struct {
	// StudyUID is the Study Instance UID the study's files carry.
	StudyUID string
	// Patient is the patient's label, and Study the study's, empty for the
	// receiver's naming rule to make it, but for a study that has one already,
	// waiting or archived: it keeps that.
	Patient, Study string
}

// The fields of GivenLabels, as a request and the header line of a file name
// them.
const (
	GivenLabelsUID     = "study_instance_uid"
	GivenLabelsPatient = "patient_label"
	GivenLabelsStudy   = "study_label"
)

// tooManyLabels is the refusal of more labels than one retrieve gives.
func tooManyLabels() error {
	return invalid("a retrieve gives at most " + strconv.Itoa(MaxRetrieveLabels) + " studies their labels: split them over several retrieves")
}

// CheckGivenLabels returns an Invalid error unless labels can be given to the
// studies of one retrieve: at most MaxRetrieveLabels of them, each value well
// formed, a study named once, and a study label given to one study of its
// patient, compared as a file system that ignores case would, where the two
// would be one directory. place names the field of the entry i, or the entry
// when the field is empty: a refusal says where it is and never the value,
// which may be an original UID or a name written there by mistake.
func CheckGivenLabels(labels []GivenLabels, place func(i int, field string) string) error {
	if len(labels) > MaxRetrieveLabels {
		return tooManyLabels()
	}
	studies, names := make(map[string]int, len(labels)), make(map[label.Path]int, len(labels))
	for i, l := range labels {
		refused := func(field, why string) error { return fault.New(fault.Invalid, place(i, field)+": "+why) }
		if err := ValidateStudyUID(l.StudyUID); err != nil {
			return refused(GivenLabelsUID, fault.Message(err))
		}
		if err := ValidateLabel("patient", l.Patient); err != nil {
			return refused(GivenLabelsPatient, fault.Message(err))
		}
		if first, ok := studies[l.StudyUID]; ok {
			return refused(GivenLabelsUID, "names the study of "+place(first, "")+" again; a study is given its labels once")
		}
		studies[l.StudyUID] = i
		if l.Study == "" {
			continue
		}
		if err := ValidateLabel("study", l.Study); err != nil {
			return refused(GivenLabelsStudy, fault.Message(err))
		}
		name := label.Path{Patient: label.Fold(l.Patient), Study: label.Fold(l.Study)}
		if first, ok := names[name]; ok {
			return refused(GivenLabelsStudy, "is the label "+place(first, "")+" gives another study of the patient; a study's label names one study")
		}
		names[name] = i
	}
	return nil
}
