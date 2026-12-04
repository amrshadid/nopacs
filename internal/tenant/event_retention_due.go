// SPDX-License-Identifier: Apache-2.0

package tenant

import "github.com/amrshadid/nopacs/internal/core/label"

// EventRetentionDue is a study becoming due under a retention rule
// (RetentionDue): written once for a study under a rule, by the store's
// NoteRetentionDue, which the hourly check of retention's clock calls.
const EventRetentionDue EventType = "retention_due"

// MaxRetentionDueNotes bounds the events one NoteRetentionDue writes, so
// one transaction stays short however many studies a rule made due at once;
// the rest are written by the next calls.
const MaxRetentionDueNotes = 1000

// RetentionDue is a study becoming due under a rule, the contract's
// message of that name: the study's labels and the rule's name only,
// never its Study Instance UID or a date read from a file.
type RetentionDue struct {
	// PatientLabel and StudyLabel name the study.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is the study's label.
	StudyLabel string `json:"study_label"`
	// PatientID and StudyID are the ids of the patient and the study
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	// Rule names the rule it became due under.
	Rule string `json:"rule"`
}

// EventType implements EventPayload.
func (*RetentionDue) EventType() EventType { return EventRetentionDue }

// validate implements EventPayload.
func (p *RetentionDue) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, ""); err != nil {
		return err
	}
	if !label.Valid(p.PatientLabel) || !label.Valid(p.StudyLabel) {
		return invalid("a study due under a rule is named by labels that pass the label rule")
	}
	return ValidateName("rule", p.Rule)
}
