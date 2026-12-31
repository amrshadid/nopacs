// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// The events of the worklist and the performed procedure steps (PS3.4
// Annexes K and F). Each carries ids, labels, codes and counts: never a
// patient's value, an accession number, a scheduled time or a UID.
const (
	// EventWorklistStepCreated is a step made (WorklistStepChanged).
	EventWorklistStepCreated EventType = "worklist_step_created"
	// EventWorklistStepUpdated is a step's attributes replaced, or its
	// status moved by its MPPS (WorklistStepChanged).
	EventWorklistStepUpdated EventType = "worklist_step_updated"
	// EventWorklistStepCanceled is a step canceled (WorklistStepChanged).
	EventWorklistStepCanceled EventType = "worklist_step_canceled"
	// EventWorklistStepRemoved is a step removed by retention
	// (WorklistStepRemoved).
	EventWorklistStepRemoved EventType = "worklist_step_removed"
	// EventWorklistRefused is a DIMSE receiver refusing a worklist or MPPS
	// caller (WorklistRefused); the server reports it through AppendEvents.
	EventWorklistRefused EventType = "worklist_refused"
	// EventMPPSInProgress is an N-CREATE taken (MPPSInProgress).
	EventMPPSInProgress EventType = "mpps_in_progress"
	// EventMPPSCompleted is an MPPS completed (MPPSCompleted).
	EventMPPSCompleted EventType = "mpps_completed"
	// EventMPPSDiscontinued is an MPPS discontinued (MPPSDiscontinued).
	EventMPPSDiscontinued EventType = "mpps_discontinued"
	// EventMPPSExpired is an MPPS that ends without its study in the
	// archive: removed at mpps.keep before its study was complete, or
	// completed with every instance accounted for while none of its studies
	// is in the catalog (MPPSExpiredEvent).
	EventMPPSExpired EventType = "mpps_expired"
	// EventStudyCompleted is a study whose completed MPPS's every
	// instance is accounted for (StudyCompleted).
	EventStudyCompleted EventType = "study_completed"
)

// WorklistStepChanged is a step made, changed or canceled, the contract's
// message of that name.
type WorklistStepChanged struct {
	// Step is the step's id.
	Step string `json:"step"`
	// Status is its status after the change.
	Status WorklistStepStatus `json:"status"`
	// Modality is its modality.
	Modality string `json:"modality"`
	// Stations are its scheduled stations' AE titles.
	Stations []string `json:"stations"`
	// typ is the event type it is written as.
	typ EventType
}

// NewWorklistStepEvent returns the event of a step's change of type t
// (EventWorklistStepCreated, EventWorklistStepUpdated or
// EventWorklistStepCanceled), as s stands after it.
func NewWorklistStepEvent(t EventType, s WorklistStep, now time.Time) (EventRecord, error) {
	stations := slices.Clone(s.Stations)
	if stations == nil {
		stations = []string{}
	}
	return NewEvent(&WorklistStepChanged{Step: s.ID, Status: s.Status, Modality: s.Modality, Stations: stations, typ: t}, now)
}

// EventType implements EventPayload.
func (p *WorklistStepChanged) EventType() EventType {
	if p.typ == "" {
		return EventWorklistStepUpdated
	}
	return p.typ
}

// validate implements EventPayload.
func (p *WorklistStepChanged) validate() error {
	if p.typ != "" && p.typ != EventWorklistStepCreated && p.typ != EventWorklistStepUpdated && p.typ != EventWorklistStepCanceled {
		return invalid("a step's change is written as created, updated or canceled")
	}
	if err := master.ValidateID("step id", p.Step); err != nil {
		return err
	}
	if !p.Status.Valid() {
		return invalid("a step's status is one of the contract's")
	}
	if err := validateCodeString("modality", p.Modality); err != nil {
		return err
	}
	if len(p.Stations) > MaxWorklistStepStations {
		return invalid("a step names at most 16 scheduled stations")
	}
	for _, s := range p.Stations {
		if err := ValidateAETitle(s); err != nil {
			return err
		}
	}
	return nil
}

