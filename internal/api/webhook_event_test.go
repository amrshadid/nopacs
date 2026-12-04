// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestWebhookHealthEventIsAnswered guards the webhook_health event on the
// API: its type maps to EVENT_TYPE_WEBHOOK_HEALTH both ways (an event read
// and a Watch filter), its payload is answered field for field, and
// EventJSON writes the event as the API's JSON, the form a webhook's body
// carries.
func TestWebhookHealthEventIsAnswered(t *testing.T) {
	t.Parallel()
	e := tenant.Event{Cursor: "c", Type: tenant.EventWebhookHealth, Time: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Payload: &tenant.WebhookHealthChanged{Webhook: "hook", State: tenant.WebhookPaused, Reason: tenant.WebhookReasonAttemptsRanOut, LastCode: 503, ConsecutiveFailures: 10}}
	m := eventMessage("lab1", e)
	got := m.GetWebhookHealth()
	if m.GetType() != v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH || got == nil || got.GetWebhook() != "hook" || got.GetState() != v1.WebhookState_WEBHOOK_STATE_PAUSED ||
		got.GetReason() != v1.WebhookReason_WEBHOOK_REASON_ATTEMPTS_RAN_OUT || got.GetLastCode() != 503 || got.GetConsecutiveFailures() != 10 {
		t.Fatalf("answered as %v", m)
	}
	types, err := eventTypesOf([]v1.EventType{v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH})
	if err != nil || len(types) != 1 || types[0] != tenant.EventWebhookHealth {
		t.Errorf("a filter on the type reads as %v, %v", types, err)
	}
	b, err := EventJSON("lab1", e)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cursor        string `json:"cursor"`
		Tenant        string `json:"tenant"`
		Type          string `json:"type"`
		WebhookHealth struct {
			Webhook string `json:"webhook"`
			State   string `json:"state"`
		} `json:"webhookHealth"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Cursor != "c" || doc.Tenant != "lab1" || doc.Type != "EVENT_TYPE_WEBHOOK_HEALTH" ||
		doc.WebhookHealth.Webhook != "hook" || doc.WebhookHealth.State != "WEBHOOK_STATE_PAUSED" {
		t.Errorf("EventJSON wrote %s (%v)", b, err)
	}
}
