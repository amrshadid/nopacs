package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the forms that make and change a webhook
// (WebhookService.CreateWebhook, UpdateWebhook): its URL, event types, body
// (event JSON, or a FHIR ImagingStudy posted or put on a FHIR server) and the
// allow-identified mark; a change names only the fields changed in the mask.
// A FHIR server's bearer token is the command line's alone (webhook update
// --credential-file): a secret is never typed into a screen.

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
const identHint = "yes lets a FHIR body carry the values of sessions archived as received (their UIDs, date, descriptions); audited"

// webhookBodies are the bodies the form offers: the event's JSON, an HL7
// FHIR 4.0.1 ImagingStudy of the completed session posted as a notification,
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
		text += "; allow identified: values of sessions archived as received leave"
	}
	return text
}

// newCreateWebhook asks for a webhook's name, URL, event types and body,
// and shows its secret once. The installation's webhooks deliver event JSON
// only; the mark that lets a FHIR body carry what was archived as received
// is offered only to who may set it.
func newCreateWebhook(c *ctx, tenant string) screen {
	inst := isInstallationHooks(tenant)
	intro := []string{
		"A webhook delivers each event of the tenant committed from now on to a platform's URL, one signed HTTP POST at a time, in order; a failed delivery is tried again for about three days.",
		"The URL is https (http only where the installation allows it) and its host must be in webhook.destinations. Do not put a secret in it: a reader of the tenant sees it. The signing secret is shown once, next.",
		"A FHIR body is an ImagingStudy of each completed session (mark session-settled, session-completed or none); on a FHIR server the URL is the server's base. Its bearer token is given on the command line only (nopacs webhook update --credential-file), never typed into a screen.",
	}
	if inst {
		intro = []string{
			"An installation's webhook delivers each event of the installation's feed from now on (keys, grants, tenants and every change of configuration) to a platform's URL, as event JSON, one signed HTTP POST at a time, in order.",
			intro[1],
		}
	}
	fields := []formField{
		{label: lblHookName, hint: "1 to 63 lowercase letters, digits and hyphens, such as platform"},
		{label: lblHookURL, hint: "such as https://platform.lab.example/nopacs"},
		multiOf(lblHookTypes, "space marks the types to deliver; none marked delivers every type", hookEventWords(tenant), nil, nil),
	}
	if !inst {
		fields = append(fields, formField{label: lblHookBody, choices: webhookBodyWords()})
		if mayMarkHook(c, tenant) {
			fields = append(fields, formField{label: lblHookIdent, choices: hookIdentWords, hint: identHint})
		}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "New webhook in " + hooksOf(tenant),
		intro:   intro,
		fields:  fields,
		verb:    "make it",
		refusal: true,
		cmd:     "nopacs webhook create " + clean(tenant) + " NAME URL --type TYPE",
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs webhook create " + clean(tenant) + " NAME URL --type TYPE" + hookBodyOf(f).flags + identFlag(f)
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name, url := f.valueOf(lblHookName), f.valueOf(lblHookURL)
		if name == "" || url == "" {
			return nil, fault.New(fault.Invalid, "a webhook needs a name and a URL")
		}
		types, err := eventTypes(f.valueOf(lblHookTypes))
		if err != nil {
			return nil, err
		}
		body, ident := hookBodyOf(f), f.valueOf(lblHookIdent) == hookIdentWords[1]
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook create", func(ctx context.Context) (*v1.CreateWebhookResponse, error) {
				return cl.Webhooks.CreateWebhook(ctx, &v1.CreateWebhookRequest{Tenant: hookTenant(tenant), Name: name, Url: url, EventTypes: types,
					Format: body.format, Mode: body.mode, AllowIdentified: ident})
			})
			if err != nil {
				return failMsg{err}
			}
			return webhookSecretMsg{webhook: res.GetWebhook(), secret: newSecret(res.GetSecret())}
		}), nil
	}
	f.result = secretShown("New webhook secret")
	return f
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

// hookEventWords are the event types a webhook may deliver: the four of the
// installation's own feed for its webhooks, every type for a tenant's.
func hookEventWords(tenant string) []string {
	if !isInstallationHooks(tenant) {
		return allEventWords()
	}
	out := make([]string, len(instFeedTypes))
	for i, t := range instFeedTypes {
		out[i] = eventWord(t)
	}
	return out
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

// newEditWebhook is the form that changes a webhook: each field starts at
// what it holds, and only the fields changed are sent.
func newEditWebhook(c *ctx, tenant string, w *v1.Webhook) formScreen {
	words := make([]string, len(w.GetEventTypes()))
	for i, t := range w.GetEventTypes() {
		words[i] = eventWord(t)
	}
	urlField := filled(lblHookURL, "https, its host in webhook.destinations; no secret in it", w.GetUrl())
	if w.GetAllowIdentified() && !mayMarkHook(c, tenant) {
		// Where a webhook marked allow identified sends is chosen only by
		// who may set the mark, as the server asks.
		urlField = formField{label: lblHookURL, empty: true, hint: "read only: " + w.GetUrl() + " (marked allow identified: only an admin on the installation whose key is not masked changes where it sends)"}
	}
	fields := []formField{
		urlField,
		multiOf(lblHookTypes, "space marks the types to deliver; none marked delivers every type", hookEventWords(tenant), nil, words),
	}
	intro := []string{"Change what you need; only the fields you change are sent, and the webhook keeps its place in the feed. A new URL is checked against the installation's settings as at creation."}
	if !isInstallationHooks(tenant) {
		fields = append(fields, formField{label: lblHookBody, choices: webhookBodyWords(), sel: hookBodyIndex(w),
			hint: "a mode other than the FHIR server removes the bearer token held"})
		if mayMarkHook(c, tenant) {
			sel := 0
			if w.GetAllowIdentified() {
				sel = 1
			}
			fields = append(fields, formField{label: lblHookIdent, choices: hookIdentWords, sel: sel, hint: identHint})
		} else if w.GetAllowIdentified() {
			fields = append(fields, formField{label: lblHookIdent, empty: true,
				hint: "read only: yes; only an admin on the installation whose key is not masked sets or clears it"})
		}
		intro = append(intro, "A FHIR server's bearer token is set on the command line only (nopacs webhook update "+clean(tenant)+" "+clean(w.GetName())+
			" --credential-file FILE), never typed here.")
	}
	name := w.GetName()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change webhook " + clean(name),
		intro:   intro,
		fields:  fields,
		verb:    "save",
		refusal: true,
		cmd:     "nopacs webhook update " + clean(tenant) + " " + clean(name) + " [--url URL] [--type TYPE]... [--format F] [--fhir-server]",
		topic:   topicWebhooks,
	}
	start := f
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next, paths, err := webhookChanges(f, start, w)
		if err != nil {
			return nil, err
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook update", func(ctx context.Context) (*v1.UpdateWebhookResponse, error) {
				return cl.Webhooks.UpdateWebhook(ctx, &v1.UpdateWebhookRequest{Tenant: hookTenant(tenant), Webhook: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}})
			})
			return answer(res, err, func(r *v1.UpdateWebhookResponse) tea.Msg {
				return actionDoneMsg{note: "webhook " + clean(name) + " changed: " + strings.Join(paths, ", ") + "; it delivers " + webhookBodyText(r.GetWebhook()), seek: name}
			})
		}), nil
	}
	return f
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
