// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// MPPSStatus is where a Modality Performed Procedure Step stands (PS3.4
// F.1, Performed Procedure Step Status (0040,0252)), in lowercase. Its text
// is what a store keeps.
type MPPSStatus string

// The statuses of an MPPS.
const (
	// MPPSInProgress is IN PROGRESS, the only status an N-CREATE makes.
	MPPSInProgress MPPSStatus = "in_progress"
	// MPPSCompleted is COMPLETED, final.
	MPPSCompleted MPPSStatus = "completed"
	// MPPSDiscontinued is DISCONTINUED, final.
	MPPSDiscontinued MPPSStatus = "discontinued"
)

// Valid reports whether s is one of the statuses.
func (s MPPSStatus) Valid() bool {
	return s == MPPSInProgress || s == MPPSCompleted || s == MPPSDiscontinued
}

// Final reports whether s is completed or discontinued: an MPPS at either
// is no longer updated (PS3.4 F.7.2.2.2).
func (s MPPSStatus) Final() bool { return s == MPPSCompleted || s == MPPSDiscontinued }

// The bounds of an MPPS.
const (
	// MaxMPPSInstances is the most instances one MPPS names across its
	// Performed Series Sequence: a large multi-phase CT study.
	MaxMPPSInstances = 20_000
	// MaxMPPSSeries is the most series one MPPS names.
	MaxMPPSSeries = 1000
	// MaxMPPSStudies is the most studies one MPPS names in its Scheduled
	// Step Attributes Sequence: a grouped procedure step names several.
	MaxMPPSStudies = 16
	// MaxMPPSPass is the most MPPS one completion pass checks.
	MaxMPPSPass = 64
	// MaxMPPSSweep is the most MPPS one retention pass removes.
	MaxMPPSSweep = 1000
)

// MPPSReasonIncorrectWorklistEntry is the discontinuation reason
// "Incorrect Worklist Entry Selected" (DCM 110514, PS3.16 CID 9300): the
// images it made belong to another order.
const MPPSReasonIncorrectWorklistEntry = "110514"

// MPPSRecord is an MPPS as a store keeps it. It holds no value of the
// MPPS's data set: its UID and its studies' UIDs are those the receiver
// archives under (remapped at a receiver that de-identifies), its dates are
// the server's receive times, never the modality's, which a date-shifting
// profile would otherwise leak.
type MPPSRecord struct {
	// ID is the record's id, what events name it by (master.ValidateID).
	ID string
	// UID is its SOP Instance UID as the receiver archives it.
	UID string
	// Receiver names the receiver that took it.
	Receiver string
	// CallingAE and Address are its modality's Calling AE Title and its
	// address and port.
	CallingAE, Address string
	// Status is where it stands.
	Status MPPSStatus
	// Modality is its Modality (0008,0060).
	Modality string
	// ReasonCode is the code value of its discontinuation reason (PS3.16
	// CID 9300), empty for none.
	ReasonCode string
	// Studies are the Study Instance UIDs its Scheduled Step Attributes
	// Sequence names, as the receiver archives them, each once.
	Studies []string
	// StepID names the worklist step it performs, empty for none found.
	StepID string
	// Instances and Series count what its Performed Series Sequence names.
	Instances, Series int64
	// Created, Updated and Ended are when it was received, last set, and
	// reached a final status (zero before).
	Created, Updated, Ended time.Time
	// Completed says its study_completed events were written.
	Completed bool
	// RemoveAt is when retention removes it: mpps.keep after it ends, or
	// after it was made for one that never does.
	RemoveAt time.Time
}

// MPPSInstance is one instance an MPPS's Performed Series Sequence names,
// by the UIDs the receiver archives under. A series whose Referenced Image
// and Non-Image Sequences are empty (type 2) is one entry with no SOP
// Instance UID.
type MPPSInstance struct {
	// SeriesUID is its Series Instance UID.
	SeriesUID string
	// SOPInstanceUID is its SOP Instance UID; empty for a series named
	// without instances.
	SOPInstanceUID string
}

// validateMPPSInstances returns an Invalid error unless list is within the
// bounds of one MPPS.
func validateMPPSInstances(list []MPPSInstance) error {
	if len(list) > MaxMPPSInstances {
		return invalid("an MPPS names at most 20000 instances")
	}
	seriesUID := map[string]bool{}
	for _, in := range list {
		if err := ValidateSeriesUID(in.SeriesUID); err != nil {
			return err
		}
		if in.SOPInstanceUID != "" {
			if err := ValidateInstanceUID(in.SOPInstanceUID); err != nil {
				return err
			}
		}
		seriesUID[in.SeriesUID] = true
	}
	if len(seriesUID) > MaxMPPSSeries {
		return invalid("an MPPS names at most 1000 series")
	}
	return nil
}

// MPPSCreate is an N-CREATE a receiver took.
type MPPSCreate struct {
	// Record is the MPPS as kept: its Status is MPPSInProgress; Instances,
	// Series, Updated, Ended and Completed are the store's.
	Record MPPSRecord
	// Instances are what its Performed Series Sequence names now.
	Instances []MPPSInstance
}

