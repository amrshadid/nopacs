// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
)

// EventStudySettled is a reception reaching an end (StudySettled): the
// signal a platform waits for to know what an arrival of a study brought.
const EventStudySettled EventType = "study_settled"

// MaxSettledSeries is the most series one summary lists; a reception that
// archived into more says so (IngestSummary.SeriesTruncated).
const MaxSettledSeries = 1000

// MaxStudyArrivals is the most arrivals StudyIngest answers, the
// earliest first; a study received more times says so.
const MaxStudyArrivals = 50

// SettledSeries is what one reception did to one series: its labels place the
// series, and no value read from a file is in it.
type SettledSeries struct {
	// Label is the series' label.
	Label string `json:"label"`
	// ID is the series' stable id (ser_...), kept by every relabel and
	// move, so a platform follows the series by it. Empty in an event
	// written before series carried it.
	ID string `json:"id,omitempty"`
	// InstancesArchivedNow is how many instances the reception confirmed
	// in the series.
	InstancesArchivedNow int64 `json:"instances_archived_now"`
	// InstancesInSeriesNow is how many instances the series holds, whichever
	// arrival brought them.
	InstancesInSeriesNow int64 `json:"instances_in_series_now"`
	// Bytes are the bytes the reception archived into the series.
	Bytes int64 `json:"bytes"`
}

// QuarantineCount is the files a reception quarantined for one reason.
type QuarantineCount struct {
	// Code is the reason.
	Code QuarantineReason `json:"code"`
	// Files is how many files, at least 1.
	Files int64 `json:"files"`
}

// IngestSummary is what a reception brought, read from its own rows: the
// series it archived into and the files it quarantined by reason.
type IngestSummary struct {
	// Series are the series it confirmed instances in, by series id (the
	// order they were made), at most MaxSettledSeries.
	Series []SettledSeries `json:"series"`
	// SeriesTruncated says there were more series than Series lists.
	SeriesTruncated bool `json:"series_truncated"`
	// Quarantined are the files it quarantined, by reason code in byte
	// order, each reason once.
	Quarantined []QuarantineCount `json:"quarantined"`
	// RuleSet is the version of the receiver's rule set that routed it,
	// zero when none did.
	RuleSet int32 `json:"rule_set"`
	// Profile and ProfileVersion name the profile version its files were
	// de-identified with, empty and zero when it archived as received.
	Profile string `json:"profile"`
	// ProfileVersion is the version of Profile.
	ProfileVersion int32 `json:"profile_version"`
	// MPPS is what the study's latest MPPS said: a platform that receives
	// MPPS waits for its study_completed, one without keeps to the quiet
	// period.
	MPPS MPPSSummary `json:"mpps"`
}

// validate returns an Invalid error unless s holds only what a summary may.
func (s IngestSummary) validate() error {
	if len(s.Series) > MaxSettledSeries {
		return invalid("a summary lists at most " + strconv.Itoa(MaxSettledSeries) + " series")
	}
	for _, sc := range s.Series {
		if !label.Valid(sc.Label) {
			return invalid("an event's labels are valid labels")
		}
		if err := validateEventIDs("", "", sc.ID); err != nil {
			return err
		}
		if sc.InstancesArchivedNow < 0 || sc.InstancesInSeriesNow < 0 || sc.Bytes < 0 {
			return invalid("a series' counts are not negative")
		}
	}
	for _, q := range s.Quarantined {
		if !q.Code.Valid() || q.Files < 1 {
			return invalid("a quarantine count has a reason code and at least 1 file")
		}
	}
	if s.RuleSet < 0 || s.ProfileVersion < 0 {
		return invalid("a version is not negative")
	}
	if err := s.MPPS.validate(); err != nil {
		return err
	}
	if s.Profile != "" {
		return ValidateName("profile", s.Profile)
	}
	if s.ProfileVersion != 0 {
		return invalid("a version needs a profile")
	}
	return nil
}

