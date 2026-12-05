// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/retryafter"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestScheduleIsStandardWebhooks guards the retry schedule against the
// Standard Webhooks values, the jitter's bounds of 20% either way, the
// failures that do not count waiting by failures in a row, Retry-After
// taken up to 24 hours (as said for a failure that does not count, only to
// lengthen the wait for a counted one), and the schedule spent after its
// tenth attempt.
func TestScheduleIsStandardWebhooks(t *testing.T) {
	want := []time.Duration{0, 5 * time.Second, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 5 * time.Hour,
		10 * time.Hour, 14 * time.Hour, 20 * time.Hour, 24 * time.Hour}
	if !slices.Equal(Schedule, want) {
		t.Fatalf("Schedule = %v, want %v", Schedule, want)
	}
	for attempts := 1; attempts < len(Schedule); attempts++ {
		if got := wait(attempts, int64(attempts), true, 0, 0.5); got != Schedule[attempts] {
			t.Errorf("after %d attempts the wait is %v, want %v", attempts, got, Schedule[attempts])
		}
		low, high := wait(attempts, 0, true, 0, 0), wait(attempts, 0, true, 0, 0.999999)
		if low != time.Duration(float64(Schedule[attempts])*0.8) || high < time.Duration(float64(Schedule[attempts])*1.199) || high > time.Duration(float64(Schedule[attempts])*1.2) {
			t.Errorf("after %d attempts the jitter spans %v to %v", attempts, low, high)
		}
	}
	if got := wait(1, 3, false, 0, 0.5); got != Schedule[3] {
		t.Errorf("a third throttled failure waits %v, want %v", got, Schedule[3])
	}
	if got := wait(1, 50, false, 0, 0.5); got != 24*time.Hour {
		t.Errorf("a long run of throttled failures waits %v, want the last entry", got)
	}
	if got := wait(1, 1, true, 90*time.Second, 0.5); got != 90*time.Second {
		t.Errorf("Retry-After of 90 s waits %v", got)
	}
	if got := wait(1, 1, true, 48*time.Hour, 0.5); got != MaxRetryAfter {
		t.Errorf("Retry-After of two days waits %v, want %v", got, MaxRetryAfter)
	}
	if got := wait(2, 2, true, time.Second, 0.5); got != Schedule[2] {
		t.Errorf("a counted failure with Retry-After of 1 s waits %v, want the schedule's %v", got, Schedule[2])
	}
	if got := wait(1, 4, false, time.Second, 0.5); got != time.Second {
		t.Errorf("a throttled failure with Retry-After of 1 s waits %v, want 1 s", got)
	}
	if spent(9) || !spent(10) {
		t.Error("the schedule is spent after its tenth attempt, not before")
	}
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{"120": 2 * time.Minute, "0": 0, "-5": 0, "soon": 0, "": 0,
		"999999999": MaxRetryAfter, now.Add(time.Hour).Format(http.TimeFormat): time.Hour, now.Add(-time.Hour).Format(http.TimeFormat): 0} {
		if got := retryafter.Read(v, now, MaxRetryAfter); got != want {
			t.Errorf("Retry-After %q is %v, want %v", v, got, want)
		}
	}
}

// TestMessageID guards the webhook-id: "evt_" and 26 lowercase base32
// characters, the same for the same history and cursor, another for
// another of either.
func TestMessageID(t *testing.T) {
	a := messageID("h1", "c1")
	if len(a) != 30 || !strings.HasPrefix(a, "evt_") || strings.Trim(a[4:], "abcdefghijklmnopqrstuvwxyz234567") != "" {
		t.Errorf("id %q", a)
	}
	if messageID("h1", "c1") != a || messageID("h2", "c1") == a || messageID("h1", "c2") == a {
		t.Error("the id is not a function of the history and the cursor alone")
	}
}

