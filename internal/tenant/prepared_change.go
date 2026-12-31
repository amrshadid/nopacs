// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// PreparedChange is a change of a waiting prepared patient or study: its
// label, its expiry, or both. Its id, its Study Instance UID and the patient a
// study is of never change: a caller keeps the id, and files are matched by
// the UID.
type PreparedChange struct {
	// ID is the record's.
	ID string
	// Label is its new label when SetLabel says so. A label is replaced and
	// never taken back: files may be named by it at any moment.
	Label    string
	SetLabel bool
	// Expires is its new expiry when SetExpires says so; after Now.
	Expires    time.Time
	SetExpires bool
	// IfUpdated is the update time the caller read the record with, by its
	// etag. Required: two people changing one record do not overwrite each
	// other.
	IfUpdated time.Time
	// OwnKey, when not empty, is the id of a key that changes only what it
	// made: a record of another is answered as one the tenant does not hold,
	// and a patient under which another's study waits is not relabeled.
	OwnKey string
	// Now is when it is changed.
	Now time.Time
}

// Validate returns an Invalid error unless c can change a record of the level.
func (c PreparedChange) Validate(level string) error {
	if err := ValidateCatalogID(level, c.ID); err != nil {
		return err
	}
	if !c.SetLabel && !c.SetExpires {
		return invalid("a change of a prepared " + level + " gives its label or its expiry")
	}
	if c.SetLabel {
		if err := ValidateLabel(level, c.Label); err != nil {
			return err
		}
	}
	if err := master.ValidateTime("time a prepared record is changed", c.Now); err != nil {
		return err
	}
	if c.SetExpires {
		if err := master.ValidateTime("prepared record's expiry", c.Expires); err != nil {
			return err
		}
		if !c.Expires.After(c.Now) {
			return invalid("a prepared record expires after it is changed")
		}
	}
	if c.IfUpdated.IsZero() {
		return invalid("a change of a prepared record gives the etag it was read with")
	}
	if c.OwnKey != "" && !validKeyID(c.OwnKey) {
		return invalid("a prepared record's maker is a key's id")
	}
	return nil
}

// PreparedStanding is what decides whether a prepared record can be changed at
// all, read in the change's transaction once the record is locked.
type PreparedStanding struct {
	// State, KeyID, Expires and Updated are the record's.
	State            PreparedState
	KeyID            string
	Expires, Updated time.Time
	// Arriving says a reception not ended was given the record's id, and
	// Archived that the catalog has a row of it.
	Arriving, Archived bool
}

// JudgePreparedChange returns why c cannot change the record of the level
// standing as s, nil when it can; what its new label could clash with is judged
// apart, by the rules of a create.
func JudgePreparedChange(level string, c PreparedChange, s PreparedStanding) error {
	if c.OwnKey != "" && c.OwnKey != s.KeyID {
		return PreparedNotFound(level)
	}
	if err := CheckUpdated("prepared "+level, c.IfUpdated, s.Updated); err != nil {
		return err
	}
	switch {
	case s.State != PreparedWaiting:
		return PreparedNotWaiting(level, s.State)
	case s.Archived:
		return PreparedNotWaiting(level, PreparedFilled)
	case !c.Now.Before(s.Expires):
		return Precondition("the prepared " + level + "'s expiry has passed")
	case s.Arriving:
		return PreparedArriving(level)
	}
	return nil
}

// JudgePreparedPatientExpiry returns the precondition failure of an expiry
// earlier than last, that of a study waiting under the patient: the patient
// waits as long as they do.
func JudgePreparedPatientExpiry(expires, last time.Time) error {
	if expires.Before(last) {
		return Precondition("a study prepared under this patient waits longer than that; change or remove the study first")
	}
	return nil
}

// JudgePreparedPatientLabelChange returns why the prepared patient cannot take
// the label of c, nil when it can: what a create of the label would be refused
// for, files of another study on their way under it and the label of one
// waiting, and another's study waiting under the patient of a key that changes
// only what it made.
func JudgePreparedPatientLabelChange(c PreparedChange, waiting []PreparedStudy, f PreparedFacts) error {
	for _, s := range waiting {
		if c.OwnKey != "" && s.KeyID != c.OwnKey {
			return PreparedOthersWait()
		}
	}
	if err := JudgePreparedPatient(NewPreparedPatient{Label: c.Label}, f); err != nil {
		return err
	}
	if f.LabelsArriving {
		return labelsArriving()
	}
	return nil
}

// PreparedOthersWait is the precondition failure of a key that changes only
// what it made relabeling a patient under which a study of another waits.
func PreparedOthersWait() error {
	return Precondition("studies this key did not prepare wait under this patient; its label is changed by a person")
}

// PreparedOthersPatient is the precondition failure of a key that changes only
// what it made moving the expiry of a patient another prepared, by a study
// that would wait longer than it.
func PreparedOthersPatient() error {
	return Precondition("the study would wait longer than its patient, which this key did not prepare; give it an earlier expiry")
}

// PreparedMoved is the refusal of an identify step whose labels were a
// prepared record's until it was changed: the step runs again and takes the
// labels the record has now. So is a step whose study was given another UID than
// the one its files were matched by.
func PreparedMoved() error {
	return fault.New(fault.Precondition, "the prepared record was changed while its files were being named; they are named again")
}
