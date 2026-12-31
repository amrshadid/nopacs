// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"
)

// TestPreparedEventsSayWhatHappened guards the events of a prepared record:
// each type read back as itself with the record's ids, labels and expiry; an
// expiry says why and no other event does; and a study's event without its
// id, or with an id of another level, is refused.
func TestPreparedEventsSayWhatHappened(t *testing.T) {
	s := PreparedStudy{ID: NewStudyID(), PatientID: NewPatientID(), PatientLabel: "pat-01", Label: "stu-01", Source: PreparedByAPI, UIDGiven: true,
		Expires: eventTime}
	for _, typ := range preparedEventTypes {
		cause := PreparedCause("")
		if typ == EventPreparedExpired {
			cause = PreparedNothingArrived
		}
		e, err := NewPreparedStudyEvent(typ, s, cause, eventTime)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		p, ok := DecodeEvent(e.Type(), e.Payload())
		got, is := p.(*PreparedRecordChanged)
		if !ok || !is || got.EventType() != typ || got.StudyID != s.ID || got.PatientID != s.PatientID || got.StudyLabel != "stu-01" ||
			got.PatientLabel != "pat-01" || !got.UIDGiven || got.Expires != eventTime.UnixMicro() || got.Cause != cause {
			t.Errorf("%s reads back as %+v (%v)", typ, p, ok)
		}
		other := PreparedArchivedElsewhere
		if cause != "" {
			other = ""
		}
		if _, err := NewPreparedStudyEvent(typ, s, other, eventTime); err == nil || !strings.Contains(err.Error(), "says why") {
			t.Errorf("%s with the cause %q: %v, want it refused", typ, other, err)
		}
	}
	p := PreparedPatient{ID: s.PatientID, Label: "pat-01", Source: PreparedByAPI, Expires: eventTime}
	if _, err := NewPreparedPatientEvent(EventPreparedRemoved, p, "", eventTime); err != nil {
		t.Errorf("a patient removed: %v", err)
	}
	if _, err := NewPreparedPatientEvent(EventStudyFilled, p, "", eventTime); err == nil {
		t.Error("a study filled without its id was accepted")
	}
	s.ID = s.PatientID
	if _, err := NewPreparedStudyEvent(EventStudyFilled, s, "", eventTime); err == nil {
		t.Error("a study's event with a patient's id was accepted")
	}
}
