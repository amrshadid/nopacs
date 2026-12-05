// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"encoding/json"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestType is the type of a test delivery's body, "nopacs.webhook_test":
// not an event of the feed, so no platform mistakes it for one.
const TestType = "webhook_test"

// TestResult is what a test delivery was answered.
type TestResult struct {
	// ID is the delivery's webhook-id, made for the test alone.
	ID string
	// Code is the HTTP status answered; 0 for no answer.
	Code int
	// Phrase is the outcome's fixed phrase.
	Phrase string
	// Delivered says the endpoint answered 2xx.
	Delivered bool
	// Unreachable says no connection was made (result.unreachable).
	Unreachable bool
	// Refused says the installation's rules did not allow the delivery
	// (result.refused): nothing was sent.
	Refused bool
	// Unreadable says the server could not read webhook.destinations, so
	// nothing was sent (result.unreadable): a fault of the server, not of the
	// webhook.
	Unreadable bool
	// Duration is how long the delivery took.
	Duration time.Duration
}

// Test makes one delivery to the webhook of the tenant named tenantName as
// a delivery of an event would, checked, signed and bounded alike, of the
// body {"type": "nopacs.webhook_test", "data": {"tenant", "history": "",
// "event": {"webhook": <its name>}}}. Nothing is recorded: the webhook's
// place, attempts and state stay. A webhook not there is NotFound.
func (s *Supervisor) Test(ctx context.Context, tenantName, name string) (TestResult, error) {
	st, err := s.store(tenantName)
	if err != nil {
		return TestResult{}, err
	}
	w, err := st.Webhook(ctx, name)
	if err != nil {
		return TestResult{}, err
	}
	return s.test(ctx, st, tenantName, w, nil)
}

// TestCandidate is Test for a webhook not saved (an add or a change asked
// with validate_only): w as it would be stored, its credential sealed in
// w.SealedCredential. With fresh, the delivery is signed with a secret
// made for it alone and dropped, since a webhook not yet made holds none;
// otherwise with the secrets the tenant's webhook of w's name holds now,
// as a change keeps them. Nothing is stored or recorded.
func (s *Supervisor) TestCandidate(ctx context.Context, tenantName string, w tenant.Webhook, fresh bool) (TestResult, error) {
	st, err := s.store(tenantName)
	if err != nil {
		return TestResult{}, err
	}
	var sign []secret.WebhookSecret
	if fresh {
		sec, err := secret.MakeWebhookSecret()
		if err != nil {
			return TestResult{}, err
		}
		sign = []secret.WebhookSecret{sec}
	}
	return s.test(ctx, st, tenantName, w, sign)
}

// test makes the test delivery to w, of st, signed with sign, or with the
// secrets st holds for w when sign is empty.
func (s *Supervisor) test(ctx context.Context, st Store, tenantName string, w tenant.Webhook, sign []secret.WebhookSecret) (TestResult, error) {
	id := "evt_" + randid.ID()
	event, err := json.Marshal(struct {
		Webhook string `json:"webhook"`
	}{w.Name})
	if err != nil {
		return TestResult{}, fault.Wrap(fault.Internal, err, "webhook: the test's body cannot be written")
	}
	start := s.cfg.seams.now()
	body, err := bodyOf(TestType, tenantName, "", start, event)
	if err != nil {
		return TestResult{}, fault.Wrap(fault.Internal, err, "webhook: the test's body cannot be written")
	}
	var res result
	if ep, err := tenant.ParseWebhookURL(w.URL); err != nil {
		res = result{phrase: phraseBadURL}
	} else {
		c := s.client(ep.Host, ep.Port)
		out := testRequest(w, body)
		out.signWith = sign
		res = s.attempt(ctx, st, tenantName, w, c, id, out)
		c.CloseIdleConnections()
	}
	return TestResult{ID: id, Code: res.code, Phrase: res.phrase, Delivered: res.delivered(), Unreachable: res.unreachable(), Refused: res.refused(), Unreadable: res.unreadable(),
		Duration: s.cfg.seams.now().Sub(start)}, nil
}
