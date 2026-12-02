package tenant

import (
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
)

// EventSessionSettled is a reception reaching an end (SessionSettled): the
// signal a platform waits for to know what an arrival of a study brought.
const EventSessionSettled EventType = "session_settled"

// MaxSettledScans is the most scans one summary lists; a reception that
// archived into more says so (IngestSummary.ScansTruncated).
const MaxSettledScans = 1000

// MaxSessionArrivals is the most arrivals SessionIngest answers, the
// earliest first; a session received more times says so.
const MaxSessionArrivals = 50

// SettledScan is what one reception did to one scan: its labels place the
// scan, and no value read from a file is in it.
type SettledScan struct {
	// Label is the scan's label.
	Label string `json:"label"`
	// InstancesArchivedNow is how many instances the reception confirmed
	// in the scan.
	InstancesArchivedNow int64 `json:"instances_archived_now"`
	// InstancesInScanNow is how many instances the scan holds, whichever
	// arrival brought them.
	InstancesInScanNow int64 `json:"instances_in_scan_now"`
	// Bytes are the bytes the reception archived into the scan.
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
// scans it archived into and the files it quarantined by reason.
type IngestSummary struct {
	// Scans are the scans it confirmed instances in, by scan id (the
	// order they were made), at most MaxSettledScans.
	Scans []SettledScan `json:"scans"`
	// ScansTruncated says there were more scans than Scans lists.
	ScansTruncated bool `json:"scans_truncated"`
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
	// MPPS waits for its session_completed, one without keeps to the quiet
	// period.
	MPPS MPPSSummary `json:"mpps"`
}

// validate returns an Invalid error unless s holds only what a summary may.
func (s IngestSummary) validate() error {
	if len(s.Scans) > MaxSettledScans {
		return invalid("a summary lists at most " + strconv.Itoa(MaxSettledScans) + " scans")
	}
	for _, sc := range s.Scans {
		if !label.Valid(sc.Label) {
			return invalid("an event's labels are valid labels")
		}
		if sc.InstancesArchivedNow < 0 || sc.InstancesInScanNow < 0 || sc.Bytes < 0 {
			return invalid("a scan's counts are not negative")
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

// SessionSettled is a reception reaching an end, the contract's message of
// that name: written with the step that ended it, so a platform that reads
// the feed learns, once per arrival, what the arrival brought and how it
// ended. "Settled" is quiet, not whole: a sender that pauses past the quiet
// period makes a later arrival, which says FirstArrival false. It carries
// labels, codes, ids and counts, never a UID, a Patient ID or a name.
type SessionSettled struct {
	// Reception is the reception's id.
	Reception string `json:"reception"`
	// Receiver names the receiver it arrived at.
	Receiver string `json:"receiver"`
	// Arrival is its arrival number, and FirstArrival whether it is 1.
	Arrival int `json:"arrival"`
	// FirstArrival is true for the study's first arrival at the tenant.
	FirstArrival bool `json:"first_arrival"`
	// SubjectLabel and SessionLabel are its labels, empty for a reception
	// that ended before it was identified (every file quarantined).
	SubjectLabel string `json:"subject_label"`
	// SessionLabel is its session's label.
	SessionLabel string `json:"session_label"`
	// SubjectID and SessionID are the ids of the subject and the session
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	SubjectID string `json:"subject_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// State is the end it reached: done, quarantined or failed.
	State reception.State `json:"state"`
	// Counts are its totals at the end.
	Counts EventCounts `json:"counts"`
	// IngestSummary is the scans it archived into and what it quarantined.
	IngestSummary
	// RetryOf is the failed reception it runs again, empty unless made by
	// RetryReception.
	RetryOf string `json:"retry_of"`
}

// EventType implements EventPayload.
func (*SessionSettled) EventType() EventType { return EventSessionSettled }

// validate implements EventPayload.
func (p *SessionSettled) validate() error {
	if err := validateEventIDs(p.SubjectID, p.SessionID, ""); err != nil {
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
	for _, l := range []string{p.SubjectLabel, p.SessionLabel} {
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

// SessionSettledEvent returns the event of a reception that has reached an
// end, with what it brought, at the time of its last step. A reception not
// at an end has no such event.
func SessionSettledEvent(r Reception, s IngestSummary) (EventRecord, error) {
	if s.Scans == nil {
		s.Scans = []SettledScan{}
	}
	if s.Quarantined == nil {
		s.Quarantined = []QuarantineCount{}
	}
	return NewEvent(&SessionSettled{
		Reception: r.ID, Receiver: r.Receiver, Arrival: r.Arrival, FirstArrival: r.Arrival == 1,
		SubjectLabel: r.SubjectLabel, SessionLabel: r.SessionLabel, State: r.State, Counts: EventCounts(r.Counts),
		IngestSummary: s, RetryOf: r.RetryOf,
	}, r.StepTime)
}

// SessionArrival is one arrival of a session as SessionIngest answers it: the
// reception, where it is, and what it brought so far.
type SessionArrival struct {
	// Reception is the reception as the store keeps it.
	Reception Reception
	// Summary is what it brought; for one in progress, so far.
	Summary IngestSummary
}

// SessionIngest is every arrival of a session, the earliest first, as the
// read of a study's completion answers.
type SessionIngest struct {
	// Arrivals are the receptions of the session's study, at most
	// MaxSessionArrivals.
	Arrivals []SessionArrival
	// Truncated says the session was received more times than Arrivals
	// lists.
	Truncated bool
}