// TestDeliveryInOrderAtLeastOnce guards delivery end to end over TLS: the
// events after the webhook's place, of its types, reach the endpoint in the
// feed's order, one at a time, each signed under its secret over id,
// timestamp and body; an event answered 500 is tried again with the same
// id, after the schedule's wait, before any event after it; the place moves
// only after a 2xx; an event of another type is not delivered.
func TestDeliveryInOrderAtLeastOnce(t *testing.T) {
	f := newFixture(t)
	sec := f.addWebhook("platform", tenant.EventStorageSpace)
	cursors := f.space(3)
	f.ep.answer = func(n int, _ delivery) (int, http.Header) {
		if n == 2 {
			return http.StatusInternalServerError, nil
		}
		return http.StatusOK, nil
	}
	s := f.start(f.config())
	f.waitFor(s, "the failed attempt", func() bool { return f.webhook("platform").LastCode == 500 })
	w := f.webhook("platform")
	if w.Cursor != cursors[0] || w.Attempt != 1 || w.ConsecutiveFailures != 1 || w.LastCode != 500 {
		t.Fatalf("after the second event's failure: %+v", w)
	}
	if want := f.clock.Now().Add(Schedule[1]); !w.NextAttempt.Equal(want) {
		t.Errorf("next attempt %v, want %v", w.NextAttempt, want)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(f.ep.deliveries()); n != 2 {
		t.Fatalf("%d deliveries before the retry was due, want 2: one in flight, in order", n)
	}
	f.clock.add(Schedule[1])
	f.waitFor(s, "every event delivered", func() bool { return f.webhook("platform").Cursor == cursors[2] })
	got := f.ep.deliveries()
	if len(got) != 4 {
		t.Fatalf("%d requests, want 4", len(got))
	}
	ids := make([]string, len(got))
	for i, d := range got {
		ids[i] = d.id
		ts, err := strconv.ParseInt(d.timestamp, 10, 64)
		if err != nil || d.signature != sec.Sign(d.id, ts, d.body) {
			t.Errorf("request %d: signature %q does not verify", i, d.signature)
		}
		var body struct {
			Type string `json:"type"`
			Data struct {
				Tenant  string            `json:"tenant"`
				History string            `json:"history"`
				Event   map[string]string `json:"event"`
			} `json:"data"`
		}
		if err := json.Unmarshal(d.body, &body); err != nil || body.Type != "nopacs.storage_space" || body.Data.Tenant != "lab" || body.Data.History == "" {
			t.Errorf("request %d: body %s", i, d.body)
		}
		if body.Data.History != "" && d.id != messageID(body.Data.History, body.Data.Event["cursor"]) {
			t.Errorf("request %d: id %s is not the event's", i, d.id)
		}
	}
	if ids[1] != ids[2] || ids[0] == ids[1] || ids[2] == ids[3] {
		t.Errorf("ids %v: the retry must carry the failed attempt's id, and each event its own", ids)
	}
	if w := f.webhook("platform"); w.Attempt != 0 || w.ConsecutiveFailures != 0 || w.LastCode != 200 || w.State != tenant.WebhookActive {
		t.Errorf("after the deliveries: %+v", w)
	}
}

// TestDeliveryPausesWhenTheScheduleIsSpent guards the end of the schedule:
// an endpoint that always fails gets exactly ten attempts, and the webhook
// is then paused (attempts_ran_out) with a webhook_health event and its
// place kept, nothing dropped.
func TestDeliveryPausesWhenTheScheduleIsSpent(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	start := f.webhook("platform").Cursor
	f.space(1)
	f.ep.answer = func(int, delivery) (int, http.Header) { return http.StatusServiceUnavailable, nil }
	s := f.start(f.config())
	f.waitFor(s, "the pause", func() bool {
		if w := f.webhook("platform"); w.State == tenant.WebhookActive && len(f.ep.deliveries()) > 0 && f.clock.Now().Before(w.NextAttempt) {
			f.clock.add(25 * time.Hour)
		}
		return f.webhook("platform").State == tenant.WebhookPaused
	})
	w := f.webhook("platform")
	if n := len(f.ep.deliveries()); n != len(Schedule) {
		t.Errorf("%d attempts, want %d", n, len(Schedule))
	}
	if w.Reason != tenant.WebhookReasonAttemptsRanOut || w.Cursor != start || w.ConsecutiveFailures != int64(len(Schedule)) || w.LastCode != 503 {
		t.Errorf("the paused webhook: %+v", w)
	}
	page, err := f.st.ReadEvents(f.ctx, start, []tenant.EventType{tenant.EventWebhookHealth}, 10)
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("health events %v, %v; want 1", page.Events, err)
	}
	if h := page.Events[0].Payload.(*tenant.WebhookHealthChanged); h.State != tenant.WebhookPaused || h.Reason != tenant.WebhookReasonAttemptsRanOut {
		t.Errorf("the health event %+v", h)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wakes == 0 {
		t.Error("the feed was not woken after the health event")
	}
}

// TestDeliveryAnswers guards what the other answers do: 410 disables the
// webhook; 429 with Retry-After waits that long without counting an
// attempt; 503 with a Retry-After of 1 s waits the schedule's longer entry;
// a redirect is a failure and is not followed.
func TestDeliveryAnswers(t *testing.T) {
	cases := map[string]struct {
		code   int
		header http.Header
		check  func(t *testing.T, f *fixture, w tenant.Webhook)
	}{
		"gone": {code: http.StatusGone, check: func(t *testing.T, _ *fixture, w tenant.Webhook) {
			if w.State != tenant.WebhookDisabled || w.Reason != tenant.WebhookReasonGone || w.LastCode != 410 {
				t.Errorf("after 410: %+v", w)
			}
		}},
		"throttled": {code: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"120"}}, check: func(t *testing.T, f *fixture, w tenant.Webhook) {
			if w.State != tenant.WebhookActive || w.Attempt != 0 || w.ConsecutiveFailures != 1 || !w.NextAttempt.Equal(f.clock.Now().Add(2*time.Minute)) {
				t.Errorf("after 429: %+v", w)
			}
		}},
		"unavailable, back in a second": {code: http.StatusServiceUnavailable, header: http.Header{"Retry-After": {"1"}}, check: func(t *testing.T, f *fixture, w tenant.Webhook) {
			if w.Attempt != 1 || !w.NextAttempt.Equal(f.clock.Now().Add(Schedule[1])) {
				t.Errorf("after 503 with Retry-After 1: %+v; want the schedule's wait of %v, not shorter", w, Schedule[1])
			}
		}},
		"redirect": {code: http.StatusFound, header: http.Header{"Location": {"https://127.0.0.1:1/elsewhere"}}, check: func(t *testing.T, f *fixture, w tenant.Webhook) {
			if w.Attempt != 1 || w.LastCode != 302 || w.LastPhrase != phraseRedirect || len(f.ep.deliveries()) != 1 {
				t.Errorf("after a redirect: %+v, %d requests", w, len(f.ep.deliveries()))
			}
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.addWebhook("platform")
			f.space(1)
			f.ep.answer = func(int, delivery) (int, http.Header) { return c.code, c.header }
			s := f.start(f.config())
			f.waitFor(s, "the answer recorded", func() bool { return f.webhook("platform").LastCode == c.code })
			c.check(t, f, f.webhook("platform"))
		})
	}
}

