// SPDX-License-Identifier: Apache-2.0

package record

import (
	"fmt"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/uid"
)

// validIDs checks the ids a record holds are each of their own level.
func (c Correction) validIDs() error {
	if c.TargetIDs != nil {
		for _, x := range [][2]string{{label.PatientIDPrefix, c.TargetIDs.Patient}, {label.StudyIDPrefix, c.TargetIDs.Study},
			{label.SeriesIDPrefix, c.TargetIDs.Series}} {
			if x[1] != "" && (!label.IDShaped(x[1]) || x[1][:4] != x[0]) {
				return bad("target_ids names an id that is not of its level")
			}
		}
	}
	if c.ToID != "" && !label.IDShaped(c.ToID) {
		return bad("to_id is not an id")
	}
	// A move or a merge goes to a patient or a study, never to a series or
	// an instance: an id of another level would name, in the events a
	// restore rebuilds from the record, a destination no correction has.
	if c.ToID != "" && c.ToID[:4] != label.PatientIDPrefix && c.ToID[:4] != label.StudyIDPrefix {
		return bad("to_id is not a patient's or a study's id")
	}
	if c.RejectionID != "" {
		if c.Kind != KindDelete {
			return bad("only a delete is a rejection's")
		}
		if err := layout.ValidOperationID(c.RejectionID); err != nil {
			return bad("rejection_id: %v", err)
		}
	} else if c.ManualPurge {
		return bad("only a rejection's delete has manual_purge")
	}
	return nil
}

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrFormat, fmt.Sprintf(format, a...))
}

// validTime reports whether t is set and in UTC.
func validTime(t time.Time) bool {
	_, off := t.Zone()
	return !t.IsZero() && off == 0
}

// lowerHex64 reports whether s is 64 lowercase hex digits.
func lowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Validate returns an error wrapping ErrFormat unless c is a record this
// package writes.
func (c Correction) Validate() error {
	if c.Format != Format {
		return bad("format %d is not %d", c.Format, Format)
	}
	if err := layout.ValidOperationID(c.ID); err != nil {
		return bad("id: %v", err)
	}
	switch c.Kind {
	case KindDelete, KindRelabel, KindReplace, KindEdit, KindMove:
	default:
		return bad("kind is delete, relabel, replace, edit or move")
	}
	if !c.State.Valid() {
		return bad("state is not one of the six")
	}
	if c.State == StateUndone && c.Kind != KindDelete && c.Kind != KindEdit && c.Kind != KindMove {
		return bad("only a delete, an edit or a move is undone")
	}
	if !lowerHex64(c.ReasonSHA256) {
		return bad("reason_sha256 is 64 lowercase hex digits")
	}
	if !validTime(c.Created) {
		return bad("created is a time in UTC")
	}
	if err := c.validTimes(); err != nil {
		return err
	}
	if len(c.Series) == 0 || len(c.Series) > MaxSeries {
		return bad("a correction names 1 to %d series", MaxSeries)
	}
	if err := c.validSeries(); err != nil {
		return err
	}
	if err := c.validTarget(); err != nil {
		return err
	}
	if err := c.validIDs(); err != nil {
		return err
	}
	return c.validPurge()
}

// validTimes checks the times against the state.
func (c Correction) validTimes() error {
	if c.State.Published() || c.State == StateUndone {
		if !validTime(c.CommittedAt) || !validTime(c.PurgeAfter) || c.PurgeAfter.Before(c.CommittedAt) || c.CommittedAt.Before(c.Created) {
			return bad("a published correction has committed_at and purge_after in UTC, in order after created")
		}
		return nil
	}
	if !c.CommittedAt.IsZero() || !c.PurgeAfter.IsZero() {
		return bad("a correction that was not published has no committed_at or purge_after")
	}
	return nil
}

// validSeries checks each series' labels and UIDs, and that they name one
// archive: each Series Instance UID once, each series label once in its
// study, one Study Instance UID per study and one study per Study Instance
// UID.
func (c Correction) validSeries() error {
	seriesUID := make(map[string]bool, len(c.Series))
	seriesList := make(map[label.Path]bool, len(c.Series))
	studyUIDOf := map[[2]string]string{}
	studyOf := map[string][2]string{}
	for _, s := range c.Series {
		p := label.Path{Patient: s.Patient, Study: s.Study, Series: s.Series}
		if err := p.Check(); err != nil {
			return bad("a series' labels: %v", err)
		}
		if err := uid.Check(s.StudyUID); err != nil {
			return bad("study_uid: %v", err)
		}
		if err := uid.Check(s.SeriesUID); err != nil {
			return bad("series_uid: %v", err)
		}
		if seriesUID[s.SeriesUID] || seriesList[p] {
			return bad("a correction names each series once")
		}
		seriesUID[s.SeriesUID], seriesList[p] = true, true
		study := [2]string{s.Patient, s.Study}
		if studyUID, ok := studyUIDOf[study]; ok && studyUID != s.StudyUID {
			return bad("a study has one study_uid")
		}
		if other, ok := studyOf[s.StudyUID]; ok && other != study {
			return bad("a study_uid is one study")
		}
		studyUIDOf[study], studyOf[s.StudyUID] = s.StudyUID, study
	}
	return nil
}

