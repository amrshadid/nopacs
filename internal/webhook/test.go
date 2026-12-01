package webhook

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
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
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24 and later).
	id := "evt_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))[:26]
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
		res = s.attempt(ctx, st, tenantName, w, c, id, testRequest(w, body))
		c.CloseIdleConnections()
	}
	return TestResult{ID: id, Code: res.code, Phrase: res.phrase, Delivered: res.delivered(), Duration: s.cfg.seams.now().Sub(start)}, nil
}
