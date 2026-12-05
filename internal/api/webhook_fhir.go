// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// webhookFormatOf returns a request's format in the port's terms; unspecified
// is event JSON (webhook.proto, Webhook.format).
func webhookFormatOf(field string, f v1.WebhookFormat) (tenant.WebhookFormat, error) {
	switch f {
	case v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED:
		return tenant.DefaultWebhookFormat, nil
	case v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON:
		return tenant.WebhookFormatEventJSON, nil
	case v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY:
		return tenant.WebhookFormatFHIRImagingStudy, nil
	}
	return "", invalid(field, "is WEBHOOK_FORMAT_EVENT_JSON or WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY")
}

// webhookModeOf returns a request's mode in the port's terms; unspecified is
// a notification (webhook.proto, Webhook.mode).
func webhookModeOf(field string, m v1.WebhookMode) (tenant.WebhookMode, error) {
	switch m {
	case v1.WebhookMode_WEBHOOK_MODE_UNSPECIFIED:
		return tenant.DefaultWebhookMode, nil
	case v1.WebhookMode_WEBHOOK_MODE_NOTIFY:
		return tenant.WebhookModeNotify, nil
	case v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER:
		return tenant.WebhookModeFHIRServer, nil
	}
	return "", invalid(field, "is WEBHOOK_MODE_NOTIFY or WEBHOOK_MODE_FHIR_SERVER")
}

// sealWebhookCredential checks a FHIR server's credential as a sender's is
// checked (visible ASCII, at most 4096 bytes) and seals it for the
// webhook's row (place.WebhookCredentialContext); empty seals nothing. The
// installation's webhooks hold none: their feed names no study, so they
// are never sent to a FHIR server.
func (c *core) sealWebhookCredential(d access.Decision, field, name, credential string) ([]byte, error) {
	if credential == "" {
		return nil, nil
	}
	if err := senderCredential(field, credential); err != nil {
		return nil, err
	}
	ref, ok := d.Tenant()
	if !ok || ref.ID == "" {
		return nil, invalid(field, "is held by a tenant's webhook sent to a FHIR server, never by the installation's")
	}
	return place.SealWebhookCredential(c.keys, ref.ID, name, credential)
}

// installationWebhookFormat refuses, for the installation's webhooks, a
// format or mode other than a notification of event JSON, and the mark
// allow_identified: the installation's feed names no study to write as a
// study.
func installationWebhookFormat(tenantName string, f tenant.WebhookFormat, m tenant.WebhookMode, marked bool) error {
	if tenantName != "" || (f.OrDefault() == tenant.WebhookFormatEventJSON && m.OrDefault() == tenant.WebhookModeNotify && !marked) {
		return nil
	}
	return invalid("format", "is WEBHOOK_FORMAT_EVENT_JSON, sent as WEBHOOK_MODE_NOTIFY and not allow_identified, for the installation's webhooks: "+
		"the installation's feed names no study")
}

// The refusals of a change of a webhook's mark by a caller who may not
// make it (mayMark).
const (
	messageWebhookMarkNotAdmin = "webhook.allow_identified: only an admin on the installation, or the local operator, sets or clears it, " +
		"as a sender's allow_identified; what may leave the archive identified is the installation's to decide, not a tenant's"
	messageWebhookRedirectNotAdmin = "the webhook is marked allow_identified: only an admin on the installation, or the local operator, " +
		"changes its URL, as only they set the mark"
)

// webhookMarkGuard returns the guard of a change that sets, clears or
// redirects a webhook's allow_identified, or refuses it: a mark lets the
// values a sender gave leave in a FHIR body, so it is the installation's
// admin's alone, as a sender's (mayMark, markGuard), and never on the
// installation's own webhooks.
func (c *core) webhookMarkGuard(d access.Decision, tenantName, message string) (tenant.Guard, error) {
	if tenantName == "" {
		return nil, installationWebhookFormat("", "", "", true)
	}
	if err := mayMark(d, message); err != nil {
		return nil, err
	}
	return c.markGuard(d), nil
}

// webhookMarkRefused answers a refusal of webhookMarkGuard: a caller who
// may not mark is recorded in the installation's log, as for a sender
// (markRefused); any other refusal as the request's own.
func (c *core) webhookMarkRefused(d access.Decision, st tenant.Store, tenantName string, err error) error {
	if fault.KindOf(err) == fault.Denied {
		return c.markRefused(d, tenantName, err)
	}
	return c.failIn(d, st, err)
}

// webhookFormatWord and webhookModeWord return a format and a mode as the
// contract names them.
func webhookFormatWord(f tenant.WebhookFormat) v1.WebhookFormat {
	return v1.WebhookFormat(word("WEBHOOK_FORMAT_", string(f.OrDefault()), v1.WebhookFormat_value))
}

// webhookModeWord returns a mode as the contract names it.
func webhookModeWord(m tenant.WebhookMode) v1.WebhookMode {
	return v1.WebhookMode(word("WEBHOOK_MODE_", strings.ToLower(string(m.OrDefault())), v1.WebhookMode_value))
}