// StudySettled is a reception reaching an end, the contract's message of
// that name: written with the step that ended it, so a platform that reads
// the feed learns, once per arrival, what the arrival brought and how it
// ended. "Settled" is quiet, not whole: a sender that pauses past the quiet
// period makes a later arrival, which says FirstArrival false. It carries
// labels, codes, ids and counts, never a UID, a Patient ID or a name.
type StudySettled struct {
	// Reception is the reception's id.
	Reception string `json:"reception"`
	// Receiver names the receiver it arrived at.
	Receiver string `json:"receiver"`
	// Arrival is its arrival number, and FirstArrival whether it is 1.
	Arrival int `json:"arrival"`
	// FirstArrival is true for the study's first arrival at the tenant.
	FirstArrival bool `json:"first_arrival"`
	// PatientLabel and StudyLabel are its labels, empty for a reception
	// that ended before it was identified (every file quarantined).
	PatientLabel string `json:"patient_label"`
	// StudyLabel is its study's label.
	StudyLabel string `json:"study_label"`
	// PatientID and StudyID are the ids of the patient and the study
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	// State is the end it reached: done, quarantined or failed.
	State reception.State `json:"state"`
	// Counts are its totals at the end.
	Counts EventCounts `json:"counts"`
	// IngestSummary is the series it archived into and what it quarantined.
	IngestSummary
	// RetryOf is the failed reception it runs again, empty unless made by
	// RetryReception.
	RetryOf string `json:"retry_of"`
	// Deidentified says the receiver de-identified what it received when the
	// event was written (the store fills it, FillEventIDs); false in an event
	// written before it was kept, whose receiver's profile then is not known.
	Deidentified bool `json:"deidentified,omitempty"`
}

// EventType implements EventPayload.
func (*StudySettled) EventType() EventType { return EventStudySettled }

// validate implements EventPayload.
func (p *StudySettled) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, ""); err != nil {
		return err
	}
	if err := master.ValidateID("reception id", p.Reception); err != nil {
		return err
	}
	if err := ValidateName("receiver", p.Receiver); err != nil {
		return err
	}
	if p.Arrival < 1 || p.FirstArrival != (p.Arrival == 1) {
		return invalid("an arrival number is at least 1, and the first arrival is number 1")
	}
	if !slices.Contains([]reception.State{reception.Done, reception.Quarantined, reception.Failed}, p.State) {
		return invalid("a settled reception ended as done, quarantined or failed")
	}
	for _, l := range []string{p.PatientLabel, p.StudyLabel} {
		if l != "" && !label.Valid(l) {
			return invalid("an event's labels are valid labels")
		}
	}
	c := p.Counts
	for _, n := range []int64{c.FilesReceived, c.BytesReceived, c.FilesArchived, c.BytesArchived, c.FilesDuplicate,
		c.BytesDuplicate, c.FilesQuarantined, c.BytesQuarantined, c.FilesReleased} {
		if n < 0 {
			return invalid("a reception's counts are not negative")
		}
	}
	if err := p.IngestSummary.validate(); err != nil {
		return err
	}
	if p.RetryOf != "" {
		return master.ValidateID("retried reception id", p.RetryOf)
	}
	return nil
}

// StudySettledEvent returns the event of a reception that has reached an
// end, with what it brought, at the time of its last step. A reception not
// at an end has no such event.
func StudySettledEvent(r Reception, s IngestSummary) (EventRecord, error) {
	if s.Series == nil {
		s.Series = []SettledSeries{}
	}
	if s.Quarantined == nil {
		s.Quarantined = []QuarantineCount{}
	}
	return NewEvent(&StudySettled{
		Reception: r.ID, Receiver: r.Receiver, Arrival: r.Arrival, FirstArrival: r.Arrival == 1,
		PatientLabel: r.PatientLabel, StudyLabel: r.StudyLabel, State: r.State, Counts: EventCounts(r.Counts),
		IngestSummary: s, RetryOf: r.RetryOf,
	}, r.StepTime)
}

// StudyArrival is one arrival of a study as StudyIngest answers it: the
// reception, where it is, and what it brought so far.
type StudyArrival struct {
	// Reception is the reception as the store keeps it.
	Reception Reception
	// Summary is what it brought; for one in progress, so far.
	Summary IngestSummary
}

// StudyIngest is every arrival of a study, the earliest first, as the
// read of a study's completion answers.
type StudyIngest struct {
	// Arrivals are the receptions of the study's Study Instance UID, at most
	// MaxStudyArrivals.
	Arrivals []StudyArrival
	// Truncated says the study was received more times than Arrivals
	// lists.
	Truncated bool
	// Unended counts the study's arrivals that have not ended, listed or
	// not: the study is settled only when it is 0, so an arrival past those
	// Arrivals lists still keeps it open.
	Unended int
}
