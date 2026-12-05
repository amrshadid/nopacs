// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the flow that adds and changes a webhook: its URL, its event
// types (chosen by group, webhook_groups.go) and its body. The server makes
// one test delivery to the URL before anything is saved (validate_only), the
// step is shown with its status and time, and only then is the webhook saved;
// its signing secret is shown once, on the screen made to show it, and leaving
// that screen lands on the webhook, from where it is tested again and its
// delivery log read.

// webhookFlow is what the screens of one webhook's flow share: where it is
// made, the webhook changed (nil for an add), the form a change started from,
// and what the server answered when it was saved.
type webhookFlow struct {
	tenant string
	w      *v1.Webhook
	start  formScreen
	saved  *v1.Webhook
	secret secret
}

// newAddWebhookFlow opens the flow that adds a webhook to a tenant, or to the
// installation for installationWebhooks.
func newAddWebhookFlow(c *ctx, tenant string) tea.Cmd {
	wf := &webhookFlow{tenant: tenant}
	return newTrialFlow(c, wf.spec())
}

// newEditWebhookFlow reads the webhook as it is now, with its etag, then opens
// the flow that changes it: a person who opened the change from a stale row
// still changes what is there now.
func newEditWebhookFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoicesThen(c, hookTenant(tenant), "Change webhook "+clean(name), "nopacs webhook update "+clean(tenant)+" "+clean(name), choiceWant{webhooks: true}, nil,
		func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			for _, w := range set.webhookList {
				if w.GetName() == name {
					wf := &webhookFlow{tenant: tenant, w: w}
					f := openTrial(c, wf.spec())
					if tf, ok := f.(formScreen); ok {
						wf.start = tf
					}
					return f, nil
				}
			}
			return noticeScreen{base: base{c.newID()}, heading: "Change webhook " + clean(name),
				lines: []string{"The " + hooksOf(tenant) + " has no webhook with this name now: it was removed."}}, nil
		})
}

// inst says the webhook is the installation's own.
func (wf *webhookFlow) inst() bool { return isInstallationHooks(wf.tenant) }

// spec is the trial spec of the flow: an add, or the change of a webhook.
func (wf *webhookFlow) spec() trialSpec {
	s := trialSpec{
		heading: "Add a webhook to " + hooksOf(wf.tenant), noun: "webhook", topic: topicWebhooks,
		intro: wf.intro(),
		fieldsFor: func(c *ctx, _ string, prev map[string]string) []formField {
			fs := wf.fields(c)
			if prev != nil {
				return withValues(fs, prev)
			}
			return fs
		},
		cmdOf: wf.command, test: wf.test, save: wf.save, land: wf.land,
	}
	if wf.w != nil {
		s.heading, s.change, s.etag = "Change webhook "+clean(wf.w.GetName()), true, wf.w.GetEtag()
		s.reread = func(c *ctx) tea.Cmd { return newEditWebhookFlow(c, wf.tenant, wf.w.GetName()) }
		s.undo = func(ref string) string {
			return "nopacs webhook update " + clean(wf.tenant) + " " + clean(ref) + " with the values it had"
		}
		return s
	}
	s.undo = func(ref string) string { return "nopacs webhook delete " + clean(wf.tenant) + " " + clean(ref) }
	return s
}

// intro says what the webhook does, what the test makes, and, where it
// applies, that a FHIR server's bearer token is the command line's alone.
func (wf *webhookFlow) intro() []string {
	signed := "signed with a secret made for the test alone, so an endpoint that checks the signature refuses it: what the test shows is that the URL answers. The real secret signs the first real delivery."
	if wf.w != nil {
		signed = "signed with this webhook's own secret, so an endpoint that checks the signature accepts it, as it does a real delivery."
	}
	url := "The test makes one delivery to the URL, in the form of a real one (an id, a fresh timestamp and a v1 signature) but " + signed + " It carries no event of the archive. The URL is https (http only where the installation allows it) and its host must be in webhook.destinations. Do not put a secret in the URL: a reader of the tenant sees it."
	switch {
	case wf.w != nil && !wf.inst():
		return []string{url, "A FHIR server's bearer token is set on the command line only (nopacs webhook update " + clean(wf.tenant) + " " + clean(wf.w.GetName()) +
			" --credential-file FILE), never typed here."}
	case wf.w != nil:
		return []string{url}
	case wf.inst():
		return []string{"An installation's webhook delivers each event of the installation's feed from now on (keys, grants, tenants and every change of configuration) to a platform's URL, as event JSON, one signed HTTP POST at a time, in order.", url}
	}
	return []string{"A webhook delivers each event of the tenant committed from now on to a platform's URL, one signed HTTP POST at a time, in order; a failed delivery is tried again for about three days.", url,
		"A FHIR body is an ImagingStudy of each completed study (mark study-settled, study-completed or none); on a FHIR server the URL is the server's base. Its bearer token is given on the command line only (nopacs webhook update --credential-file), never typed into a screen."}
}