// TestDeliveryOnlyWhereAllowed guards where a delivery may go: an address
// webhook.destinations does not list, a name that resolves to an address
// its line does not admit, and a plain http URL while
// webhook.allow-plain-http is false are each refused before any request
// reaches the endpoint, recorded as a counted failure with its phrase.
func TestDeliveryOnlyWhereAllowed(t *testing.T) {
	for name, c := range map[string]struct {
		allow  string
		url    func(f *fixture) string
		phrase string
	}{
		"not listed":   {allow: "192.0.2.1", phrase: phraseNotAllowed},
		"name moved":   {allow: "hooks.test", url: func(f *fixture) string { return "https://hooks.test:" + strconv.Itoa(f.ep.port()) + "/" }, phrase: phraseNotAllowed},
		"plain http":   {allow: "127.0.0.0/8", url: func(f *fixture) string { return "http://127.0.0.1:" + strconv.Itoa(f.ep.port()) + "/" }, phrase: phrasePlainHTTP},
		"wrong port":   {allow: "127.0.0.1 ports=1", phrase: phraseNotAllowed},
		"metadata via": {allow: "hooks.test link-local private-address", url: func(f *fixture) string { return "https://hooks.test:" + strconv.Itoa(f.ep.port()) + "/" }, phrase: phraseNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.addWebhook("platform")
			if c.url != nil {
				if _, err := f.st.SetWebhook(f.ctx, tenant.WebhookChange{Name: "platform", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
					URL: c.url(f), Now: f.clock.Now()}, f.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
			f.allow(c.allow)
			f.space(1)
			cfg := f.config()
			// hooks.test answers the loopback address, or with both flags
			// the cloud metadata address, never a destination.
			answer := "127.0.0.1"
			if name == "metadata via" {
				answer = "169.254.169.254"
			}
			cfg.seams.lookup = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(answer)}, nil
			}
			s := f.start(cfg)
			f.waitFor(s, "the refusal recorded", func() bool { return f.webhook("platform").LastPhrase != "" })
			w := f.webhook("platform")
			if w.LastPhrase != c.phrase || w.Attempt != 1 || w.LastCode != 0 || len(f.ep.deliveries()) != 0 {
				t.Errorf("%+v with %d requests; want %q and none", w, len(f.ep.deliveries()), c.phrase)
			}
		})
	}
}

