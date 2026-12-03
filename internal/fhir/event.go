package fhir

import (
	"errors"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// ErrTooLarge is a study whose resource passes the bound of a body even
// without its instances.
var ErrTooLarge = errors.New("fhir: the study's resource passes the bound of a body")

// StudyOf returns the labels of the study a completion event names: a
// settled reception's (study_settled) or a completed MPPS's
// (study_completed). ok is false for another event, or one that names no
// study (a reception or an MPPS whose every file was quarantined).
func StudyOf(ev tenant.Event) (patientLabel, studyLabel string, ok bool) {
	switch p := ev.Payload.(type) {
	case *tenant.StudySettled:
		patientLabel, studyLabel = p.PatientLabel, p.StudyLabel
	case *tenant.StudyCompleted:
		patientLabel, studyLabel = p.PatientLabel, p.StudyLabel
	default:
		return "", "", false
	}
	return patientLabel, studyLabel, patientLabel != "" && studyLabel != ""
}

// Body returns s as an ImagingStudy of at most maxBytes: with its
// instances, or, when that passes the bound, without them (series and
// counts stay); ErrTooLarge when even that passes it.
func Body(s Study, maxBytes int) ([]byte, error) {
	b, err := ImagingStudy(s, true)
	if err != nil {
		return nil, err
	}
	if len(b) <= maxBytes {
		return b, nil
	}
	if b, err = ImagingStudy(s, false); err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, ErrTooLarge
	}
	return b, nil
}