// fields are the form's fields for an add, or for a change filled with what
// the webhook holds.
func (wf *webhookFlow) fields(c *ctx) []formField {
	inst := wf.inst()
	if wf.w == nil {
		fs := []formField{
			{label: lblHookName, hint: "1 to 63 lowercase letters, digits and hyphens, such as platform"},
			{label: lblHookURL, hint: "such as https://platform.lab.example/nopacs"},
			eventsField(lblHookTypes, inst, nil),
		}
		if !inst {
			fs = append(fs, formField{label: lblHookBody, choices: webhookBodyWords()})
			if mayMarkHook(c, wf.tenant) {
				fs = append(fs, formField{label: lblHookIdent, choices: hookIdentWords, hint: identHint})
			}
		}
		return fs
	}
	w := wf.w
	urlField := filled(lblHookURL, "https, its host in webhook.destinations; no secret in it", w.GetUrl())
	if w.GetAllowIdentified() && !mayMarkHook(c, wf.tenant) {
		// Where a webhook marked allow identified sends is chosen only by who
		// may set the mark, as the server asks.
		urlField = formField{label: lblHookURL, empty: true, hint: "read only: " + w.GetUrl() + " (marked allow identified: only an admin on the installation whose key is not masked changes where it sends)"}
	}
	fs := []formField{urlField, eventsField(lblHookTypes, inst, eventWordsOf(w.GetEventTypes()))}
	if !inst {
		fs = append(fs, formField{label: lblHookBody, choices: webhookBodyWords(), sel: hookBodyIndex(w), hint: "a mode other than the FHIR server removes the bearer token held"})
		if mayMarkHook(c, wf.tenant) {
			sel := 0
			if w.GetAllowIdentified() {
				sel = 1
			}
			fs = append(fs, formField{label: lblHookIdent, choices: hookIdentWords, sel: sel, hint: identHint})
		} else if w.GetAllowIdentified() {
			fs = append(fs, formField{label: lblHookIdent, empty: true, hint: "read only: yes; only an admin on the installation whose key is not masked sets or clears it"})
		}
	}
	return fs
}

// command is the command the flow's values stand for. The URL is never
// written into it: it may hold a token, so the command names it as URL, and
// a FHIR server's bearer token is the command line's own flag for a file.
func (wf *webhookFlow) command(v trialValues, testOnly bool) string {
	words := []string{"nopacs webhook"}
	body, ident := hookBodyOf(v.form), identFlag(v.form)
	if wf.w == nil {
		words = append(words, "create", clean(wf.tenant), orWords(v.get(lblHookName), "NAME"), "URL")
		for _, t := range commaList(v.get(lblHookTypes)) {
			words = append(words, "--type", clean(t))
		}
		words = append(words, strings.TrimSpace(body.flags+ident))
	} else {
		words = append(words, "update", clean(wf.tenant), clean(wf.w.GetName()))
		for _, label := range v.changed {
			switch label {
			case lblHookURL:
				words = append(words, "--url URL")
			case lblHookTypes:
				if v.get(lblHookTypes) == "" {
					words = append(words, "--all-types")
				}
				for _, t := range commaList(v.get(lblHookTypes)) {
					words = append(words, "--type", clean(t))
				}
			case lblHookBody:
				words = append(words, strings.TrimSpace(body.flags))
			case lblHookIdent:
				words = append(words, strings.TrimSpace(ident))
			}
		}
		if !testOnly && wf.w.GetEtag() != "" {
			words = append(words, "--if-match", wf.w.GetEtag())
		}
	}
	if testOnly {
		words = append(words, "--test-only")
	}
	return strings.Join(strings.Fields(strings.Join(words, " ")), " ")
}

// createRequest is the add the form describes.
func (wf *webhookFlow) createRequest(v trialValues) (*v1.CreateWebhookRequest, error) {
	name, url := v.get(lblHookName), v.get(lblHookURL)
	if name == "" || url == "" {
		return nil, fault.New(fault.Invalid, "a webhook needs a name and a URL")
	}
	types, err := eventTypes(v.get(lblHookTypes))
	if err != nil {
		return nil, err
	}
	if len(types) > maxWebhookTypes {
		return nil, fault.New(fault.Invalid, "a webhook names at most "+itoa(maxWebhookTypes)+" event types: mark fewer, or none for every type")
	}
	body := hookBodyOf(v.form)
	return &v1.CreateWebhookRequest{Tenant: hookTenant(wf.tenant), Name: name, Url: url, EventTypes: types,
		Format: body.format, Mode: body.mode, AllowIdentified: v.get(lblHookIdent) == hookIdentWords[1]}, nil
}