// WorklistStepRemoved is a step retention removed, the contract's message
// of that name.
type WorklistStepRemoved struct {
	// Step is the step's id.
	Step string `json:"step"`
	// Status is its status when it was removed.
	Status WorklistStepStatus `json:"status"`
	// Reason is why it was removed.
	Reason WorklistRemoval `json:"reason"`
}

// EventType implements EventPayload.
func (*WorklistStepRemoved) EventType() EventType { return EventWorklistStepRemoved }

// validate implements EventPayload.
func (p *WorklistStepRemoved) validate() error {
	if err := master.ValidateID("step id", p.Step); err != nil {
		return err
	}
	if !p.Status.Valid() {
		return invalid("a step's status is one of the contract's")
	}
	if p.Reason != WorklistRemovedKept && p.Reason != WorklistRemovedExpired && p.Reason != WorklistRemovedCanceled {
		return invalid("a step is removed kept, expired or canceled")
	}
	return nil
}

// WorklistService is which of a worklist block's services a refused caller
// asked for.
type WorklistService string

// The services of a worklist block.
const (
	// WorklistServiceAssociate is an association, refused before any
	// request.
	WorklistServiceAssociate WorklistService = "associate"
	// WorklistServiceFind is a Modality Worklist C-FIND.
	WorklistServiceFind WorklistService = "find"
	// WorklistServiceMPPS is an N-CREATE or N-SET of an MPPS.
	WorklistServiceMPPS WorklistService = "mpps"
)

// WorklistRefusal is why a worklist or MPPS caller was refused, the
// contract's WorklistRefusal in lowercase without its prefix.
type WorklistRefusal string

// The refusals of a worklist or MPPS caller.
const (
	// WorklistRefusedNotListed is a caller the block does not list.
	WorklistRefusedNotListed WorklistRefusal = "not_listed"
	// WorklistRefusedTLSRequired is a caller on plain TCP where the block
	// requires TLS.
	WorklistRefusedTLSRequired WorklistRefusal = "tls_required"
	// WorklistRefusedAssociations is a caller past qr.caller-associations.
	WorklistRefusedAssociations WorklistRefusal = "caller_associations"
	// WorklistRefusedFinds is a caller past qr.caller-finds-per-minute.
	WorklistRefusedFinds WorklistRefusal = "caller_finds"
	// WorklistRefusedService is a request of a service the block does not
	// turn on.
	WorklistRefusedService WorklistRefusal = "service_off"
)

// worklistRefusals are the refusals, in the contract's order.
var worklistRefusals = []WorklistRefusal{WorklistRefusedNotListed, WorklistRefusedTLSRequired, WorklistRefusedAssociations,
	WorklistRefusedFinds, WorklistRefusedService}

// WorklistRefused is attempts of one caller a receiver's worklist block
// refused for one reason, the contract's message of that name: at most one
// event a minute stands for a caller's refusals of one reason, Count saying
// how many.
type WorklistRefused struct {
	// Receiver names the receiver.
	Receiver string `json:"receiver"`
	// Caller is who called.
	Caller GroupCaller `json:"caller"`
	// Service is what the last refused attempt asked for.
	Service WorklistService `json:"service"`
	// Refusal is why.
	Refusal WorklistRefusal `json:"refusal"`
	// Count is how many attempts the event stands for, at least 1.
	Count int64 `json:"count"`
}

// EventType implements EventPayload.
func (*WorklistRefused) EventType() EventType { return EventWorklistRefused }

// validate implements EventPayload.
func (p *WorklistRefused) validate() error {
	if err := validateCommitmentRefs(p.Receiver, "", "", p.Caller); err != nil {
		return err
	}
	if !slices.Contains(worklistRefusals, p.Refusal) {
		return invalid("a refused worklist caller names one of the contract's refusals")
	}
	if p.Service != WorklistServiceAssociate && p.Service != WorklistServiceFind && p.Service != WorklistServiceMPPS {
		return invalid("a refused worklist caller asked for associate, find or mpps")
	}
	if p.Count < 1 {
		return invalid("a refused worklist caller's count is at least 1")
	}
	return nil
}