// within checks that the series lie within one target at level: one patient,
// one study, or one series (for LevelSeries and LevelInstance).
func (c Correction) within(level string) error {
	first := c.Series[0]
	for _, s := range c.Series[1:] {
		switch {
		case s.Patient != first.Patient:
			return bad("a correction at the %s level is of one patient", level)
		case level != LevelPatient && s.Study != first.Study:
			return bad("a correction at the %s level is of one study", level)
		case level == LevelSeries || level == LevelInstance:
			return bad("a correction at the %s level is of one series", level)
		}
	}
	return nil
}

// labelAt returns the series' label at level.
func (s Series) labelAt(level string) string {
	switch level {
	case LevelPatient:
		return s.Patient
	case LevelStudy:
		return s.Study
	}
	return s.Series
}

// validTarget checks what the kind needs and refuses what it does not.
func (c Correction) validTarget() error {
	switch c.Kind {
	case KindDelete:
		if c.Relabel != nil || c.Replace != nil || c.Move != nil || len(c.Edits) > 0 {
			return bad("a delete has no relabel, replace, move or edits")
		}
		switch c.Level {
		case LevelPatient, LevelStudy, LevelSeries, LevelInstance:
		default:
			return bad("a delete's level is patient, study, series or instance")
		}
		if (c.Level == LevelInstance) != (len(c.Instances) > 0) {
			return bad("an instance delete, and only one, names its instances")
		}
		if err := c.within(c.Level); err != nil {
			return err
		}
		if len(c.Instances) > MaxInstances {
			return bad("an instance delete names at most %d instances", MaxInstances)
		}
		if len(c.Instances) > 0 && len(c.Series) != 1 {
			return bad("an instance delete is in one series")
		}
		for i, u := range c.Instances {
			if err := uid.Check(u); err != nil {
				return bad("an instance's UID: %v", err)
			}
			if i > 0 && u <= c.Instances[i-1] {
				return bad("instances are in byte order, each once")
			}
		}
	case KindRelabel:
		r := c.Relabel
		if r == nil || c.Replace != nil || c.Move != nil || len(c.Edits) > 0 || len(c.Instances) > 0 || c.Level != "" {
			return bad("a relabel has its relabel and nothing of a replace, an edit or a delete")
		}
		if r.Level != LevelPatient && r.Level != LevelStudy && r.Level != LevelSeries {
			return bad("a relabel's level is patient, study or series")
		}
		if !label.Valid(r.From) || !label.Valid(r.To) || r.From == r.To {
			return bad("a relabel changes one label to another valid one")
		}
		if err := c.within(r.Level); err != nil {
			return err
		}
		if c.Series[0].labelAt(r.Level) != r.From {
			return bad("a relabel's from is its series' label at its level")
		}
	case KindReplace:
		r := c.Replace
		if r == nil || c.Relabel != nil || c.Move != nil || len(c.Edits) > 0 || len(c.Instances) > 0 || len(c.Series) != 1 || c.Level != "" ||
			r.SeriesUID != "" {
			return bad("a replace has its replace, one series, and nothing else")
		}
		if err := uid.Check(r.SOPInstanceUID); err != nil {
			return bad("replace: %v", err)
		}
		// The new revision is above the old one, not always the next: a
		// revision an undone edit numbered is never numbered again, so its
		// key never names two files.
		if r.OldRevision < 1 || r.NewRevision <= r.OldRevision || r.NewRevision > layout.MaxRevision {
			return bad("a replace adds a later revision, within 1 to %d", layout.MaxRevision)
		}
		// The two checksums may be equal: a replace that repairs an
		// instance a scrub found damaged puts the bytes it was archived
		// with back, at a key of their own.
		if !lowerHex64(r.OldSHA256) || !lowerHex64(r.NewSHA256) {
			return bad("a replace's two checksums are 64 lowercase hex digits")
		}
	case KindEdit:
		return c.validEdits()
	case KindMove:
		return c.validMove()
	}
	return nil
}

// validPurge checks the purge summary against the state.
func (c Correction) validPurge() error {
	p := c.Purge
	if p == nil {
		if c.State == StatePurged {
			return bad("a purged correction says what the purge did")
		}
		return nil
	}
	if c.State != StatePurging && c.State != StatePurged {
		return bad("only a purging or purged correction has a purge summary")
	}
	if p.Removed < 0 || p.Hidden < 0 || p.Retained < 0 || p.Unknown < 0 {
		return bad("a purge's counts are not negative")
	}
	if !p.RetainUntil.IsZero() && !validTime(p.RetainUntil) {
		return bad("retain_until is a time in UTC")
	}
	return nil
}
