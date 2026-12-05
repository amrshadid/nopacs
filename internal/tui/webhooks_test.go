// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWebhookMadeShowsItsSecretOnce guards making a webhook at three sizes:
// the form sends the name, URL and event types, the secret is shown once on
// its own screen, and leaving it returns to the list with the webhook
// selected, its state a dot and a word.
func TestWebhookMadeShowsItsSecretOnce(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W")
		r.expect("Webhooks of lab1", "no webhook yet", "$ nopacs webhook list lab1")
		r.key("a")
		r.expect("Add a webhook to lab1")
		r.put("Name", "platform")
		r.put("URL", "https://platform.example/in")
		r.expect("Event types", "every type")
		r.markTypes("study-settled")
		r.expect("1 chosen: study-settled")
		r.submit()
		// The test delivery comes first and saves nothing: only after it is
		// Add chosen.
		r.expect("test delivery", "nothing is saved yet")
		if n := r.calls("CreateWebhook"); n != 1 {
			t.Fatalf("%d CreateWebhook calls before Add, want the one test", n)
		}
		r.key("enter")
		r.expect("New webhook secret", "whsec_", "This is the only time the secret is shown", "platform")
		var req v1.CreateWebhookRequest
		lastRequest(t, r, "CreateWebhook", &req)
		if req.GetName() != "platform" || req.GetUrl() != "https://platform.example/in" || len(req.GetEventTypes()) != 1 ||
			req.GetEventTypes()[0] != v1.EventType_EVENT_TYPE_STUDY_SETTLED {
			t.Errorf("the webhook sent is not what was typed: %v", &req)
		}
		r.key("enter", "y")
		r.expect("Webhook platform", "● active", "t test delivery")
		r.refuse("whsec_")
		r.key("esc")
		r.expect("Webhooks of lab1  [1 row]", "● active", "platform")
	})
}

// TestWebhookKeysTestPauseResumeSkipDelete guards the keys on a webhook: t
// shows the test's answer, p pauses at once and asks where to resume from,
// k and d ask for the name typed, and each sends the request named.
func TestWebhookKeysTestPauseResumeSkipDelete(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	if _, err := r.m.c.client.Webhooks.CreateWebhook(t.Context(), &v1.CreateWebhookRequest{Tenant: "lab1", Name: "hook", Url: "https://h.example/in"}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "W")
	r.expect("hook", "● active")
	r.key("t")
	r.expect("Test of webhook hook", "Outcome")
	r.key("esc", "p")
	r.expect("paused")
	r.key("p")
	r.expect("Resume webhook hook", "its place")
	r.key("right", "enter")
	var res v1.ResumeWebhookRequest
	lastRequest(t, r, "ResumeWebhook", &res)
	if !res.GetFromNow() {
		t.Errorf("resume from now was not sent: %v", &res)
	}
	r.key("s")
	r.expect("Skip the next event of webhook hook", "$ nopacs webhook skip lab1 hook --yes")
	r.refuse("--cursor")
	r.typeText("hook")
	r.key("enter")
	var sk v1.SkipWebhookEventRequest
	lastRequest(t, r, "SkipWebhookEvent", &sk)
	if sk.GetCursor() == "" {
		t.Errorf("the skip named no cursor")
	}
	r.key("enter")
	r.expect("Webhook hook", "Secret", "Versions")
	r.key("R")
	r.expect("Rotate the secret of webhook hook", "$ nopacs webhook rotate lab1 hook --overlap 24h")
	// The command line follows the overlap chosen.
	r.key("right")
	r.expect("$ nopacs webhook rotate lab1 hook --overlap 1h")
	r.key("left")
	r.key("enter")
	r.expect("whsec_")
	r.key("enter", "y", "d")
	r.typeText("hook")
	r.key("enter")
	r.expect("webhook hook deleted", "Webhooks of lab1  [0 rows]")
}

// TestWebhookChangesAreTheAdminsAlone guards the keys of the webhooks screen:
// a reader sees the webhooks and is offered no change, and a masked admin
// neither, as the server refuses a masked key every change.
func TestWebhookChangesAreTheAdminsAlone(t *testing.T) {
	for _, g := range []struct {
		grants []keyGrant
		masked bool
	}{{grants: []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}}, {grants: []keyGrant{{role: v1.Role_ROLE_ADMIN}}, masked: true}} {
		setup := addPeers
		if g.masked {
			setup = maskedKeySetup(addPeers)
		}
		r := newKeyRig(t, 120, 40, g.grants, setup)
		r.key("enter", "enter", "W")
		r.expect("Webhooks of lab1", "only an admin")
		// The pane's next step names no key the caller is not offered.
		l := r.m.top().(listScreen)
		pane := strings.Join(webhookPane(r.m.c, l, &row{ref: &v1.Webhook{Name: "hook", State: v1.WebhookState_WEBHOOK_STATE_ACTIVE}}), "\n")
		if strings.Contains(pane, "t tries") || strings.Contains(pane, "s skips") || !strings.Contains(pane, "an admin on the tenant") {
			t.Errorf("the pane offers keys the caller does not have:\n%s", pane)
		}
		helpOf(r, "Webhooks of lab1")
		for _, k := range []string{"rotate secret", "skip event", "pause/resume"} {
			if strings.Contains(r.screen(), k) {
				t.Errorf("the caller is offered %q", k)
			}
		}
	}
}
