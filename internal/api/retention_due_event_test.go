// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRetentionDueEventIsAnswered guards the retention_due event on the
// API: its type maps to EVENT_TYPE_RETENTION_DUE both ways (an event read
// and a Watch or webhook filter), its payload is answered field for field,
// and EventJSON writes it as a webhook's body carries it.
func TestRetentionDueEventIsAnswered(t *testing.T) {
	t.Parallel()
	e := tenant.Event{Cursor: "c", Type: tenant.EventRetentionDue, Time: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC),
		Payload: &tenant.RetentionDue{PatientLabel: "pat-01", StudyLabel: "stu-01", Rule: "trial7"}}
	m := eventMessage("lab1", e)
	got := m.GetRetentionDue()
	if m.GetType() != v1.EventType_EVENT_TYPE_RETENTION_DUE || got == nil || got.GetPatientLabel() != "pat-01" || got.GetStudyLabel() != "stu-01" ||
		got.GetRule() != "trial7" {
		t.Fatalf("answered as %v", m)
	}
	types, err := eventTypesOf([]v1.EventType{v1.EventType_EVENT_TYPE_RETENTION_DUE})
	if err != nil || len(types) != 1 || types[0] != tenant.EventRetentionDue {
		t.Errorf("a filter on the type reads as %v, %v", types, err)
	}
	if err := tenant.ValidateWebhookEventTypes(types); err != nil {
		t.Errorf("a webhook refuses the type: %v", err)
	}
	b, err := EventJSON("lab1", e)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Type         string `json:"type"`
		RetentionDue struct {
			PatientLabel string `json:"patientLabel"`
			StudyLabel   string `json:"studyLabel"`
			Rule         string `json:"rule"`
		} `json:"retentionDue"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Type != "EVENT_TYPE_RETENTION_DUE" || doc.RetentionDue.PatientLabel != "pat-01" ||
		doc.RetentionDue.StudyLabel != "stu-01" || doc.RetentionDue.Rule != "trial7" {
		t.Errorf("EventJSON wrote %s (%v)", b, err)
	}
}
