// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestTopicsChangedEventIsAnswered guards the topics_changed event on the
// API: its type maps to EVENT_TYPE_TOPICS_CHANGED both ways (an event read
// and a Watch or webhook filter), its payload is answered field for field,
// level included, and EventJSON writes it as a webhook's body carries it.
func TestTopicsChangedEventIsAnswered(t *testing.T) {
	t.Parallel()
	e := tenant.Event{Cursor: "c", Type: tenant.EventTopicsChanged, Time: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
		Payload: &tenant.TopicsChanged{Level: tenant.TopicStudy, PatientLabel: "pat-01", StudyLabel: "stu-01",
			PatientID: "pat_aaaaaaaaaaaaaaaa", StudyID: "stu_aaaaaaaaaaaaaaaa", Added: []string{"cohort-a"}, Removed: []string{"qc.fail"}}}
	m := eventMessage("lab1", e)
	got := m.GetTopicsChanged()
	if m.GetType() != v1.EventType_EVENT_TYPE_TOPICS_CHANGED || got == nil || got.GetLevel() != v1.TopicLevel_TOPIC_LEVEL_STUDY ||
		got.GetPatientLabel() != "pat-01" || got.GetStudyLabel() != "stu-01" || got.GetSeriesLabel() != "" || got.GetStudyId() != "stu_aaaaaaaaaaaaaaaa" ||
		!slices.Equal(got.GetAdded(), []string{"cohort-a"}) || !slices.Equal(got.GetRemoved(), []string{"qc.fail"}) {
		t.Fatalf("answered as %v", m)
	}
	types, err := eventTypesOf([]v1.EventType{v1.EventType_EVENT_TYPE_TOPICS_CHANGED})
	if err != nil || len(types) != 1 || types[0] != tenant.EventTopicsChanged {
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
		Type          string `json:"type"`
		TopicsChanged struct {
			Level   string   `json:"level"`
			Study   string   `json:"studyLabel"`
			Added   []string `json:"added"`
			Removed []string `json:"removed"`
		} `json:"topicsChanged"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Type != "EVENT_TYPE_TOPICS_CHANGED" || doc.TopicsChanged.Level != "TOPIC_LEVEL_STUDY" ||
		doc.TopicsChanged.Study != "stu-01" || !slices.Equal(doc.TopicsChanged.Added, []string{"cohort-a"}) {
		t.Errorf("EventJSON wrote %s (%v)", b, err)
	}
}
