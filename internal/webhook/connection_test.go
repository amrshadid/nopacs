// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"net/netip"
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestNarrowedDestinationsCutAKeptConnection guards a narrowed
// webhook.destinations against a connection kept alive: after one event is
// delivered to example.com, which resolves to the loopback address its
// line's private-address admits, the line loses private-address; the next
// event is refused as a destination not allowed, and never reaches the
// endpoint over the connection the first delivery left open.
func TestNarrowedDestinationsCutAKeptConnection(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	port := strconv.Itoa(f.ep.port())
	if _, err := f.st.SetWebhook(f.ctx, tenant.WebhookChange{Name: "platform", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
		URL: "https://example.com:" + port + "/hooks/platform", Now: f.clock.Now()}, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	f.allow("example.com private-address ports=" + port)
	cfg := f.config()
	cfg.seams.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	first := f.space(1)
	s := f.start(cfg)
	f.waitFor(s, "the first delivery", func() bool { return f.webhook("platform").Cursor == first[0] })
	if open, _ := f.ep.connections(); open != 1 {
		t.Fatalf("%d connections open after the first delivery, want the one kept alive", open)
	}
	f.allow("example.com ports=" + port)
	f.space(1)
	f.waitFor(s, "the refusal recorded", func() bool { return f.webhook("platform").LastPhrase == phraseNotAllowed })
	if n := len(f.ep.deliveries()); n != 1 {
		t.Errorf("%d requests reached the endpoint, want only the one made before the list was narrowed", n)
	}
	if w := f.webhook("platform"); w.Cursor != first[0] || w.Attempt != 1 {
		t.Errorf("after the refusal: %+v", w)
	}
}

// TestConnectionsClosedWithTheirClient guards the connections of a client
// let go: a change of the webhook's URL closes the old client's connection,
// and removing the webhook closes the last one, so no connection outlives
// the loop that made it.
func TestConnectionsClosedWithTheirClient(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	first := f.space(1)
	s := f.start(f.config())
	f.waitFor(s, "the first delivery", func() bool { return f.webhook("platform").Cursor == first[0] })
	if _, err := f.st.SetWebhook(f.ctx, tenant.WebhookChange{Name: "platform", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
		URL: f.ep.srv.URL + "/hooks/moved", Now: f.clock.Now()}, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	second := f.space(1)
	f.waitFor(s, "the delivery to the new URL", func() bool { return f.webhook("platform").Cursor == second[0] })
	f.waitFor(s, "the old client's connection closed", func() bool {
		open, closed := f.ep.connections()
		return open == 1 && closed == 1
	})
	if _, err := f.st.RemoveWebhook(f.ctx, "platform", f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	f.waitFor(s, "the removed webhook's connection closed", func() bool {
		open, _ := f.ep.connections()
		return open == 0
	})
}

// TestARefusedDeliveryIsToldFromAnUnreachableOne guards the two classes of a
// delivery that got no answer: no connection made (the name did not resolve,
// the endpoint refused it, nothing answered in time) is unreachable, which a
// try again may mend; a delivery the installation's rules do not allow, and a
// TLS failure, are not unreachable, and only the first is refused by the
// rules (a setting the server cannot read is the server's fault, so neither
// refused nor unreachable).
func TestARefusedDeliveryIsToldFromAnUnreachableOne(t *testing.T) {
	for _, tc := range []struct {
		phrase               string
		unreachable, refused bool
	}{
		{phraseNoResolve, true, false},
		{phraseRefused, true, false},
		{phraseUnreachable, true, false},
		{phraseNoAnswer, true, false},
		{phraseNotAllowed, false, true},
		{phraseNoDestinations, false, false},
		{phrasePlainHTTP, false, true},
		{phraseBadURL, false, true},
		{phraseTLS, false, false},
		{phraseError, false, false},
	} {
		r := result{phrase: tc.phrase}
		if r.unreachable() != tc.unreachable || r.refused() != tc.refused {
			t.Errorf("%q: unreachable %v, refused %v; want %v and %v", tc.phrase, r.unreachable(), r.refused(), tc.unreachable, tc.refused)
		}
	}
	if !(result{phrase: phraseNoDestinations}).unreadable() || (result{phrase: phraseNotAllowed}).unreadable() {
		t.Error("only a destinations setting that cannot be read is unreadable")
	}
	if (result{code: 503, phrase: phraseNotAllowed}).refused() {
		t.Error("an answered delivery is refused by the rules")
	}
}