// MPPSEvent is what the events of an MPPS's status say: the contract's
// MppsChanged.
type MPPSEvent struct {
	// Receiver names the receiver that took it.
	Receiver string `json:"receiver"`
	// MPPS is the record's id.
	MPPS string `json:"mpps"`
	// Caller is the modality.
	Caller GroupCaller `json:"caller"`
	// Modality is its modality, empty when it gave none.
	Modality string `json:"modality"`
	// Step is the worklist step it performs, empty for none found.
	Step string `json:"step"`
	// PatientLabel and StudyLabel name the study its first instance was
	// archived under, empty while the catalog holds none.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is that study's label.
	StudyLabel string `json:"study_label"`
	// PatientID and StudyID are the ids of the patient and the study
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	// Instances and Series count what it names.
	Instances int64 `json:"instances"`
	// Series counts the series it names.
	Series int64 `json:"series"`
	// ReasonCode is the code value of its discontinuation reason (PS3.16
	// CID 9300), empty for none.
	ReasonCode string `json:"reason_code"`
	// IncorrectWorklistEntry says the reason is DCM 110514, "Incorrect
	// Worklist Entry Selected": its images belong to another order, and the
	// platform decides whether to delete or correct them.
	IncorrectWorklistEntry bool `json:"incorrect_worklist_entry"`
}

// validate checks an MPPS event's fields.
func (p *MPPSEvent) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, ""); err != nil {
		return err
	}
	if err := validateCommitmentRefs(p.Receiver, "", "", p.Caller); err != nil {
		return err
	}
	if err := master.ValidateID("mpps id", p.MPPS); err != nil {
		return err
	}
	if err := validateMPPSFields(p.Modality, p.ReasonCode, nil, p.Step); err != nil {
		return err
	}
	for _, l := range []string{p.PatientLabel, p.StudyLabel} {
		if l != "" && !label.Valid(l) {
			return invalid("an event's labels are valid labels")
		}
	}
	if p.Instances < 0 || p.Series < 0 || p.Instances > MaxMPPSInstances {
		return invalid("an MPPS's counts are 0 to 20000")
	}
	if p.IncorrectWorklistEntry != (p.ReasonCode == MPPSReasonIncorrectWorklistEntry) {
		return invalid("an MPPS event says incorrect_worklist_entry for the reason 110514 alone")
	}
	return nil
}

// MPPSInProgressEvent is an N-CREATE a receiver took.
type MPPSInProgressEvent struct{ MPPSEvent }

// EventType implements EventPayload.
func (*MPPSInProgressEvent) EventType() EventType { return EventMPPSInProgress }

// MPPSCompletedEvent is an MPPS completed.
type MPPSCompletedEvent struct{ MPPSEvent }

// EventType implements EventPayload.
func (*MPPSCompletedEvent) EventType() EventType { return EventMPPSCompleted }

// MPPSDiscontinuedEvent is an MPPS discontinued.
type MPPSDiscontinuedEvent struct{ MPPSEvent }

// EventType implements EventPayload.
func (*MPPSDiscontinuedEvent) EventType() EventType { return EventMPPSDiscontinued }

// MPPSExpiredEvent is an MPPS that ends without its study in the archive:
// one retention removed (mpps.keep) before its study was complete (never
// ended, or completed while an instance it names never arrived), or one
// completed whose every instance is accounted for while none of its studies
// is in the catalog (each deleted since, or every file it names held in
// quarantine), written at that check in place of study_completed. A
// discontinued MPPS, whose images may never come by design, writes none.
type MPPSExpiredEvent struct{ MPPSEvent }

// EventType implements EventPayload.
func (*MPPSExpiredEvent) EventType() EventType { return EventMPPSExpired }