// TestDeliveryResumesAfterARestart guards that a delivery's state is in
// the database, not in the server's memory: a supervisor stopped after a
// failed attempt leaves its attempt and its next attempt written, and a new
// one waits for that time, then delivers the same event with the same id.
func TestDeliveryResumesAfterARestart(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("platform")
	cursors := f.space(1)
	f.ep.answer = func(n int, _ delivery) (int, http.Header) {
		if n == 1 {
			return http.StatusInternalServerError, nil
		}
		return http.StatusOK, nil
	}
	first := f.start(f.config())
	f.waitFor(first, "the failed attempt", func() bool { return f.webhook("platform").LastCode == 500 })
	if err := first.Stop(f.ctx); err != nil {
		t.Fatal(err)
	}
	second := f.start(f.config())
	time.Sleep(100 * time.Millisecond)
	if n := len(f.ep.deliveries()); n != 1 {
		t.Fatalf("%d requests before the next attempt was due, want 1", n)
	}
	f.clock.add(time.Minute)
	f.waitFor(second, "the delivery after the restart", func() bool { return f.webhook("platform").Cursor == cursors[0] })
	got := f.ep.deliveries()
	if len(got) != 2 || got[0].id != got[1].id {
		t.Errorf("%d requests, ids %v; want the event twice with one id", len(got), got)
	}
}

// TestTestDelivery guards a test delivery: signed under the webhook's
// secret, of type nopacs.webhook_test, answered with the endpoint's status,
// and recording nothing on the webhook.
func TestTestDelivery(t *testing.T) {
	f := newFixture(t)
	sec := f.addWebhook("platform")
	s := f.start(f.config())
	res, err := s.Test(f.ctx, "lab", "platform")
	if err != nil {
		t.Fatal(err)
	}
	got := f.ep.deliveries()
	if !res.Delivered || res.Code != http.StatusNoContent || len(got) != 1 || got[0].id != res.ID {
		t.Fatalf("test %+v, deliveries %d", res, len(got))
	}
	ts, _ := strconv.ParseInt(got[0].timestamp, 10, 64)
	if got[0].signature != secret.SignWebhook([]secret.WebhookSecret{sec}, res.ID, ts, got[0].body) || !strings.Contains(string(got[0].body), `"nopacs.webhook_test"`) {
		t.Errorf("the test request: %q %s", got[0].signature, got[0].body)
	}
	if w := f.webhook("platform"); !w.LastAttempt.IsZero() || w.LastCode != 0 {
		t.Errorf("a test recorded on the webhook: %+v", w)
	}
	if _, err := s.Test(f.ctx, "lab", "missing"); err == nil {
		t.Error("a test of a webhook not there succeeded")
	}
}

