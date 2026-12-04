// SPDX-License-Identifier: Apache-2.0

package tenant

import "time"

// EventWebhookHealth is a webhook's state changing (WebhookHealthChanged):
// paused, expired or disabled by its delivery or by a person, or active
// again. Written by the store in the change's transaction.
const EventWebhookHealth EventType = "webhook_health"

// WebhookHealthChanged is a webhook's state changing, the contract's
// message of that name: its name, its state and reason after the change,
// and what its last attempt was answered, never its URL or a secret.
type WebhookHealthChanged struct {
	// Webhook names the webhook.
	Webhook string `json:"webhook"`
	// State is its state now.
	State WebhookState `json:"state"`
	// Reason is why it is not active; empty when it is.
	Reason WebhookReason `json:"reason"`
	// LastCode is the HTTP status of its last attempt; 0 for none.
	LastCode int `json:"last_code"`
	// ConsecutiveFailures counts its attempts in a row that failed.
	ConsecutiveFailures int64 `json:"consecutive_failures"`
}

// EventType implements EventPayload.
func (*WebhookHealthChanged) EventType() EventType { return EventWebhookHealth }

// validate implements EventPayload.
func (p *WebhookHealthChanged) validate() error {
	if err := ValidateName("webhook", p.Webhook); err != nil {
		return err
	}
	if err := ValidateWebhookState(p.State, p.Reason); err != nil {
		return err
	}
	if p.LastCode < 0 || p.LastCode > 999 || p.ConsecutiveFailures < 0 {
		return invalid("a webhook's last status is 0 to 999 and its failures are not negative")
	}
	return nil
}

// WebhookHealthEvent returns the event of w's state as it is, at now.
func WebhookHealthEvent(w Webhook, now time.Time) (EventRecord, error) {
	return NewEvent(&WebhookHealthChanged{Webhook: w.Name, State: w.State, Reason: w.Reason, LastCode: w.LastCode,
		ConsecutiveFailures: w.ConsecutiveFailures}, now)
}
