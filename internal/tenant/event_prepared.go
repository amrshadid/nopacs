// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"time"
)

// The events of the prepared patients and studies, each a
// PreparedRecordChanged written in the transaction of what it tells.
const (
	// EventStudyPrepared is a study prepared.
	EventStudyPrepared EventType = "study_prepared"
	// EventPreparedChanged is a waiting patient or study given another label or
	// expiry, a study the Study Instance UID its files came with, or a patient
	// that waits again, its archived studies purged while others wait under it.
	EventPreparedChanged EventType = "prepared_changed"
	// EventStudyFilled is a prepared study whose first files were archived.
	EventStudyFilled EventType = "study_filled"
	// EventPreparedExpired is a patient or a study that ended unfilled
	// (PreparedCause).
	EventPreparedExpired EventType = "prepared_expired"
	// EventPreparedRemoved is a waiting patient or study removed by a request.
	EventPreparedRemoved EventType = "prepared_removed"
)

// preparedEventTypes are the types a PreparedRecordChanged is written as.
var preparedEventTypes = []EventType{EventStudyPrepared, EventPreparedChanged, EventStudyFilled, EventPreparedExpired, EventPreparedRemoved}

// PreparedRecordChanged is what happened to a prepared patient or study, the
// contract's message of that name: its ids and labels, and never a Study
// Instance UID.
type PreparedRecordChanged struct {
	// PatientID is the patient's stable id, and StudyID the study's, empty for
	// what happened to a patient.
	PatientID string `json:"patient_id"`
	StudyID   string `json:"study_id,omitempty"`
	// PatientLabel is the patient's label and StudyLabel the study's, empty
	// for a patient, and for a study whose label the naming rule makes until
	// its files are archived.
	PatientLabel string `json:"patient_label"`
	StudyLabel   string `json:"study_label,omitempty"`
	// Source is what made the record, and UIDGiven whether a study's UID was
	// given.
	Source   PreparedSource `json:"source"`
	UIDGiven bool           `json:"uid_given,omitempty"`
	// Expires is when the record ends unfilled, in microseconds of the epoch.
	Expires int64 `json:"expires"`
	// Cause is why it expired, empty for every other type.
	Cause PreparedCause `json:"cause,omitempty"`
	// typ is the event type it is written as.
	typ EventType
}

// NewPreparedPatientEvent returns the event of type t of the patient p, with
// the cause it expired by, at now.
func NewPreparedPatientEvent(t EventType, p PreparedPatient, cause PreparedCause, now time.Time) (EventRecord, error) {
	return NewEvent(&PreparedRecordChanged{PatientID: p.ID, PatientLabel: p.Label, Source: p.Source, Expires: p.Expires.UnixMicro(), Cause: cause, typ: t}, now)
}

// NewPreparedStudyEvent is NewPreparedPatientEvent of the study s.
func NewPreparedStudyEvent(t EventType, s PreparedStudy, cause PreparedCause, now time.Time) (EventRecord, error) {
	return NewEvent(&PreparedRecordChanged{PatientID: s.PatientID, StudyID: s.ID, PatientLabel: s.PatientLabel, StudyLabel: s.Label, Source: s.Source,
		UIDGiven: s.UIDGiven, Expires: s.Expires.UnixMicro(), Cause: cause, typ: t}, now)
}

// EventType implements EventPayload.
func (p *PreparedRecordChanged) EventType() EventType {
	if p.typ == "" {
		return EventPreparedChanged
	}
	return p.typ
}

// validate implements EventPayload.
func (p *PreparedRecordChanged) validate() error {
	if p.typ != "" && !slices.Contains(preparedEventTypes, p.typ) {
		return invalid("a prepared record's event is one of the contract's")
	}
	if err := ValidateCatalogID("patient", p.PatientID); err != nil {
		return err
	}
	if err := ValidateLabel("patient", p.PatientLabel); err != nil {
		return err
	}
	if p.StudyID != "" {
		if err := ValidateCatalogID("study", p.StudyID); err != nil {
			return err
		}
	} else if p.StudyLabel != "" || p.typ == EventStudyPrepared || p.typ == EventStudyFilled {
		return invalid("an event of a prepared study names its id")
	}
	if p.StudyLabel != "" {
		if err := ValidateLabel("study", p.StudyLabel); err != nil {
			return err
		}
	}
	if !p.Source.valid() {
		return invalid("a prepared record is made by api, upload or retrieve")
	}
	if (p.typ == EventPreparedExpired) != (p.Cause != "") || p.Cause != "" && p.Cause != PreparedNothingArrived && p.Cause != PreparedArchivedElsewhere {
		return invalid("a prepared record that expired says why, and no other does")
	}
	return nil
}