// TestTestCandidateDelivery guards the test delivery to a webhook that is
// not saved (an add or a change asked with validate_only): sent to the URL
// given, signed (with a secret made for it alone when fresh, with the
// stored webhook's own otherwise), answered with the endpoint's status,
// 500 answered as not delivered rather than an error, and storing nothing.
func TestTestCandidateDelivery(t *testing.T) {
	f := newFixture(t)
	sec := f.addWebhook("platform")
	s := f.start(f.config())
	f.ep.answer = func(_ int, d delivery) (int, http.Header) {
		if strings.HasSuffix(d.uri, "/broken") {
			return http.StatusInternalServerError, nil
		}
		return http.StatusNoContent, nil
	}
	res, err := s.TestCandidate(f.ctx, "lab", tenant.Webhook{Name: "new", URL: f.ep.srv.URL + "/hooks/new"}, true)
	if err != nil {
		t.Fatal(err)
	}
	got := f.ep.deliveries()
	if !res.Delivered || res.Code != http.StatusNoContent || len(got) != 1 || got[0].uri != "/hooks/new" || got[0].signature == "" ||
		!strings.Contains(string(got[0].body), `"nopacs.webhook_test"`) {
		t.Fatalf("test %+v, deliveries %+v", res, got)
	}
	if _, err := f.st.Webhook(f.ctx, "new"); err == nil {
		t.Error("the candidate was stored")
	}
	res, err = s.TestCandidate(f.ctx, "lab", tenant.Webhook{Name: "new", URL: f.ep.srv.URL + "/broken"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered || res.Code != http.StatusInternalServerError {
		t.Errorf("a 500 answered %+v", res)
	}
	// A change of the stored webhook's URL, signed with its own secret.
	res, err = s.TestCandidate(f.ctx, "lab", tenant.Webhook{Name: "platform", URL: f.ep.srv.URL + "/hooks/moved"}, false)
	if err != nil {
		t.Fatal(err)
	}
	got = f.ep.deliveries()
	last := got[len(got)-1]
	ts, _ := strconv.ParseInt(last.timestamp, 10, 64)
	if !res.Delivered || last.uri != "/hooks/moved" || last.signature != secret.SignWebhook([]secret.WebhookSecret{sec}, res.ID, ts, last.body) {
		t.Errorf("the change's test: %+v, %+v", res, last)
	}
	if w := f.webhook("platform"); w.URL == f.ep.srv.URL+"/hooks/moved" || !w.LastAttempt.IsZero() {
		t.Errorf("a test changed the webhook: %+v", w)
	}
}

// TestTestCandidateSignatureAgainstTheRealSecret guards what an endpoint that
// verifies signatures sees: the test of a change to a stored webhook verifies
// with that webhook's real secret (the receiver accepts it), while the test of
// an add, signed with a secret made for it alone, does not (the receiver
// refuses it, which the add's screen says).
func TestTestCandidateSignatureAgainstTheRealSecret(t *testing.T) {
	f := newFixture(t)
	real := f.addWebhook("platform")
	s := f.start(f.config())
	f.ep.answer = func(int, delivery) (int, http.Header) { return http.StatusNoContent, nil }
	verifies := func(res TestResult, d delivery) bool {
		ts, _ := strconv.ParseInt(d.timestamp, 10, 64)
		return d.signature == secret.SignWebhook([]secret.WebhookSecret{real}, res.ID, ts, d.body)
	}
	change, err := s.TestCandidate(f.ctx, "lab", tenant.Webhook{Name: "platform", URL: f.ep.srv.URL + "/hooks/moved"}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := f.ep.deliveries()
	if len(got) != 1 || !verifies(change, got[0]) {
		t.Errorf("the change's test does not verify with the webhook's real secret: %+v, %+v", change, got)
	}
	add, err := s.TestCandidate(f.ctx, "lab", tenant.Webhook{Name: "platform", URL: f.ep.srv.URL + "/hooks/new"}, true)
	if err != nil {
		t.Fatal(err)
	}
	got = f.ep.deliveries()
	if len(got) != 2 || verifies(add, got[1]) {
		t.Errorf("the add's test verifies with a real secret, or was not delivered: %+v, %+v", add, got)
	}
}
