// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageNoWebhook answers a webhook name the tenant (or, when tenant is
// empty, the installation) does not have.
func messageNoWebhook(tenant string) string {
	if tenant == "" {
		return "the installation has no webhook with this name"
	}
	return "the tenant has no webhook with this name"
}

// webhookAddError words a Conflict from adding a webhook for the
// installation when tenant is empty: the store speaks only of a tenant.
func webhookAddError(err error, tenant, name string) error {
	if tenant == "" && fault.KindOf(err) == fault.Conflict {
		return fault.Wrap(fault.Conflict, err, "the installation has a webhook named "+name)
	}
	return err
}

// defaultWebhookOverlap is how long the secret before a rotation keeps
// signing when the request names no overlap (webhook.proto,
// RotateWebhookSecretRequest.overlap).
const defaultWebhookOverlap = 24 * time.Hour

// webhookMask is what UpdateWebhook's update_mask may name (webhook.proto,
// UpdateWebhookRequest.update_mask).
var webhookMask = maskRules{
	fields: []string{string(tenant.WebhookFieldURL), string(tenant.WebhookFieldEventTypes), string(tenant.WebhookFieldFormat),
		string(tenant.WebhookFieldMode), string(tenant.WebhookFieldCredential), string(tenant.WebhookFieldAllowIdentified)},
	refused: map[string]string{
		"credential_set":       "is answered by the server: set or clear the credential to change it",
		"name":                 "is the webhook's name, which does not change",
		"state":                "is answered by the server: pause and resume change it",
		"reason":               "is answered by the server and cannot be set",
		"history":              "is answered by the server and cannot be set",
		"cursor":               "is answered by the server: skip and resume move it",
		"attempt":              "is answered by the server and cannot be set",
		"next_attempt_time":    "is answered by the server and cannot be set",
		"last_attempt_time":    "is answered by the server and cannot be set",
		"last_code":            "is answered by the server and cannot be set",
		"last_phrase":          "is answered by the server and cannot be set",
		"consecutive_failures": "is answered by the server and cannot be set",
		"secret_versions":      "is answered by the server: rotate the secret to change it",
		"create_time":          "is answered by the server and cannot be set",
		"update_time":          "is answered by the server and cannot be set",
	},
}

// WebhookTestResult is what a test delivery was answered, in the API's
// terms (webhook.proto, TestWebhookResponse).
type WebhookTestResult struct {
	// ID is the test delivery's webhook-id.
	ID string
	// Code is the HTTP status answered; 0 for none.
	Code int
	// Phrase is the outcome's fixed phrase.
	Phrase string
	// Delivered says the endpoint answered 2xx.
	Delivered bool
	// Unreachable says no connection was made to the endpoint: it did not
	// resolve, refused the connection or did not answer in time.
	Unreachable bool
	// Refused says the installation's rules do not allow the delivery:
	// the host resolves to no address webhook.destinations allows, plain http
	// is not allowed, or the URL is not one a webhook may have. Nothing was
	// sent.
	Refused bool
	// Unreadable says the server could not read webhook.destinations, so
	// nothing was sent: a fault of the server, which TestWebhook answers as
	// unavailable.
	Unreadable bool
	// Duration is how long the delivery took.
	Duration time.Duration
}

// WebhookDeliveries is the part of the server that delivers webhooks: told
// of every change of a tenant's webhooks, and making a test delivery.
type WebhookDeliveries interface {
	// WebhooksChanged makes the tenant's webhooks read again at once. It
	// never blocks.
	WebhooksChanged(tenantName string)
	// TestWebhook makes one test delivery to the tenant's webhook named
	// name and answers what it was answered; an endpoint that fails is a
	// result, an error a failure of the server's own.
	TestWebhook(ctx context.Context, tenantName, name string) (WebhookTestResult, error)
	// TestCandidate makes the same delivery to a webhook not saved (an add
	// or a change asked with validate_only), w as it would be stored; with
	// fresh it is signed with a secret made for it alone, otherwise with
	// the secrets the stored webhook of w's name holds.
	TestCandidate(ctx context.Context, tenantName string, w tenant.Webhook, fresh bool) (WebhookTestResult, error)
}

// noWebhooks is the WebhookDeliveries of a server that delivers no
// webhooks yet: a change is stored and delivered once it does, and a test
// is answered unavailable.
type noWebhooks struct{}

// WebhooksChanged does nothing.
func (noWebhooks) WebhooksChanged(string) {}

// TestWebhook answers unavailable.
func (noWebhooks) TestWebhook(context.Context, string, string) (WebhookTestResult, error) {
	return WebhookTestResult{}, fault.New(fault.Unavailable, "the server delivers no webhooks yet")
}

// TestCandidate answers unavailable.
func (n noWebhooks) TestCandidate(ctx context.Context, tenantName string, w tenant.Webhook, _ bool) (WebhookTestResult, error) {
	return n.TestWebhook(ctx, tenantName, w.Name)
}

// wakeFeed wakes the watches of a tenant after a change that wrote an event
// of it (a webhook's health), when the feeds can be woken; a watch reads it
// at its next tick otherwise.
func (c *core) wakeFeed(name string) {
	if w, ok := c.feeds.(interface{ Wake(name string) }); ok {
		w.Wake(name)
	}
}

