// SPDX-License-Identifier: Apache-2.0

package tenant

import "time"

// MaxWebhookAttemptsKept bounds a webhook's delivery log: the newest 200
// attempts are kept, and the write that adds one deletes what passes it in
// the same transaction, so an endpoint that fails for days cannot grow the
// tenant's database. 200 covers the whole retry schedule of one event
// (ten attempts) twenty times over, enough to see a pattern of failures.
const MaxWebhookAttemptsKept = 200

// WebhookAttempt is one row of a webhook's delivery log: one request made
// to its endpoint. It holds what the server measured and its own fixed
// words, never what was sent or answered: no body, no header value, no URL
// (whose query or path may carry a token).
type WebhookAttempt struct {
	// Seq numbers the attempt in the tenant, increasing; the log's order.
	Seq int64
	// Time is when the attempt was made.
	Time time.Time
	// Code is the HTTP status answered; 0 for no answer.
	Code int
	// Phrase is the server's fixed phrase of the outcome (as
	// Webhook.LastPhrase): what failed when no answer came, such as "the
	// host name did not resolve".
	Phrase string
	// Latency is how long the attempt took, from the request's start to the
	// answer read, or to the failure.
	Latency time.Duration
	// Event is the cursor of the event the attempt carried.
	Event string
}

// validateAttempt returns an Invalid error unless d's delivery-log fields
// are a row the log may keep.
func (d WebhookDelivery) validateAttempt() error {
	if !d.Attempted {
		return nil
	}
	if d.Latency < 0 {
		return invalid("an attempt's latency is not negative")
	}
	if d.Event == "" {
		return invalid("an attempt names the cursor of the event it carried")
	}
	return validateWebhookCursor("attempt's event", d.Event)
}
