// SPDX-License-Identifier: Apache-2.0

package tenant

import "time"

// HoldChanged is a hold placed, released, or found on a storage and made
// active, the contract's HoldChanged message. It never carries the reason,
// a person's words about a patient, which only an operator is answered.
type HoldChanged struct {
	// Hold is the hold's id, and State its state after the change.
	Hold  string    `json:"hold"`
	State HoldState `json:"state"`
	// PatientLabel, StudyLabel and SeriesLabel are what it covers, empty
	// below the level it names.
	PatientLabel string `json:"patient_label,omitempty"`
	StudyLabel   string `json:"study_label,omitempty"`
	SeriesLabel  string `json:"series_label,omitempty"`
	// WholeTenant says it covers every patient.
	WholeTenant bool `json:"whole_tenant,omitempty"`
	// FoundOnStorage says its record was found with no row.
	FoundOnStorage bool `json:"found_on_storage,omitempty"`
}

// EventType implements EventPayload.
func (*HoldChanged) EventType() EventType { return EventHoldChanged }

// validate implements EventPayload.
func (p *HoldChanged) validate() error {
	if err := ValidateHoldID(p.Hold); err != nil {
		return err
	}
	if p.State != HoldActive && p.State != HoldReleased {
		return invalid("a hold's event says active or released")
	}
	return HoldTarget{Patient: p.PatientLabel, Study: p.StudyLabel, Series: p.SeriesLabel, WholeTenant: p.WholeTenant}.Validate()
}

// HoldChangedEvent returns the event of h as it stands after a change made
// at now.
func HoldChangedEvent(h Hold, now time.Time) (EventRecord, error) {
	return NewEvent(&HoldChanged{Hold: h.ID, State: h.State, PatientLabel: h.Target.Patient, StudyLabel: h.Target.Study,
		SeriesLabel: h.Target.Series, WholeTenant: h.Target.WholeTenant, FoundOnStorage: h.FoundOnStorage}, now)
}

// RetentionClockChanged is the tenant's retention paused for its clock, or
// resumed when an admin confirmed the time, the contract's RetentionClock
// message.
type RetentionClockChanged struct {
	// Paused says it is paused now.
	Paused bool `json:"paused"`
	// StepMicros is how far forward the clock moved, in microseconds; zero
	// when it resumes.
	StepMicros int64 `json:"step_us,omitempty"`
	// Trusted is the latest time retention trusts; zero when it trusted
	// none before.
	Trusted time.Time `json:"trusted,omitzero"`
}

// EventType implements EventPayload.
func (*RetentionClockChanged) EventType() EventType { return EventRetentionClock }

// validate implements EventPayload.
func (p *RetentionClockChanged) validate() error {
	if p.StepMicros < 0 || (!p.Paused && p.StepMicros != 0) {
		return invalid("a clock's step is not negative, and is told only of a pause")
	}
	return nil
}

// RetentionClockEvent returns the event of c after it was paused or resumed
// at now.
func RetentionClockEvent(c RetentionClock, now time.Time) (EventRecord, error) {
	p := &RetentionClockChanged{Paused: c.Paused, Trusted: storedTime(c.Trusted)}
	if c.Paused {
		p.StepMicros = c.Step.Microseconds()
	}
	return NewEvent(p, now)
}
