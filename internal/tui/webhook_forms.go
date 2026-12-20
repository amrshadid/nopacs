// SPDX-License-Identifier: Apache-2.0

package tui

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is what the flows that make and change a webhook share (the
// flows are in webhook_flow.go): the labels and words of the fields, the body
// a webhook delivers (event JSON, or a FHIR ImagingStudy posted or put on a
// FHIR server) and the allow-identified mark; a change names only the fields
// changed in the mask. A FHIR server's bearer token is the command line's
// alone (webhook update --credential-file): a secret is never typed into a
// screen.

// The labels of the webhook forms' fields, read back by label because a
// field is offered or not by the scope and the caller.
const (
	lblHookName  = "Name"
	lblHookURL   = "URL"
	lblHookTypes = "Event types"
	lblHookBody  = "Body"
	lblHookIdent = "Allow identified"
)

// hookIdentWords are the words of the allow-identified choice.
var hookIdentWords = []string{"no", "yes"}

// identHint says what the allow-identified mark lets through.
const identHint = "yes lets a FHIR body carry the values of studies archived as received (their UIDs, date, descriptions); audited"

// bodyHint says what each body is: the event as JSON, or a FHIR ImagingStudy
// of each completed study (set which events count under the event types).
const bodyHint = "event JSON as it is, or a FHIR ImagingStudy of each completed study (on a FHIR server the URL is its base)"

// webhookBodies are the bodies the form offers: the event's JSON, an HL7
// FHIR 4.0.1 ImagingStudy of the completed study posted as a notification,
// or put on a FHIR server whose base the URL is. A FHIR server's bearer
// token is given on the command line (webhook update --credential-file),
// never typed into a screen.
var webhookBodies = []struct {
	words, flags string
	format       v1.WebhookFormat
	mode         v1.WebhookMode
}{
	{"event JSON", "", v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON, v1.WebhookMode_WEBHOOK_MODE_NOTIFY},
	{"FHIR ImagingStudy, posted", " --format fhir-imagingstudy", v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY, v1.WebhookMode_WEBHOOK_MODE_NOTIFY},
	{"FHIR ImagingStudy, on a FHIR server", " --format fhir-imagingstudy --fhir-server", v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY,
		v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER},
}

// webhookBodyWords are the bodies' words, in order.
func webhookBodyWords() []string {
	out := make([]string, len(webhookBodies))
	for i, b := range webhookBodies {
		out[i] = b.words
	}
	return out
}

// webhookBodyText is a webhook's body in the words the form offers.
func webhookBodyText(w *v1.Webhook) string {
	text := "event JSON"
	for _, b := range webhookBodies {
		if b.format == w.GetFormat() && b.mode == w.GetMode() {
			text = b.words
			if w.GetCredentialSet() {
				text += ", with a bearer token"
			}
		}
	}
	if w.GetAllowIdentified() {
		text += "; allow identified: values of studies archived as received leave"
	}
	return text
}

// mayMarkHook says whether the caller may set or clear a tenant's webhook's
// allow-identified mark: an admin on the installation who is not a masked
// key, as the server asks; never on the installation's own webhooks.
func mayMarkHook(c *ctx, tenant string) bool {
	return !isInstallationHooks(tenant) && mayMark(c)
}

// hookBodyOf is the body a webhook form's Body field chose; event JSON where
// the form has none (the installation's webhooks).
func hookBodyOf(f formScreen) struct {
	words, flags string
	format       v1.WebhookFormat
	mode         v1.WebhookMode
} {
	if i := f.index(lblHookBody); i >= 0 {
		return webhookBodies[f.fields[i].sel]
	}
	return webhookBodies[0]
}

// identFlag is the flag the command line takes for the mark the form chose.
func identFlag(f formScreen) string {
	if f.valueOf(lblHookIdent) == hookIdentWords[1] {
		return " --allow-identified"
	}
	return ""
}

// hookBodyIndex is the index among webhookBodies of a webhook's body; event
// JSON for a format or mode left unspecified.
func hookBodyIndex(w *v1.Webhook) int {
	for i, b := range webhookBodies {
		if b.format == w.GetFormat() && b.mode == w.GetMode() {
			return i
		}
	}
	if w.GetFormat() == v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY {
		return 1
	}
	return 0
}

// webhookChanges compares an edit form with the form as it was filled from
// the webhook, and returns the webhook to send and the mask paths of what the
// person changed. A webhook that holds a bearer token takes a new URL only on
// the command line, with the token given again or removed, so the token is
// never sent where it was not given.
func webhookChanges(f, start formScreen, w *v1.Webhook) (*v1.Webhook, []string, error) {
	next := &v1.Webhook{Name: w.GetName()}
	var paths []string
	changed := func(label string) bool { return f.index(label) >= 0 && f.valueOf(label) != start.valueOf(label) }
	if changed(lblHookURL) {
		if w.GetCredentialSet() {
			return nil, nil, fault.New(fault.Invalid, "this webhook holds a bearer token: change its URL on the command line with --credential-file or --no-credential, so the token is never sent where it was not given")
		}
		if f.valueOf(lblHookURL) == "" {
			return nil, nil, fault.New(fault.Invalid, "a webhook needs a URL")
		}
		next.Url, paths = f.valueOf(lblHookURL), append(paths, "url")
	}
	if changed(lblHookTypes) {
		types, err := eventTypes(f.valueOf(lblHookTypes))
		if err != nil {
			return nil, nil, err
		}
		next.EventTypes, paths = types, append(paths, "event_types")
	}
	if changed(lblHookBody) {
		body := hookBodyOf(f)
		next.Format, next.Mode = body.format, body.mode
		paths = append(paths, "format", "mode")
	}
	if changed(lblHookIdent) {
		next.AllowIdentified, paths = f.valueOf(lblHookIdent) == hookIdentWords[1], append(paths, "allow_identified")
	}
	if len(paths) == 0 {
		return nil, nil, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
	}
	return next, paths, nil
}
