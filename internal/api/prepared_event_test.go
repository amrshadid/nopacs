// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPreparedEventsAreAnswered guards the events of a prepared study on the
// API: each type maps to its own both ways, a webhook takes it, its payload is
// answered field for field under the field of its type, and EventJSON writes
// it as a webhook's body carries it.
func TestPreparedEventsAreAnswered(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	st := tenant.PreparedStudy{ID: tenant.NewStudyID(), PatientID: tenant.NewPatientID(), PatientLabel: "pat-01", Label: "stu-01",
		Source: tenant.PreparedByAPI, UIDGiven: true, Expires: at.Add(time.Hour)}
	for _, c := range []struct {
		typ   tenant.EventType
		want  v1.EventType
		field string
		of    func(*v1.Event) *v1.PreparedRecordChanged
	}{
		{tenant.EventStudyPrepared, v1.EventType_EVENT_TYPE_STUDY_PREPARED, "studyPrepared", (*v1.Event).GetStudyPrepared},
		{tenant.EventPreparedChanged, v1.EventType_EVENT_TYPE_PREPARED_CHANGED, "preparedChanged", (*v1.Event).GetPreparedChanged},
		{tenant.EventStudyFilled, v1.EventType_EVENT_TYPE_STUDY_FILLED, "studyFilled", (*v1.Event).GetStudyFilled},
		{tenant.EventPreparedExpired, v1.EventType_EVENT_TYPE_PREPARED_EXPIRED, "preparedExpired", (*v1.Event).GetPreparedExpired},
		{tenant.EventPreparedRemoved, v1.EventType_EVENT_TYPE_PREPARED_REMOVED, "preparedRemoved", (*v1.Event).GetPreparedRemoved},
	} {
		cause, wantCause := tenant.PreparedCause(""), v1.PreparedCause_PREPARED_CAUSE_UNSPECIFIED
		if c.typ == tenant.EventPreparedExpired {
			cause, wantCause = tenant.PreparedArchivedElsewhere, v1.PreparedCause_PREPARED_CAUSE_ARCHIVED_UNDER_OTHER_LABELS
		}
		rec, err := tenant.NewPreparedStudyEvent(c.typ, st, cause, at)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := tenant.DecodeEvent(rec.Type(), rec.Payload())
		e := tenant.Event{Cursor: "c", Type: c.typ, Time: at, Payload: p}
		m := eventMessage("lab1", e)
		if got := c.of(m); m.GetType() != c.want || got.GetStudyId() != st.ID || got.GetPatientId() != st.PatientID || got.GetPatientLabel() != "pat-01" ||
			got.GetStudyLabel() != "stu-01" || !got.GetUidGiven() || got.GetSource() != v1.PreparedSource_PREPARED_SOURCE_API ||
			!got.GetExpireTime().AsTime().Equal(st.Expires) || got.GetCause() != wantCause {
			t.Errorf("%s is answered as %v", c.typ, m)
		}
		types, err := eventTypesOf([]v1.EventType{c.want})
		if err != nil || len(types) != 1 || types[0] != c.typ || tenant.ValidateWebhookEventTypes(types) != nil {
			t.Errorf("a filter on %s reads as %v, %v", c.typ, types, err)
		}
		b, err := EventJSON("lab1", e)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		var body struct {
			StudyID string `json:"studyId"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(doc[c.field], &body); err != nil || body.StudyID != st.ID {
			t.Errorf("EventJSON wrote %s (%v)", b, err)
		}
	}
}
