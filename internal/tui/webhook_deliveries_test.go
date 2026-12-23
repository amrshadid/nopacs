// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWebhookDeliveriesFromRowAndScreen guards the delivery log: l on a
// webhook's row, and on its screen, opens its recent attempts newest first,
// each with the platform's answer or the server's words and the time taken,
// with the command that lists them, and never the URL.
func TestWebhookDeliveriesFromRowAndScreen(t *testing.T) {
	r := newRig(t, 170, 40, addPeers)
	if _, err := r.m.c.client.Webhooks.CreateWebhook(t.Context(), &v1.CreateWebhookRequest{Tenant: "lab1", Name: "hook", Url: "https://h.example/in"}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "W")
	r.expect("hook", "● active")
	r.key("l")
	r.expect("Deliveries of webhook hook", "HTTP 204, delivered", "the endpoint could not be reached in time", "evt_fakewebhookid", "$ nopacs webhook deliveries lab1 hook")
	r.refuse("https://h.example")
	var req v1.ListWebhookDeliveriesRequest
	lastRequest(t, r, "ListWebhookDeliveries", &req)
	if req.GetTenant() != "lab1" || req.GetName() != "hook" {
		t.Errorf("the log asked for is not the webhook's: %v", &req)
	}
	r.key("esc", "enter")
	r.expect("Webhook hook")
	r.key("l")
	r.expect("Deliveries of webhook hook", "HTTP 204, delivered")
}
