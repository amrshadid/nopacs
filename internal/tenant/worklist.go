// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// WorklistStepStatus is where a scheduled procedure step stands, the
// contract's WorklistStepStatus in lowercase without its prefix. Its text
// is what a store keeps.
type WorklistStepStatus string

// The statuses of a step.
const (
	// WorklistScheduled is a step not yet performed.
	WorklistScheduled WorklistStepStatus = "scheduled"
	// WorklistInProgress is a step a modality reported started (an MPPS
	// IN PROGRESS of its study and step id).
	WorklistInProgress WorklistStepStatus = "in_progress"
	// WorklistCompleted is a step whose MPPS was completed.
	WorklistCompleted WorklistStepStatus = "completed"
	// WorklistDiscontinued is a step whose MPPS was discontinued.
	WorklistDiscontinued WorklistStepStatus = "discontinued"
	// WorklistCanceled is a step its platform canceled; it is answered to
	// no modality.
	WorklistCanceled WorklistStepStatus = "canceled"
)

// WorklistStepStatuses returns every status, in the contract's order.
func WorklistStepStatuses() []WorklistStepStatus {
	return []WorklistStepStatus{WorklistScheduled, WorklistInProgress, WorklistCompleted, WorklistDiscontinued, WorklistCanceled}
}

// Valid reports whether s is one of WorklistStepStatuses.
func (s WorklistStepStatus) Valid() bool { return slices.Contains(WorklistStepStatuses(), s) }

// Ended reports whether nothing more follows s: a step completed,
// discontinued or canceled is changed no more.
func (s WorklistStepStatus) Ended() bool {
	return s == WorklistCompleted || s == WorklistDiscontinued || s == WorklistCanceled
}

// The bounds of a step.
const (
	// MaxWorklistStepBytes is the longest a step's attributes are, as DICOM
	// JSON (PS3.18 F.2): Table K.6-1's attributes with long descriptions,
	// codes and alerts take a few KiB.
	MaxWorklistStepBytes = 32 << 10
	// MaxSealedWorklistStep is the longest a step's sealed value is: its
	// attributes and the seal's own bytes.
	MaxSealedWorklistStep = MaxWorklistStepBytes + 1024
	// MaxWorklistStepStations is the most Scheduled Station AE Titles one
	// step names.
	MaxWorklistStepStations = 16
	// MaxWorklistScan is the most steps one worklist query opens and
	// matches: past it the query is answered A700, asking to name a station
	// or a modality.
	MaxWorklistScan = 20_000
	// MaxWorklistSweep is the most steps one retention pass removes.
	MaxWorklistSweep = 1000
)

// WorklistStep is one scheduled procedure step as a store keeps it: the
// columns a query is prefiltered by and its lifecycle in the clear, and
// every value that names or identifies a patient or an order in Sealed,
// the step's attributes as DICOM JSON sealed with the installation key.
type WorklistStep struct {
	// ID is the step's id (master.ValidateID).
	ID string
	// Status is where it stands.
	Status WorklistStepStatus
	// Modality is its Modality (0008,0060).
	Modality string
	// Stations are its Scheduled Station AE Titles (0040,0001), at most
	// MaxWorklistStepStations; none answers it only to a caller that sees
	// every station.
	Stations []string
	// StartDate and StartTime are its Scheduled Procedure Step Start Date
	// (0040,0002) and Time (0040,0003) as given (DA, TM).
	StartDate, StartTime string
	// JoinKey and JoinKeyAsReceived are what its Study Instance UID is
	// found by among arrivals, each HMAC-SHA-256 under the tenant's UID key
	// in lowercase hexadecimal: of the UID a receiver that de-identifies
	// archives it under, and of the UID itself, as a receiver that archives
	// as received keeps it. A copy of the database alone cannot link either
	// to a study.
	JoinKey, JoinKeyAsReceived string
	// Sealed is its attributes sealed; set only by the reads that open
	// steps (WorklistStep, WorklistCandidates, WorklistStepsByJoin).
	Sealed []byte
	// Created and Updated are when it was made and last changed.
	Created, Updated time.Time
	// Arrived is when the first reception of its study was seen settled;
	// zero before.
	Arrived time.Time
	// RemoveAt is when retention removes it: worklist.expire after its
	// start while it is not performed, worklist.keep after it arrives,
	// ends or is canceled.
	RemoveAt time.Time
}