// webhookObject returns a webhook's name as an audit entry's object, or
// invalidValue for one that does not follow the rule of a name.
func webhookObject(name string) string {
	if master.ValidateTenantName(name) != nil {
		return invalidValue
	}
	return name
}

// webhookName returns an Invalid error naming field unless name follows
// the rule of a webhook's name.
func webhookName(field, name string) error {
	if name == "" {
		return invalid(field, "is required")
	}
	return fieldOf(field, tenant.ValidateName("webhook", name))
}

// lookupWebhook reads a webhook, answering one the tenant does not have as
// NotFound with the contract's message.
func lookupWebhook(ctx context.Context, p tenant.Webhooks, tenantName, name string) (tenant.Webhook, error) {
	w, err := p.Webhook(ctx, name)
	if fault.KindOf(err) == fault.NotFound {
		return w, fault.Wrap(fault.NotFound, err, messageNoWebhook(tenantName))
	}
	return w, err
}

// webhookTypes returns a request's event types in the port's terms: at most
// 16, none unspecified, none twice.
func webhookTypes(field string, list []v1.EventType) ([]tenant.EventType, error) {
	types, err := eventTypesOf(list)
	if err != nil {
		return nil, fieldOf(field, fault.New(fault.Invalid, "names at most 16 event types, none of them unspecified"))
	}
	return types, fieldOf(field, tenant.ValidateWebhookEventTypes(types))
}

// allowWebhook refuses, as a precondition naming field, a webhook URL whose
// host and port the installation's webhook.destinations does not list, and
// one that is plain http while webhook.allow-plain-http is false; a URL a
// webhook may not have is Invalid. The host is not resolved: the delivery
// checks the address again at each connection.
func (c *core) allowWebhook(ctx context.Context, field, raw string) error {
	ep, err := tenant.ParseWebhookURL(raw)
	if err != nil {
		return fieldOf(field, err)
	}
	if ep.Plain {
		allowed, err := c.values().WebhookAllowPlainHTTP(ctx)
		if err != nil {
			return err
		}
		if !allowed {
			return precondition(field + ": the installation does not allow plain http (" + settings.WebhookAllowPlainHTTP + " is false)")
		}
	}
	dests, err := c.values().WebhookDestinations(ctx)
	if err != nil {
		return err
	}
	switch err := dests.Allowed(ep.Host, netip.Addr{}, ep.Port); {
	case err == nil:
		return nil
	case errors.Is(err, settings.ErrDestinationPort):
		return precondition(field + ": the port is not among those the installation's " + settings.WebhookDestinations + " allows for this host")
	}
	return precondition(field + ": the installation's " + settings.WebhookDestinations + " does not list this host")
}

// webhookFor returns w as the contract writes it for the caller of d, its
// URL whole or as its origin only (peerURLFor).
func webhookFor(d access.Decision, w tenant.Webhook) *v1.Webhook {
	m := webhookMessage(w)
	m.Url, m.UrlWithheld = peerURLFor(d, w.URL)
	return m
}

// webhookMessage returns w as the contract writes it, without a secret and
// with its whole URL; webhookFor is what a caller is answered.
func webhookMessage(w tenant.Webhook) *v1.Webhook {
	m := &v1.Webhook{Name: w.Name, Url: w.URL, History: w.History, Cursor: w.Cursor,
		State:  v1.WebhookState(word("WEBHOOK_STATE_", string(w.State), v1.WebhookState_value)),
		Reason: v1.WebhookReason(word("WEBHOOK_REASON_", string(w.Reason), v1.WebhookReason_value)),
		//nolint:gosec // G115: an attempt counts up to the schedule's ten.
		Attempt: int32(w.Attempt), NextAttemptTime: timestamp(w.NextAttempt), LastAttemptTime: timestamp(w.LastAttempt),
		LastCode: int32(w.LastCode), LastPhrase: w.LastPhrase, ConsecutiveFailures: w.ConsecutiveFailures, //nolint:gosec // G115: an HTTP status is below 1000.
		CreateTime: timestamp(w.Created), UpdateTime: timestamp(w.Updated), Etag: tenant.ETag(w.Updated),
		Format: webhookFormatWord(w.Format), Mode: webhookModeWord(w.Mode), CredentialSet: len(w.SealedCredential) > 0,
		AllowIdentified: w.AllowIdentified}
	for _, t := range w.EventTypes {
		m.EventTypes = append(m.EventTypes, v1.EventType(word("EVENT_TYPE_", string(t), v1.EventType_value)))
	}
	for _, s := range w.Secrets {
		//nolint:gosec // G115: a secret's version is below tenant.MaxWebhookSecretVersion, 2^30.
		m.SecretVersions = append(m.SecretVersions, &v1.WebhookSecretVersion{Version: int32(s.Version), NotAfterTime: timestamp(s.NotAfter)})
	}
	return m
}

// webhookTypesDetail writes event types as an audit detail.
func webhookTypesDetail(list []v1.EventType) string {
	s := make([]string, 0, len(list))
	for _, t := range list {
		s = append(s, strings.ToLower(strings.TrimPrefix(t.String(), "EVENT_TYPE_")))
	}
	return clip(strings.Join(s, ","), 512)
}
