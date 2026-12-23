// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWebhookCommands guards the webhook commands end to end against the
// fake: "create" writes the secret alone on standard output and says on
// standard error it is shown once, with --json the whole answer; "show" and
// "list" never print a secret; "update" sends only the fields named;
// "rotate" shows the next secret; "pause" and "resume" change the state;
// "deliveries" lists the log newest first, with the status or the server's
// words and the time taken, never the URL;
// "skip" and "delete" do nothing without --yes, and "skip" sends the place
// it read; "test" exits 1 when the platform refuses; a masked key is
// refused every change (exit 3).
func TestWebhookCommands(t *testing.T) {
	r := newArchiveRig(t)
	res := r.run("webhook", "create", "lab1", "platform", "https://hooks.lab.example/in", "--type", "study-settled")
	first := strings.TrimSpace(res.stdout)
	if res.code != 0 || !strings.HasPrefix(first, "whsec_") || strings.Count(res.stdout, "\n") != 1 ||
		!strings.Contains(res.stderr, "only time the secret is shown") || !strings.Contains(res.stderr, "study-settled") {
		t.Fatalf("webhook create: %+v", res)
	}
	doc := document(t, r.run("webhook", "create", "lab1", "other", "https://hooks.lab.example/other", "--json"))
	if s, _ := doc["secret"].(string); !strings.HasPrefix(s, "whsec_") || doc["webhook"].(map[string]any)["name"] != "other" {
		t.Errorf("webhook create --json: %v", doc)
	}
	show := r.run("webhook", "show", "lab1", "platform")
	if show.code != 0 || strings.Contains(show.stdout, first) || !strings.Contains(show.stdout, "study-settled") ||
		!strings.Contains(show.stdout, "active") || strings.Contains(show.stdout, "cursor-0") {
		t.Errorf("webhook show: %+v", show)
	}
	if loud := r.run("webhook", "show", "lab1", "platform", "--verbose"); !strings.Contains(loud.stdout, "Place in the feed:") || !strings.Contains(loud.stdout, "cursor-0") {
		t.Errorf("webhook show --verbose: %+v", loud)
	}
	list := r.run("webhook", "list", "lab1")
	if list.code != 0 || !strings.Contains(list.stdout, "NAME") || strings.Index(list.stdout, "other") > strings.Index(list.stdout, "platform") ||
		strings.Contains(list.stdout, "whsec_") {
		t.Errorf("webhook list: %+v", list)
	}
	if res := r.run("webhook", "update", "lab1", "platform", "--all-types"); res.code != 0 || !strings.Contains(res.stdout, "every type") {
		t.Errorf("webhook update --all-types: %+v", res)
	}
	if res := r.run("webhook", "update", "lab1", "platform"); res.code != 2 {
		t.Errorf("webhook update with nothing to change: %+v, want exit 2", res)
	}
	rot := r.run("webhook", "rotate", "lab1", "platform", "--overlap", "1h")
	if second := strings.TrimSpace(rot.stdout); rot.code != 0 || !strings.HasPrefix(second, "whsec_") || second == first {
		t.Errorf("webhook rotate: %+v", rot)
	}
	if res := r.run("webhook", "show", "lab1", "platform"); !strings.Contains(res.stdout, "2, 1 (signs until") {
		t.Errorf("the versions after a rotation: %s", res.stdout)
	}
	if res := r.run("webhook", "pause", "lab1", "platform"); res.code != 0 || !strings.Contains(res.stdout, "paused (requested)") {
		t.Errorf("webhook pause: %+v", res)
	}
	if res := r.run("webhook", "resume", "lab1", "platform", "--from-now", "--verbose"); res.code != 0 || !strings.Contains(res.stdout, "active") ||
		!strings.Contains(res.stdout, "cursor-now") {
		t.Errorf("webhook resume --from-now: %+v", res)
	}
	before := r.fake.Requests()
	if res := r.run("webhook", "skip", "lab1", "platform"); res.code != 2 || r.fake.Requests() != before {
		t.Errorf("webhook skip without --yes: %+v", res)
	}
	if res := r.run("webhook", "skip", "lab1", "platform", "--yes"); res.code != 0 || !strings.Contains(res.stdout, "past one event of type study-settled") {
		t.Errorf("webhook skip: %+v", res)
	}
	if res := r.run("webhook", "test", "lab1", "platform"); res.code != 0 || !strings.Contains(res.stdout, "HTTP 204") || !strings.Contains(res.stdout, "Event id:") || strings.Contains(res.stdout, "Webhook id") {
		t.Errorf("webhook test: %+v, want the test delivery's id labeled Event id", res)
	}
	r.must("webhook", "create", "lab1", "refusing", "https://hooks.lab.example/refuses")
	if res := r.run("webhook", "test", "lab1", "refusing"); res.code != 1 || !strings.Contains(res.stdout, "HTTP 500") {
		t.Errorf("webhook test of a refusing platform: %+v, want exit 1", res)
	}
	if res := r.run("webhook", "deliveries", "lab1", "refusing"); res.code != 0 || !strings.Contains(res.stdout, "ANSWER") ||
		!strings.Contains(res.stdout, "HTTP 500, the endpoint answered an error") || !strings.Contains(res.stdout, "the endpoint could not be reached in time") ||
		!strings.Contains(res.stdout, "10s") || !strings.Contains(res.stdout, "WEBHOOK-ID") || !strings.Contains(res.stdout, "evt_fakewebhookid00000000000a") || strings.Index(res.stdout, "HTTP 500") > strings.Index(res.stdout, "could not be reached") ||
		strings.Contains(res.stdout, "hooks.lab.example") {
		t.Errorf("webhook deliveries: %+v", res)
	}
	if doc := document(t, r.run("webhook", "deliveries", "lab1", "platform", "--json")); len(doc["deliveries"].([]any)) != 2 || doc["deliveries"].([]any)[0].(map[string]any)["webhookId"] != "evt_fakewebhookid00000000000a" {
		t.Errorf("webhook deliveries --json: %v", doc)
	}
	if res := r.run("webhook", "deliveries", "lab1", "nobody"); res.code != 4 {
		t.Errorf("the deliveries of a webhook not there: %+v, want exit 4", res)
	}
	if res := r.run("webhook", "delete", "lab1", "other"); res.code != 2 {
		t.Errorf("webhook delete without --yes: %+v", res)
	}
	if res := r.run("webhook", "delete", "lab1", "other", "--yes"); res.code != 0 {
		t.Errorf("webhook delete: %+v", res)
	}
	if res := r.run("webhook", "show", "lab1", "other"); res.code != 4 {
		t.Errorf("a webhook removed: %+v, want exit 4", res)
	}
	r.fake.SetCallerMasked(true)
	for _, args := range [][]string{
		{"webhook", "create", "lab1", "x", "https://hooks.lab.example/x"},
		{"webhook", "pause", "lab1", "platform"},
		{"webhook", "rotate", "lab1", "platform"},
	} {
		if res := r.run(args...); res.code != 3 {
			t.Errorf("%v by a masked key: %+v, want exit 3", args, res)
		}
	}
	if res := r.run("webhook", "show", "lab1", "platform"); res.code != 0 {
		t.Errorf("a masked key reads a webhook: %+v", res)
	}
}

// TestWatchWebhookHealth guards the line "watch" writes for a
// webhook_health event: the webhook, its state, its reason and its failures.
func TestWatchWebhookHealth(t *testing.T) {
	r := jobRig(t)
	r.fake.QueueEvent("lab1", &v1.Event{Cursor: "w1", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH,
		Payload: &v1.Event_WebhookHealth{WebhookHealth: &v1.WebhookHealthChanged{Webhook: "platform", State: v1.WebhookState_WEBHOOK_STATE_PAUSED,
			Reason: v1.WebhookReason_WEBHOOK_REASON_ATTEMPTS_RAN_OUT, LastCode: 503, ConsecutiveFailures: 10}}})
	res := r.run("tenant", "watch", "lab1", "--count", "1")
	if res.code != 0 || !strings.Contains(res.stdout, "webhook-health") ||
		!strings.Contains(res.stdout, "webhook platform is paused (attempts ran out) after 10 failures in a row") {
		t.Errorf("watch of a webhook_health event: %+v", res)
	}
}