// NewMPPSEvent returns the event of an MPPS that reached status s: in
// progress at its N-CREATE, completed or discontinued at its final N-SET.
func NewMPPSEvent(s MPPSStatus, e MPPSEvent, now time.Time) (EventRecord, error) {
	e.IncorrectWorklistEntry = e.ReasonCode == MPPSReasonIncorrectWorklistEntry
	switch s {
	case MPPSInProgress:
		return NewEvent(&MPPSInProgressEvent{e}, now)
	case MPPSCompleted:
		return NewEvent(&MPPSCompletedEvent{e}, now)
	case MPPSDiscontinued:
		return NewEvent(&MPPSDiscontinuedEvent{e}, now)
	}
	return EventRecord{}, invalid("an MPPS's event is of a status")
}

// StudyCompleted is a study whose completed MPPS's every instance is
// accounted for: archived (or a duplicate of one held) or quarantined. One
// is written per study and MPPS; a platform that receives MPPS waits for
// it rather than for the quiet period.
type StudyCompleted struct {
	// Receiver names the receiver that took the MPPS.
	Receiver string `json:"receiver"`
	// MPPS is the record's id.
	MPPS string `json:"mpps"`
	// PatientLabel and StudyLabel name the study; empty for a study of
	// the MPPS every file of which was quarantined.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is the study's label.
	StudyLabel string `json:"study_label"`
	// PatientID and StudyID are the ids of the patient and the study
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	// Expected is how many instances the MPPS names (series, for one that
	// names series alone).
	Expected int64 `json:"expected"`
	// Archived is how many of them the catalog holds.
	Archived int64 `json:"archived"`
	// Quarantined are those quarantined, by reason, each reason once.
	Quarantined []QuarantineCount `json:"quarantined"`
	// Dropped is how many a discard rule dropped as they arrived.
	Dropped int64 `json:"dropped,omitempty"`
	// Missing is how many are none of these: 0 when the event is written.
	Missing int64 `json:"missing"`
}

// EventType implements EventPayload.
func (*StudyCompleted) EventType() EventType { return EventStudyCompleted }

// validate implements EventPayload.
func (p *StudyCompleted) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, ""); err != nil {
		return err
	}
	if err := ValidateName("receiver", p.Receiver); err != nil {
		return err
	}
	if err := master.ValidateID("mpps id", p.MPPS); err != nil {
		return err
	}
	for _, l := range []string{p.PatientLabel, p.StudyLabel} {
		if l != "" && !label.Valid(l) {
			return invalid("an event's labels are valid labels")
		}
	}
	if p.Expected < 0 || p.Archived < 0 || p.Missing < 0 || p.Dropped < 0 || p.Archived > p.Expected {
		return invalid("a completed study's counts are not negative, and it archived no more than expected")
	}
	for _, q := range p.Quarantined {
		if !q.Code.Valid() || q.Files < 1 {
			return invalid("a quarantine count has a reason code and at least 1 file")
		}
	}
	return nil
}

// MPPSSummary is what a study's MPPS said when one of its receptions
// settled, the contract's message of that name: none, or the state of its
// latest MPPS and how many of the instances it names have arrived.
type MPPSSummary struct {
	// State is the latest MPPS's status, or "none" when no MPPS names the
	// study; empty only in an event written before MPPS were kept.
	State string `json:"state"`
	// Expected is how many instances that MPPS names.
	Expected int64 `json:"expected"`
	// Arrived is how many of them the catalog holds.
	Arrived int64 `json:"arrived"`
	// Dropped is how many of them a discard rule dropped.
	Dropped int64 `json:"dropped,omitempty"`
}

// MPPSSummaryNone is the state of a summary of a study no MPPS names.
const MPPSSummaryNone = "none"

// validate returns an Invalid error unless s holds what a summary may.
func (s MPPSSummary) validate() error {
	switch MPPSStatus(s.State) {
	case "", MPPSSummaryNone, MPPSInProgress, MPPSCompleted, MPPSDiscontinued:
	default:
		return invalid("an MPPS summary's state is none, in_progress, completed or discontinued")
	}
	if s.Expected < 0 || s.Arrived < 0 || s.Arrived > s.Expected {
		return invalid("an MPPS summary's counts are not negative, and no more arrived than expected")
	}
	return nil
}
