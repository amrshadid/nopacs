// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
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