// Validate returns an Invalid error unless c can be kept.
func (c MPPSCreate) Validate() error {
	r := c.Record
	if err := master.ValidateID("mpps id", r.ID); err != nil {
		return err
	}
	if err := ValidateInstanceUID(r.UID); err != nil {
		return err
	}
	if err := ValidateName("receiver", r.Receiver); err != nil {
		return err
	}
	if r.CallingAE != "" {
		if err := ValidateAETitle(r.CallingAE); err != nil {
			return err
		}
	}
	if len(r.Address) > MaxAddressRange {
		return invalid("a caller's address is at most 64 characters")
	}
	if r.Status != MPPSInProgress {
		return invalid("an MPPS is made in progress")
	}
	if err := validateMPPSFields(r.Modality, r.ReasonCode, r.Studies, r.StepID); err != nil {
		return err
	}
	if err := master.ValidateTime("time", r.Created); err != nil {
		return err
	}
	if r.RemoveAt.IsZero() {
		return invalid("an MPPS has a time it is removed at")
	}
	return validateMPPSInstances(c.Instances)
}

// validateMPPSFields checks the fields an N-CREATE and an N-SET give.
func validateMPPSFields(modality, reason string, studyUIDs []string, step string) error {
	if modality != "" {
		if err := validateCodeString("modality", modality); err != nil {
			return err
		}
	}
	if len(reason) > 16 {
		return invalid("a discontinuation reason's code value is at most 16 characters")
	}
	if len(studyUIDs) > MaxMPPSStudies {
		return invalid("an MPPS names at most 16 studies")
	}
	for i, s := range studyUIDs {
		if err := validateUID("Study Instance UID", s); err != nil {
			return err
		}
		if slices.Contains(studyUIDs[:i], s) {
			return invalid("an MPPS names each study once")
		}
	}
	if step != "" {
		return master.ValidateID("step id", step)
	}
	return nil
}

// MPPSSet is an N-SET a receiver took: what it changes of an MPPS.
type MPPSSet struct {
	// UID names the MPPS by its archived SOP Instance UID.
	UID string
	// Status is the status it moves to; empty keeps it.
	Status MPPSStatus
	// ReasonCode, when not empty, is its discontinuation reason.
	ReasonCode string
	// Instances, when not nil, replace what its Performed Series Sequence
	// names (PS3.4 F.7.2.2.2: a sequence in an N-SET is given whole).
	Instances *[]MPPSInstance
	// RemoveAt, when not zero, is the new time it is removed at.
	RemoveAt time.Time
	// Now is when it is set.
	Now time.Time
}

// Validate returns an Invalid error unless s can be applied.
func (s MPPSSet) Validate() error {
	if err := ValidateInstanceUID(s.UID); err != nil {
		return err
	}
	if s.Status != "" && !s.Status.Valid() {
		return invalid("an MPPS's status is in_progress, completed or discontinued")
	}
	if err := validateMPPSFields("", s.ReasonCode, nil, ""); err != nil {
		return err
	}
	if s.Instances != nil {
		if err := validateMPPSInstances(*s.Instances); err != nil {
			return err
		}
	}
	return master.ValidateTime("time", s.Now)
}

// MPPSRecords is what the tenant's database keeps of the Modality Performed
// Procedure Steps its DIMSE receivers take (PS3.4 Annex F): a row per MPPS
// and a row per instance it names, by archived UIDs, and the events and
// audit entries of each change, written with it.
type MPPSRecords interface {
	// CreateMPPS keeps an N-CREATE, with its event mpps_in_progress and its
	// audit entry. A UID the tenant holds is Conflict.
	CreateMPPS(ctx context.Context, c MPPSCreate, audit master.AuditEntry) (MPPSRecord, error)
	// SetMPPS applies an N-SET, with its audit entry, and the event
	// mpps_completed or mpps_discontinued when it reaches a final status. A
	// UID the tenant does not hold is NotFound; an MPPS at a final status is
	// a precondition failure, and nothing is written.
	SetMPPS(ctx context.Context, s MPPSSet, audit master.AuditEntry) (MPPSRecord, error)
	// MPPS answers the MPPS of that archived UID, or NotFound.
	MPPS(ctx context.Context, uid string) (MPPSRecord, error)
	// CompleteMPPS checks at most MaxMPPSPass completed MPPS of the
	// receiver whose events are not yet written and whose next check is due
	// at now, the earliest due first, each counted outside the write that
	// marks it: one found with an instance missing is checked again later,
	// the delay growing with the time since it ended (so a few that never
	// complete do not keep the others from their turn), and is due at once
	// again when a reception of one of its studies settles. One whose every instance
	// named is in the catalog (archived, or a duplicate of one held) or
	// quarantined, or, for one that names series alone, every series of it
	// has a series or a quarantined file, gets one study_completed event
	// per study it names, and is marked completed. It answers how many it
	// completed.
	CompleteMPPS(ctx context.Context, receiver string, now time.Time) (int, error)
	// RemoveMPPS removes at most limit MPPS whose removal time is at or
	// before now, with the instances they name, and answers how many.
	RemoveMPPS(ctx context.Context, now time.Time, limit int) (int, error)
}
