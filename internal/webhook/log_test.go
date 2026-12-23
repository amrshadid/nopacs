// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestDeliveryLogKeepsEachAttempt guards the delivery log the loop writes:
// a failed attempt and the delivery after it are each a row, newest first,
// with the status answered, the fixed phrase, the time the request took
// (measured on the server's clock) and the event's cursor; a refusal before
// any request is a row with no status and its phrase. No row holds the
// webhook's URL, its query or anything the endpoint answered.
func TestDeliveryLogKeepsEachAttempt(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	cursors := f.space(1)
	f.ep.answer = func(n int, _ delivery) (int, http.Header) {
		// The server's clock moves while the request is in flight, so the
		// latency recorded is exactly that move.
		f.clock.add(250 * time.Millisecond)
		if n == 1 {
			return http.StatusInternalServerError, nil
		}
		return http.StatusNoContent, nil
	}
	s := f.start(f.config())
	f.waitFor(s, "the failed attempt", func() bool { return f.webhook("platform").LastCode == 500 })
	f.clock.add(Schedule[1] * 2)
	f.waitFor(s, "the delivery", func() bool { return f.webhook("platform").Cursor == cursors[0] })
	if err := s.Stop(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, next, err := f.st.ListWebhookAttempts(f.ctx, "platform", master.Page{Limit: 10})
	if err != nil || next != "" {
		t.Fatalf("ListWebhookAttempts = %v, next %q", err, next)
	}
	if len(rows) != 2 {
		t.Fatalf("the log holds %d rows, want 2: %+v", len(rows), rows)
	}
	delivered, failed := rows[0], rows[1]
	if delivered.Code != 204 || delivered.Phrase != phraseDelivered || delivered.Event != cursors[0] || delivered.Latency != 250*time.Millisecond {
		t.Errorf("the newest row = %+v, want 204 %q for %s in 250ms", delivered, phraseDelivered, cursors[0])
	}
	if failed.Code != 500 || failed.Phrase != phraseError || failed.Event != cursors[0] || failed.Latency != 250*time.Millisecond {
		t.Errorf("the older row = %+v, want 500 %q for %s in 250ms", failed, phraseError, cursors[0])
	}
	if !failed.Time.Before(delivered.Time) {
		t.Errorf("the failed attempt at %v is not before the delivery at %v", failed.Time, delivered.Time)
	}
	for _, r := range rows {
		if strings.Contains(r.Phrase, "hooks/") || strings.Contains(r.Phrase, "127.0.0.1") {
			t.Errorf("a row's phrase names the endpoint: %q", r.Phrase)
		}
	}
}

// TestDeliveryLogKeepsARefusal guards that an attempt the installation's
// rules refuse before any request is a row of the log too, with no status
// and the refusal's fixed phrase.
func TestDeliveryLogKeepsARefusal(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	f.allow("192.0.2.1")
	cursors := f.space(1)
	s := f.start(f.config())
	f.waitFor(s, "the refusal recorded", func() bool { return f.webhook("platform").LastPhrase != "" })
	if err := s.Stop(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, _, err := f.st.ListWebhookAttempts(f.ctx, "platform", master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Code != 0 || rows[0].Phrase != phraseNotAllowed || rows[0].Event != cursors[0] {
		t.Fatalf("the log = %+v, want one row with no status and %q", rows, phraseNotAllowed)
	}
	if len(f.ep.deliveries()) != 0 {
		t.Fatalf("%d requests reached the endpoint, want none", len(f.ep.deliveries()))
	}
}

// TestDeliveryLogNamesTheWebhookIDTheEndpointGot guards that the webhook-id
// the delivery log answers for a row (derived from the row's cursor and the
// history it names, as the API does) is the header the endpoint received on
// that attempt, on a failed attempt and on the delivery after it, so a
// platform can find in the log the request it logged (Standard Webhooks:
// webhook-id).
func TestDeliveryLogNamesTheWebhookIDTheEndpointGot(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	cursors := f.space(1)
	f.ep.answer = func(n int, _ delivery) (int, http.Header) {
		if n == 1 {
			return http.StatusInternalServerError, nil
		}
		return http.StatusNoContent, nil
	}
	s := f.start(f.config())
	f.waitFor(s, "the failed attempt", func() bool { return f.webhook("platform").LastCode == 500 })
	f.clock.add(Schedule[1] * 2)
	f.waitFor(s, "the delivery", func() bool { return f.webhook("platform").Cursor == cursors[0] })
	if err := s.Stop(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, _, err := f.st.ListWebhookAttempts(f.ctx, "platform", master.Page{Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListWebhookAttempts = %d rows, %v; want 2", len(rows), err)
	}
	f.ep.mu.Lock()
	got := append([]delivery(nil), f.ep.got...)
	f.ep.mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("the endpoint received %d requests, want 2", len(got))
	}
	for i, r := range rows {
		history, err := f.st.EventCursorHistory(r.Event)
		if err != nil {
			t.Fatalf("EventCursorHistory(%q) = %v", r.Event, err)
		}
		logged := tenant.WebhookMessageID(history, r.Event)
		// The log is newest first; the endpoint's list is in arrival order.
		header := got[len(got)-1-i].id
		if logged == "" || logged != header {
			t.Errorf("row %d names webhook-id %q, the endpoint received %q", i, logged, header)
		}
	}
}