// test makes the add or the change with validate_only and answers the step of
// the server's test delivery; nothing is saved.
func (wf *webhookFlow) test(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
	if wf.w == nil {
		req, err := wf.createRequest(v)
		if err != nil {
			return trialResult{}, err
		}
		req.ValidateOnly = true
		res, err := client.Call(ctx, cl, "webhook create", func(ctx context.Context) (*v1.CreateWebhookResponse, error) {
			return cl.Webhooks.CreateWebhook(ctx, req)
		})
		if err != nil {
			return trialResult{}, err
		}
		return webhookSteps(res.GetTest()), nil
	}
	next, paths, err := webhookChanges(v.form, wf.start, wf.w)
	if err != nil {
		return trialResult{}, err
	}
	res, err := client.Call(ctx, cl, "webhook update", func(ctx context.Context) (*v1.UpdateWebhookResponse, error) {
		return cl.Webhooks.UpdateWebhook(ctx, &v1.UpdateWebhookRequest{Tenant: hookTenant(wf.tenant), Webhook: next,
			UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, ValidateOnly: true})
	})
	if err != nil {
		return trialResult{}, err
	}
	return webhookSteps(res.GetTest()), nil
}

// webhookSteps is the server's test delivery as the steps panel draws it: one
// step, delivered or not, with the endpoint's answer in the server's words and
// the time it took. A server that made no delivery says so.
func webhookSteps(t *v1.TestWebhookResponse) trialResult {
	if t == nil {
		return trialResult{steps: []trialStep{{name: "check", outcome: stepPassed, phrase: "the server checked the webhook; it made no test delivery"}}}
	}
	step := trialStep{name: "test delivery", took: t.GetDuration().AsDuration()}
	answer := clean(t.GetPhrase())
	if t.GetCode() != 0 {
		answer = "HTTP " + itoa(int64(t.GetCode())) + ", " + answer
	}
	switch {
	case t.GetDelivered():
		step.outcome, step.phrase = stepPassed, "the endpoint took it: "+answer
	case t.GetUnreachable():
		step.outcome, step.phrase = stepFailed, "the endpoint could not be reached: "+answer+" (a try again later may succeed)"
	default:
		step.outcome, step.phrase = stepFailed, "the endpoint did not take it: "+answer
	}
	return trialResult{steps: []trialStep{step}}
}

// save makes the add (with the flow's idempotency key) or the change (with the
// etag it was read with); the secret of an add is kept, in the type that
// prints as a placeholder, for the screen that shows it once.
func (wf *webhookFlow) save(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
	if wf.w == nil {
		req, err := wf.createRequest(v)
		if err != nil {
			return "", err
		}
		req.IdempotencyKey = idemKey
		res, err := client.Call(ctx, cl, "webhook create", func(ctx context.Context) (*v1.CreateWebhookResponse, error) {
			return cl.Webhooks.CreateWebhook(ctx, req)
		})
		if err != nil {
			return "", err
		}
		wf.saved, wf.secret = res.GetWebhook(), newSecret(res.GetSecret())
		return wf.saved.GetName(), nil
	}
	next, paths, err := webhookChanges(v.form, wf.start, wf.w)
	if err != nil {
		return "", err
	}
	res, err := client.Call(ctx, cl, "webhook update", func(ctx context.Context) (*v1.UpdateWebhookResponse, error) {
		return cl.Webhooks.UpdateWebhook(ctx, &v1.UpdateWebhookRequest{Tenant: hookTenant(wf.tenant), Webhook: next,
			UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, Etag: etag})
	})
	if err != nil {
		return "", err
	}
	wf.saved = res.GetWebhook()
	return wf.w.GetName(), nil
}

// land opens what follows a save: for an add, the screen that shows the secret
// once, whose leaving opens the webhook (from where t tests it again and the
// delivery log is read); for a change, the webhook.
func (wf *webhookFlow) land(c *ctx, _ string) tea.Cmd {
	detail := func(c *ctx) tea.Cmd { return push(newWebhookDetail(c, wf.tenant, wf.saved), nil) }
	if wf.w != nil {
		return detail(c)
	}
	if wf.secret.reveal() == "" {
		// The same request sent again after a lost answer: the webhook exists
		// and its secret was shown only to the try that made it.
		note := noticeScreen{base: base{c.newID()}, heading: "New webhook",
			lines: []string{"The webhook " + clean(wf.saved.GetName()) + " was made by an earlier try of this request, whose answer was lost. Its secret was shown once and cannot be shown again: rotate it (tab on the webhook, then rotate secret)."}}
		return push(newWebhookDetail(c, wf.tenant, wf.saved), push(note, nil))
	}
	w := wf.saved
	facts := []pair{{"Webhook", w.GetName()}, {"URL", output.PeerURL(w.GetUrl(), w.GetUrlWithheld())}, {"Delivers", webhookTypesText(w)}, {"State", webhookStateText(w)}}
	s := newOtherSecretScreen(c, "New webhook secret", "secret", facts, wf.secret, topicWebhooks)
	s.land, s.pop = detail, 1
	return push(s, nil)
}