// Validate returns an Invalid error unless s can be kept.
func (s WorklistStep) Validate() error {
	if err := master.ValidateID("step id", s.ID); err != nil {
		return err
	}
	if !s.Status.Valid() {
		return invalid("a step's status is scheduled, in_progress, completed, discontinued or canceled")
	}
	if err := validateCodeString("modality", s.Modality); err != nil {
		return err
	}
	if len(s.Stations) > MaxWorklistStepStations {
		return invalid("a step names at most " + strconv.Itoa(MaxWorklistStepStations) + " scheduled stations")
	}
	for _, st := range s.Stations {
		if err := ValidateAETitle(st); err != nil {
			return err
		}
	}
	if !isDA(s.StartDate) {
		return invalid("a step's start date is a date of eight digits, YYYYMMDD")
	}
	if !isTM(s.StartTime) {
		return invalid("a step's start time is a time HHMMSS.FFFFFF, its later parts optional")
	}
	if !isHex64(s.JoinKey) || !isHex64(s.JoinKeyAsReceived) {
		return invalid("a step's join keys are SHA-256 sums in 64 lowercase hexadecimal digits")
	}
	if len(s.Sealed) == 0 || len(s.Sealed) > MaxSealedWorklistStep {
		return invalid("a step's sealed value is 1 byte to 33 KiB")
	}
	if err := master.ValidateTime("time", s.Created); err != nil {
		return err
	}
	if s.RemoveAt.IsZero() {
		return invalid("a step has a time it is removed at")
	}
	return nil
}

// validateCodeString refuses a value that is not a code string (PS3.5 6.2,
// VR CS): 1 to 16 of A-Z, 0-9, space and underscore.
func validateCodeString(what, v string) error {
	if v == "" || len(v) > 16 {
		return invalid("a " + what + " is 1 to 16 characters")
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != ' ' && c != '_' {
			return invalid("a " + what + " is upper-case letters, digits, space and underscore (DICOM CS)")
		}
	}
	return nil
}

// isDA reports whether v is a DICOM date of eight digits (PS3.5 6.2, DA).
func isDA(v string) bool {
	if len(v) != 8 {
		return false
	}
	_, err := time.Parse("20060102", v)
	return err == nil
}

// isTM reports whether v is a DICOM time (PS3.5 6.2, TM): HH, HHMM,
// HHMMSS or HHMMSS.F to six fraction digits.
func isTM(v string) bool {
	return ParseStartTime("20000101", v) != (time.Time{})
}

// ParseStartTime returns the scheduled start a step's date and time name,
// read as the clock of the archive (a step's times carry no zone), or the
// zero time when either does not read.
func ParseStartTime(date, tm string) time.Time {
	if !isDAShape(date) {
		return time.Time{}
	}
	whole, frac, _ := cut(tm, '.')
	if len(whole) != 2 && len(whole) != 4 && len(whole) != 6 {
		return time.Time{}
	}
	if len(frac) > 6 || (len(frac) == 0 && len(tm) > len(whole)) {
		return time.Time{}
	}
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			return time.Time{}
		}
	}
	padded := (whole + "0000")[:6]
	t, err := time.Parse("20060102150405", date+padded)
	if err != nil {
		return time.Time{}
	}
	return t
}

