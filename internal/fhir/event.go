// SPDX-License-Identifier: Apache-2.0

package fhir

import (
	"errors"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ErrTooLarge is a study whose resource passes the bound of a body even
// without its instances.
var ErrTooLarge = errors.New("fhir: the study's resource passes the bound of a body")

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

// Ref names the study a platform's copy is to follow after an event, and
// where the catalog holds it now.
type Ref struct {
	// PatientLabel and StudyLabel are the labels the study has after the
	// event: a relabel's new study label, a move's new patient, the labels
	// again after an undo.
	PatientLabel, StudyLabel string
	// StudyID is the study's stable id when the event names it; empty for
	// one that does not (a correction a restore made from its record).
	StudyID string
	// Patient says the event names a whole patient, not one study:
	// StudyLabel and StudyID are empty and PatientLabel is the patient's
	// label after the event (a relabel's new label, the patient a merge
	// filed the studies under). The studies to send are the patient's, read
	// at the event (PatientStudies, HiddenStudies for a published delete).
	Patient bool
	// Removable says a study the catalog does not hold at those labels was
	// taken out by the event (a published delete), so the platform's copy
	// is removed, where for any other event it is left as it is.
	Removable bool
}

// RefOf returns the study event ev asks a FHIR webhook to send, or false for
// an event that names none or one the webhook does not send.
//
// A completion (study_settled, study_completed) names its study. A
// correction published or undone (catalog_changed) names the study it
// touched, at the labels the study has after it: a delete, relabel,
// replace, edit or move of a study or of some of its series. A correction
// of a whole patient (a patient relabel, a merge, a patient's delete or
// edit) names no study: its Ref says Patient, and the caller sends each
// study the patient holds.
//
// A study_settled is always named, whatever its MPPS says: study_completed
// fires once per MPPS, so a series that arrives after the completion is
// mirrored only by the settle that follows it, and a study whose MPPS never
// completes is mirrored only at settle. A study sent at both is the same
// resource: a FHIR server updates it by its conditional update, and a
// notification receiver gets a whole ImagingStudy each time.
func RefOf(ev tenant.Event) (Ref, bool) {
	switch p := ev.Payload.(type) {
	case *tenant.StudySettled:
		return Ref{PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, StudyID: p.StudyID}, p.PatientLabel != "" && p.StudyLabel != ""
	case *tenant.StudyCompleted:
		return Ref{PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, StudyID: p.StudyID}, p.PatientLabel != "" && p.StudyLabel != ""
	case *tenant.CatalogChanged:
		if p.State != record.StateCommitted && p.State != record.StateUndone {
			return Ref{}, false
		}
		if p.StudyLabel == "" {
			return patientRef(p)
		}
		r := Ref{PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, StudyID: p.StudyID,
			Removable: p.Kind == record.KindDelete && p.State == record.StateCommitted}
		if p.State == record.StateCommitted && p.ToLabel != "" {
			switch {
			case p.Kind == record.KindRelabel && p.SeriesLabel == "":
				r.StudyLabel = p.ToLabel
			case p.Kind == record.KindMove:
				r.PatientLabel = p.ToLabel
			}
		}
		return r, true
	}
	return Ref{}, false
}

// patientRef returns the Ref of a correction of a whole patient, or false
// for one that changes no study a platform holds: a replace names a
// quarantined file, and a series label with no study label names nothing.
// A relabel of the patient and a merge leave the studies under the label
// ToLabel names; an undo leaves them under the label the correction
// names; a delete's studies are the hidden ones when it is published.
func patientRef(p *tenant.CatalogChanged) (Ref, bool) {
	if p.PatientLabel == "" || p.SeriesLabel != "" {
		return Ref{}, false
	}
	r := Ref{PatientLabel: p.PatientLabel, Patient: true}
	switch p.Kind {
	case record.KindDelete:
		r.Removable = p.State == record.StateCommitted
	case record.KindRelabel, record.KindMove:
		if p.State == record.StateCommitted && p.ToLabel != "" {
			r.PatientLabel = p.ToLabel
		}
	case record.KindEdit:
	default:
		return Ref{}, false
	}
	return r, true
}
