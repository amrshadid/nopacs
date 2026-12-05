// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"net/http"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRestartFollowsTheFeedsHistory guards a webhook restarted into a
// history the feed no longer holds, as after a second restore: reading from
// the empty cursor answers the feed's history now, and the loop restarts
// the webhook into it before any attempt, so its row names the history it
// delivers from even while the endpoint fails; once the endpoint answers,
// the event is delivered and a skip from its place is taken.
func TestRestartFollowsTheFeedsHistory(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	w := f.webhook("platform")
	feed := w.History
	cursors := f.space(2)
	if _, err := f.st.RecordWebhookDelivery(f.ctx, tenant.WebhookDelivery{Name: "platform", From: w.Cursor, Outcome: tenant.WebhookRestarted,
		History: "0123456789abcdef0123456789abcdef", Now: f.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	f.ep.answer = func(n int, _ delivery) (int, http.Header) {
		// The second request alone succeeds, so the webhook rests on the
		// first event delivered, waiting to retry the next.
		if n == 2 {
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, nil
	}
	s := f.start(f.config())
	f.waitFor(s, "the failed attempt", func() bool { return f.webhook("platform").LastCode == 500 })
	if got := f.webhook("platform"); got.History != feed || got.Cursor != "" {
		t.Fatalf("while the endpoint fails: history %q cursor %q, want history %q from the empty cursor", got.History, got.Cursor, feed)
	}
	f.clock.add(Schedule[1] * 2)
	f.waitFor(s, "a delivery", func() bool { return f.webhook("platform").Cursor != "" })
	got := f.webhook("platform")
	if got.History != feed {
		t.Fatalf("after the delivery: history %q, want %q", got.History, feed)
	}
	if err := s.Stop(f.ctx); err != nil {
		t.Fatal(err)
	}
	got = f.webhook("platform")
	next := cursors[len(cursors)-1]
	if got.Cursor == next {
		t.Fatal("both events were delivered; the endpoint was to refuse the second")
	}
	controls, ok := f.raw.(tenant.WebhookControls)
	if !ok {
		t.Fatal("the fixture's database takes no webhook controls")
	}
	if _, err := controls.SkipWebhookEvent(f.ctx, "platform", got.Cursor, next, tenant.EventStorageSpace, f.clock.Now(), f.audit(), nil); err != nil {
		t.Errorf("a skip from the webhook's place: %v", err)
	}
}