// isDAShape reports whether v is eight digits.
func isDAShape(v string) bool {
	if len(v) != 8 {
		return false
	}
	for i := 0; i < 8; i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// cut is strings.Cut on a byte.
func cut(s string, sep byte) (before, after string, found bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// WorklistStepChange replaces a step's attributes: its clear columns, join
// keys and sealed value, read again from the attributes given.
type WorklistStepChange struct {
	// Step is the step as it will be: its ID names it; its Status, Created
	// and Arrived are the store's and not read. Its RemoveAt is the removal
	// its new start gives (worklist.expire after it): taken while the step
	// is scheduled and its study has not arrived, since only then does its
	// start decide its removal.
	Step WorklistStep
	// IfUpdated, when not zero, is the update time the change's etag named
	// (ETag): the change is made only while the stored step still has it.
	IfUpdated time.Time
	// Now is when it changes.
	Now time.Time
}

// WorklistStatusChange moves a step to a status, as its MPPS or its
// platform does.
type WorklistStatusChange struct {
	// ID names the step.
	ID string
	// Status is the status it moves to.
	Status WorklistStepStatus
	// RemoveAt, when not zero, is the new time it is removed at.
	RemoveAt time.Time
	// Now is when it moves.
	Now time.Time
}

// WorklistPrefilter is what a worklist query's candidates are read by,
// before their sealed values are opened and matched: the stations a caller
// sees, when the query names one literal value the modality, and when it
// names a start date or a range of them its bounds.
type WorklistPrefilter struct {
	// Stations is what the caller sees.
	Stations WorklistStations
	// Modality, when not empty, is the one modality asked.
	Modality string
	// DateFrom and DateTo bound the start date (DA, both inclusive); empty
	// leaves that side open.
	DateFrom, DateTo string
}

// SettledCursor is where a read of the receptions that settled stopped: the
// end time and id of the last one read; the zero cursor reads from the
// first.
type SettledCursor struct {
	// At is when the last one read ended.
	At time.Time
	// ID is its id.
	ID string
}

// ErrStopCandidates ends the read without an error when the function
// WorklistCandidates calls returns it.
var ErrStopCandidates = errors.New("the read of candidates was stopped")

// WorklistArrival marks a step whose study was seen arrived.
type WorklistArrival struct {
	// ID names the step.
	ID string
	// RemoveAt is when it is removed now that its study arrived.
	RemoveAt time.Time
}

// WorklistRemoval is why retention removed a step, the contract's
// WorklistRemoval in lowercase without its prefix.
type WorklistRemoval string

// The reasons a step is removed.
const (
	// WorklistRemovedKept is a step removed worklist.keep after its study
	// arrived or its MPPS ended.
	WorklistRemovedKept WorklistRemoval = "kept"
	// WorklistRemovedExpired is a step never performed, removed
	// worklist.expire after its scheduled start.
	WorklistRemovedExpired WorklistRemoval = "expired"
	// WorklistRemovedCanceled is a step removed worklist.keep after it was
	// canceled.
	WorklistRemovedCanceled WorklistRemoval = "canceled"
)

// Worklists is what the tenant's database keeps of its scheduled procedure
// steps (PS3.4 Annex K), the worklist its DIMSE receivers answer. Each
// change of a step writes its event with it; a change made through the API
// also writes its audit entry and runs its guard last.
type Worklists interface {
	// CreateWorklistStep keeps a step, with its event worklist_step_created.
	// An id taken is Conflict.
	CreateWorklistStep(ctx context.Context, s WorklistStep, audit master.AuditEntry, guard Guard) (WorklistStep, error)
	// UpdateWorklistStep replaces a step's attributes, with its event
	// worklist_step_updated. A step that does not exist is NotFound; one
	// ended is a precondition failure.
	UpdateWorklistStep(ctx context.Context, c WorklistStepChange, audit master.AuditEntry, guard Guard) (WorklistStep, error)
	// SetWorklistStepStatus moves a step to c.Status with its event
	// worklist_step_updated, or worklist_step_canceled for a cancel; an
	// empty audit entry (no id) writes none. A step already at the status
	// is answered as it is with no event; one ended is a precondition
	// failure; one that does not exist is NotFound.
	SetWorklistStepStatus(ctx context.Context, c WorklistStatusChange, audit master.AuditEntry, guard Guard) (WorklistStep, error)
	// WorklistStep answers a step with its sealed value, or NotFound.
	WorklistStep(ctx context.Context, id string) (WorklistStep, error)
	// ListWorklistSteps answers a page of the steps, by id, without their
	// sealed values; a status not empty keeps only steps at it.
	ListWorklistSteps(ctx context.Context, status WorklistStepStatus, page master.Page) ([]WorklistStep, string, error)
	// WorklistCounts answers how many steps are at each status.
	WorklistCounts(ctx context.Context) (map[WorklistStepStatus]int64, error)
	// WorklistCandidates calls fn with each step not canceled that f lets
	// the caller see, with its sealed value, by id, one at a time as it is
	// read, so a query holds one step in memory at once; fn returning
	// ErrStopCandidates ends the read without an error, any other error
	// ends it with that error.
	WorklistCandidates(ctx context.Context, f WorklistPrefilter, fn func(WorklistStep) error) error
	// WorklistStepsByJoin answers, with their sealed values, the steps not
	// canceled whose join key or join key as received is key.
	WorklistStepsByJoin(ctx context.Context, key string) ([]WorklistStep, error)
	// MarkWorklistArrived records each step's arrival at now, its removal
	// moved as each says; a step already arrived or removed is left alone.
	MarkWorklistArrived(ctx context.Context, arrivals []WorklistArrival, now time.Time) error
	// RemoveWorklistSteps removes at most limit steps whose removal time is
	// at or before now, sealed value and row in one transaction, each with
	// its event worklist_step_removed, and answers how many it removed.
	RemoveWorklistSteps(ctx context.Context, now time.Time, limit int) (int, error)
	// SettledReceptionsSince answers the archived Study Instance UIDs of at
	// most limit receptions that ended done or quarantined after the
	// cursor, in the order they ended, each study once, and the cursor of
	// the last one read (after, when none was): what a step's arrival is
	// joined by.
	SettledReceptionsSince(ctx context.Context, after SettledCursor, limit int) ([]string, SettledCursor, error)
}
