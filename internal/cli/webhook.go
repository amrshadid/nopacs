// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newWebhook builds the webhook noun.
func (a *app) newWebhook() *cobra.Command {
	return group("webhook", "Make, list, show, change and control a tenant's webhooks",
		`A webhook delivers each event of a tenant's feed (what "nopacs tenant watch"
follows) to a URL a platform serves, as one HTTP POST signed by the Standard Webhooks
scheme, in the feed's order, one at a time, at least once: a platform verifies
each delivery with that scheme's libraries and deduplicates by its webhook-id.
A delivery that fails is tried again for about three days, then the webhook is
paused and nothing is dropped. Where a webhook may deliver is the
installation's to decide (the settings webhook.destinations and
webhook.allow-plain-http). Every command takes the tenant first. Making,
changing and controlling need the admin role on the tenant, never a masked key;
list, show and deliveries need the reader role.

In place of a tenant, @installation names the installation's own webhooks,
which deliver the installation's feed (what "nopacs tenant watch
--installation" follows: keys, grants, tenants, every change of configuration and
each backup into the backup directory that ends); every
command on them, reading included, needs the admin role on the installation.`,
		a.newWebhookCreate(), a.newWebhookList(), a.newWebhookShow(), a.newWebhookDeliveries(), a.newWebhookUpdate(), a.newWebhookRotate(),
		a.newWebhookPause(), a.newWebhookResume(), a.newWebhookSkip(), a.newWebhookTest(), a.newWebhookDelete())
}

// installationWebhooks is what a webhook command takes in place of a
// tenant for the installation's own webhooks: "@" is no character of a
// tenant's name, so it never names one.
const installationWebhooks = "@installation"

// webhookTenant returns the tenant a webhook request names for the command's
// first argument: the tenant, or none for installationWebhooks.
func webhookTenant(arg string) string {
	if arg == installationWebhooks {
		return ""
	}
	return arg
}

// webhookTypes reads --type flags as the contract's event types.
func webhookTypes(types []string) ([]v1.EventType, error) {
	out := make([]v1.EventType, 0, len(types))
	for _, t := range types {
		et, err := parseEnum[v1.EventType]("type", t, v1.EventType_name, eventTypePrefix)
		if err != nil {
			return nil, err
		}
		out = append(out, et)
	}
	return out, nil
}

// webhookWord is an enum value of a webhook as a word.
func webhookWord(s fmt.Stringer, prefix string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(s.String(), prefix)), "_", "-")
}

// webhookState is a webhook's state, with its reason when it is not active.
func webhookState(w *v1.Webhook) string {
	s := webhookWord(w.GetState(), "WEBHOOK_STATE_")
	if w.GetReason() != v1.WebhookReason_WEBHOOK_REASON_UNSPECIFIED {
		s += " (" + webhookWord(w.GetReason(), "WEBHOOK_REASON_") + ")"
	}
	return s
}

// webhookTypesText is a webhook's types as one line.
func webhookTypesText(w *v1.Webhook) string {
	if len(w.GetEventTypes()) == 0 {
		return "every type"
	}
	words := make([]string, len(w.GetEventTypes()))
	for i, t := range w.GetEventTypes() {
		words[i] = webhookWord(t, eventTypePrefix)
	}
	return strings.Join(words, ", ")
}

// webhookDetails writes one webhook as labeled lines; never a secret, which
// no answer but a creation's and a rotation's carries.
func (a *app) webhookDetails(w io.Writer, h *v1.Webhook) error {
	pairs := []output.Pair{
		{Label: "Name", Value: h.GetName()},
		{Label: "URL", Value: output.PeerURL(h.GetUrl(), h.GetUrlWithheld())},
		{Label: "Event types", Value: webhookTypesText(h)},
		{Label: "Body", Value: webhookBodyText(h)},
		{Label: "State", Value: webhookState(h)},
		{Label: "Attempts at the next event", Value: strconv.Itoa(int(h.GetAttempt()))},
		{Label: "Failures in a row", Value: strconv.FormatInt(h.GetConsecutiveFailures(), 10)},
		{Label: "Next attempt", Value: a.whenOr(h.GetNextAttemptTime(), "as soon as an event comes")},
		{Label: "Last attempt", Value: a.whenOr(h.GetLastAttemptTime(), "never")},
	}
	if h.GetLastPhrase() != "" {
		last := h.GetLastPhrase()
		if h.GetLastCode() != 0 {
			last = "HTTP " + strconv.Itoa(int(h.GetLastCode())) + ", " + last
		}
		pairs = append(pairs, output.Pair{Label: "Last answer", Value: last})
	}
	versions := make([]string, 0, len(h.GetSecretVersions()))
	for _, v := range h.GetSecretVersions() {
		text := strconv.Itoa(int(v.GetVersion()))
		if v.GetNotAfterTime() != nil {
			text += " (signs until " + a.when(v.GetNotAfterTime()) + ")"
		}
		versions = append(versions, text)
	}
	pairs = append(pairs,
		output.Pair{Label: "Secret versions", Value: output.Dash(strings.Join(versions, ", "))},
		output.Pair{Label: "Created", Value: a.when(h.GetCreateTime())},
		output.Pair{Label: "Updated", Value: a.when(h.GetUpdateTime())})
	pairs = append(pairs, a.verboseOnly("Place in the feed", h.GetCursor())...)
	pairs = append(pairs, a.verboseOnly("Etag", h.GetEtag())...)
	return output.Details(w, a.style(), pairs)
}

// secretOut writes a secret just made alone on standard output, the only
// place it is ever printed, and what it is on standard error; with --json
// the whole answer.
func (a *app) secretOut(res interface{ GetSecret() string }, m interface{ GetWebhook() *v1.Webhook }, full func() error) error {
	if a.opts.json {
		return full()
	}
	if err := a.write(func(w io.Writer) error {
		_, err := fmt.Fprintln(w, res.GetSecret())
		return err
	}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: webhook %s, %s, delivering %s\n", output.Clean(m.GetWebhook().GetName()), webhookState(m.GetWebhook()),
		webhookTypesText(m.GetWebhook()))
	_, _ = fmt.Fprintln(a.env.Stderr, "nopacs: this is the only time the secret is shown; give it to the platform now, which verifies each delivery with it")
	return nil
}

// newWebhookCreate builds "webhook create".
func (a *app) newWebhookCreate() *cobra.Command {
	var idempotencyKey string
	var testOnly, existsOk bool
	var types []string
	var body webhookBodyFlags
	cmd := &cobra.Command{
		Use:   "create <tenant> <name> <url> [--type TYPE]... [--format fhir-imagingstudy [--fhir-server [--credential-file F]]]",
		Short: "Make a webhook and show its secret once",
		Long: `Make a webhook that delivers the events committed from now on (never the feed's
past) to the URL. --type, repeated, delivers only those types; without it every
type. The URL is https, or http where the installation allows it, and its host
and port must be allowed by webhook.destinations (exit 5 otherwise). Do not put
a secret in the URL: a reader of the tenant sees it, and the signature is the
proof a delivery came from this server.

The secret, "whsec_" and base64, is written alone on standard output, the one
time it is shown; the platform keeps it to verify each delivery. With --json
the whole answer, the secret included, is written.

--format fhir-imagingstudy makes each body an HL7 FHIR 4.0.1 ImagingStudy of the
study a completion event names (study-settled, study-completed; without
--type, both), built from the catalog when it is delivered, with the archived
UIDs and labels only. With --fhir-server the URL is a FHIR server's base, and
each study is put there by a conditional update on its Study Instance UID, so
one study is one resource however often it completes; the server's bearer
token, if it needs one, comes from --credential-file, --credential-env or
--credential-stdin, never from an argument.

A TYPE is one of: ` + strings.Join(enumNames(v1.EventType_name, eventTypePrefix), ", ") + `.`,
		Example: `  nopacs webhook create lab1 platform https://platform.lab.example/nopacs --type study-settled
  nopacs webhook create lab1 everything https://hooks.lab.example/in
  nopacs webhook create lab1 studies https://platform.lab.example/fhir-in --format fhir-imagingstudy
  nopacs webhook create lab1 fhir https://fhir.lab.example/fhir --format fhir-imagingstudy --fhir-server --credential-file ./fhir.token`,
		Args: exactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ets, err := webhookTypes(types)
			if err != nil {
				return err
			}
			w := &v1.Webhook{}
			if _, err := a.applyWebhookBody(cmd, &body, w); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			req := &v1.CreateWebhookRequest{IdempotencyKey: idempotencyKey, Tenant: webhookTenant(args[0]), Name: args[1], Url: args[2], EventTypes: ets,
				Format: w.GetFormat(), Mode: w.GetMode(), Credential: w.GetCredential(), AllowIdentified: w.GetAllowIdentified(), ValidateOnly: testOnly}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateWebhookResponse, error) {
				return c.Webhooks.CreateWebhook(ctx, req)
			})
			made := err == nil
			if !testOnly {
				res, err = existsOK(ctx, cmd, res, err, existsOk, req, func(ctx context.Context) (*v1.CreateWebhookResponse, *v1.Webhook, error) {
					got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetWebhookResponse, error) {
						return c.Webhooks.GetWebhook(ctx, &v1.GetWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
					})
					return &v1.CreateWebhookResponse{Webhook: got.GetWebhook()}, got.GetWebhook(), err
				})
			}
			if err != nil {
				return err
			}
			if testOnly {
				return a.webhookTestOnlyOut(res, res.GetWebhook(), res.GetTest(), args[0])
			}
			if !made {
				// The webhook was there already: its secret was shown when it
				// was made and is never shown again.
				return messageOut(a, res, func(w io.Writer) error { return a.webhookDetails(w, res.GetWebhook()) })
			}
			if err := a.secretOut(res, res, func() error { return messageOut(a, res, nil) }); err != nil {
				return err
			}
			a.next(nextAfterWebhook(args[0], args[1]))
			return nil
		}),
	}
	cmd.Flags().StringArrayVar(&types, "type", nil, "deliver only events of this type; repeat for more types (default: every type but reception-progress)")
	enumCompletion(cmd, "type", v1.EventType_name, eventTypePrefix)
	body.add(cmd, false)
	// Words that are also plain English ("format", "credential") are mapped
	// only on update, where the server names them with the "webhook." prefix.
	setFieldFlags(cmd, "", fieldFlags{"event_types": {"type"}, "allow_identified": {"allow-identified"}})
	addTestOnly(cmd, &testOnly, "make one test delivery to the URL, signed with a secret made for it alone (no secret is shown)", false)
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	addExistsOK(cmd, &existsOk, "the webhook's credential")
	return cmd
}

// newWebhookList builds "webhook list".
func (a *app) newWebhookList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant>",
		Short: "List a tenant's webhooks with where their delivery stands",
		Long: `List a tenant's webhooks ordered by name, each with its state (active, paused,
expired or disabled, with the reason), the failures in a row and the last
answer. A webhook not active delivers nothing until it is resumed.`,
		Example: `  nopacs webhook list lab1
  nopacs webhook list lab1 --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			hooks, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Webhook, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListWebhooksResponse, error) {
					return c.Webhooks.ListWebhooks(ctx, &v1.ListWebhooksRequest{Tenant: webhookTenant(args[0]), PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetWebhooks(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "webhooks", hooks, more, func() error {
				rows := make([][]string, 0, len(hooks))
				for _, h := range hooks {
					last := "-"
					if h.GetLastCode() != 0 {
						last = strconv.Itoa(int(h.GetLastCode()))
					}
					rows = append(rows, []string{h.GetName(), webhookState(h), output.Clean(output.PeerURL(h.GetUrl(), h.GetUrlWithheld())), strconv.FormatInt(h.GetConsecutiveFailures(), 10), last})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"NAME", "STATE", "URL", "FAILURES", "LAST"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newWebhookShow builds "webhook show".
func (a *app) newWebhookShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <name>",
		Short: "Show one webhook and where its delivery stands",
		Long: `Show one webhook of a tenant: its URL and types, its state, the attempts at the
event it has not delivered, when the next is due, what the last one was
answered, its secret versions (never a secret) and its place in the feed,
which "webhook skip" names.`,
		Example: `  nopacs webhook show lab1 platform`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetWebhookResponse, error) {
				return c.Webhooks.GetWebhook(ctx, &v1.GetWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.webhookDetails(w, res.GetWebhook()) })
		}),
	}
}

// newWebhookUpdate builds "webhook update".
func (a *app) newWebhookUpdate() *cobra.Command {
	var ifMatch string
	var url string
	var types []string
	var allTypes, testOnly bool
	var body webhookBodyFlags
	cmd := &cobra.Command{
		Use:   "update <tenant> <name> [--url URL] [--type TYPE]... [--all-types] [--format F] [--fhir-server[=false]] [--credential-file F | --no-credential]",
		Short: "Change a webhook's URL, event types, body or FHIR server token",
		Long: `Change the URL (--url), the event types (--type, repeated, or --all-types for
every type), the body (--format, --fhir-server or --fhir-server=false) or the
FHIR server's bearer token (a credential flag, or --no-credential) of a
webhook, and nothing else; its place in the feed stays. A new URL is checked
against the installation's settings as at creation. A webhook that holds a
token takes a new URL only with a credential flag or --no-credential, so a
token is never sent where it was not given.`,
		Example: `  nopacs webhook update lab1 platform --url https://platform2.lab.example/nopacs
  nopacs webhook update lab1 platform --type study-settled --type job-step
  nopacs webhook update lab1 platform --all-types
  nopacs webhook update lab1 fhir --credential-file ./fhir.token`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			w := &v1.Webhook{Name: args[1], Url: url}
			var paths []string
			if cmd.Flags().Changed("url") {
				paths = append(paths, "url")
			}
			if len(types) > 0 && allTypes {
				return fault.New(fault.Invalid, "--type and --all-types: give one or the other")
			}
			if len(types) > 0 || allTypes {
				ets, err := webhookTypes(types)
				if err != nil {
					return err
				}
				w.EventTypes = ets
				paths = append(paths, "event_types")
			}
			more, err := a.applyWebhookBody(cmd, &body, w)
			if err != nil {
				return err
			}
			paths = append(paths, more...)
			if len(paths) == 0 {
				return errNoWebhookChange
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdateWebhookResponse, error) {
				return c.Webhooks.UpdateWebhook(ctx, &v1.UpdateWebhookRequest{Etag: ifMatch, Tenant: webhookTenant(args[0]), Webhook: w, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
					ValidateOnly: testOnly})
			})
			if err != nil {
				return err
			}
			if testOnly {
				return a.webhookTestOnlyOut(res, res.GetWebhook(), res.GetTest(), args[0])
			}
			return messageOut(a, res, func(w io.Writer) error { return a.webhookDetails(w, res.GetWebhook()) })
		}),
	}
	cmd.Flags().StringVar(&url, "url", "", "the new URL")
	cmd.Flags().StringArrayVar(&types, "type", nil, "deliver only events of this type; repeat for more types")
	cmd.Flags().BoolVar(&allTypes, "all-types", false, "deliver every type but reception-progress, which is delivered only when named")
	enumCompletion(cmd, "type", v1.EventType_name, eventTypePrefix)
	body.add(cmd, true)
	setFieldFlags(cmd, "webhook", fieldFlags{"url": {"url"}, "event_types": {"type", "all-types"}, "format": {"format"}, "mode": {"fhir-server"},
		"credential": {"credential-env", "credential-file", "credential-stdin"}, "allow_identified": {"allow-identified"}}) //nolint:gosec // G101: flag names, not a credential.
	addTestOnly(cmd, &testOnly, "make one test delivery to the webhook as the change would leave it", false)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newWebhookRotate builds "webhook rotate".
func (a *app) newWebhookRotate() *cobra.Command {
	var overlap string
	cmd := &cobra.Command{
		Use:   "rotate <tenant> <name> [--overlap SPAN]",
		Short: "Make a webhook's next secret and show it once",
		Long: `Make a new secret for a webhook and write it alone on standard output, the one
time it is shown. The secret before it keeps signing beside it for --overlap
(24h unless given, at most 7d), so each delivery meanwhile carries both
signatures and the platform can move to the new secret without refusing one;
an older secret stops at once.`,
		Example: `  nopacs webhook rotate lab1 platform
  nopacs webhook rotate lab1 platform --overlap 0s`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.RotateWebhookSecretRequest{Tenant: webhookTenant(args[0]), Name: args[1]}
			if cmd.Flags().Changed("overlap") {
				d, err := spanFlag("overlap", overlap, true)
				if err != nil {
					return err
				}
				req.Overlap = durationpb.New(d)
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RotateWebhookSecretResponse, error) {
				return c.Webhooks.RotateWebhookSecret(ctx, req)
			})
			if err != nil {
				return err
			}
			return a.secretOut(res, res, func() error { return messageOut(a, res, nil) })
		}),
	}
	cmd.Flags().StringVar(&overlap, "overlap", "", "how long the secret before keeps signing beside the new one, a number and s, m, h, d or w, 0s to 7d (default 24h)")
	return cmd
}

// newWebhookPause builds "webhook pause".
func (a *app) newWebhookPause() *cobra.Command {
	return &cobra.Command{
		Use:   "pause <tenant> <name>",
		Short: "Stop a webhook's deliveries, keeping its place",
		Long: `Stop a webhook's deliveries; its place in the feed is kept, so "webhook resume"
continues from the event it had not delivered. A webhook not active is shown
as it stands.`,
		Example: `  nopacs webhook pause lab1 platform`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.PauseWebhookResponse, error) {
				return c.Webhooks.PauseWebhook(ctx, &v1.PauseWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.webhookDetails(w, res.GetWebhook()) })
		}),
	}
}

// newWebhookResume builds "webhook resume".
func (a *app) newWebhookResume() *cobra.Command {
	var fromNow bool
	cmd := &cobra.Command{
		Use:   "resume <tenant> <name> [--from-now]",
		Short: "Make a webhook deliver again",
		Long: `Make a paused, expired or disabled webhook deliver again, its attempts starting
again. Without --from-now it continues from its place; with it, from the feed's
place now, and the events between are not delivered: the platform reads the
catalog for them. An expired webhook (its place passed the feed's retention)
resumes only --from-now (exit 5 otherwise).`,
		Example: `  nopacs webhook resume lab1 platform
  nopacs webhook resume lab1 platform --from-now`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ResumeWebhookResponse, error) {
				return c.Webhooks.ResumeWebhook(ctx, &v1.ResumeWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1], FromNow: fromNow})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.webhookDetails(w, res.GetWebhook()) })
		}),
	}
	cmd.Flags().BoolVar(&fromNow, "from-now", false, "resume from the feed's place now, leaving the events between undelivered")
	return cmd
}

// newWebhookSkip builds "webhook skip".
func (a *app) newWebhookSkip() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:   "skip <tenant> <name> [--yes | --dry-run]",
		Short: "Move a webhook past the one event its platform refuses",
		Long: `Move a webhook past the one event it would deliver next. Delivery is in the
feed's order, so an event the platform refuses whatever it is sent holds back
every one after it; skipping it is a person's choice, audited. The command
reads the webhook's place first and the server skips only from that place, so
it never passes an event you did not see. Its attempts start again; a paused
webhook stays paused until resumed.

On a terminal the command asks for the webhook's name to be typed again; --yes
skips the question, and without a terminal --yes is required (exit 2
otherwise, nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs webhook skip lab1 platform --dry-run
  nopacs webhook skip lab1 platform --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of webhook", args[1], "skipped",
				fmt.Sprintf("move webhook %q of tenant %q past the event it would deliver next", output.Clean(args[1]), output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetWebhookResponse, error) {
				return c.Webhooks.GetWebhook(ctx, &v1.GetWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
			})
			if err != nil {
				return err
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SkipWebhookEventResponse, error) {
				return c.Webhooks.SkipWebhookEvent(ctx, &v1.SkipWebhookEventRequest{Tenant: webhookTenant(args[0]), Name: args[1], Cursor: got.GetWebhook().GetCursor()})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "webhook %s of tenant %s moved past one event of type %s\n", output.Clean(args[1]), output.Clean(args[0]),
					webhookWord(res.GetSkippedType(), eventTypePrefix))
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}

// newWebhookTest builds "webhook test".
func (a *app) newWebhookTest() *cobra.Command {
	return &cobra.Command{
		Use:   "test <tenant> <name>",
		Short: "Make one test delivery and show what the platform answered",
		Long: `Make one delivery to the webhook's URL as an event's delivery is made (checked
against the installation's settings, signed, and bounded alike), of a body of
type "nopacs.webhook_test". It records nothing on the webhook. A platform that
does not answer 2xx is a result: the command shows the answer and exits 9 when the
endpoint could not be reached (the answer says whether it refused the connection
or did not answer in time) and 1 for any other answer, so a
script sees it.`,
		Example: `  nopacs webhook test lab1 platform`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.TestWebhookResponse, error) {
				return c.Webhooks.TestWebhook(ctx, &v1.TestWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
			})
			if err != nil {
				return err
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				code := "no answer"
				if res.GetCode() != 0 {
					code = "HTTP " + strconv.Itoa(int(res.GetCode()))
				}
				return output.Details(w, a.style(), []output.Pair{
					{Label: "Delivered", Value: yesNo(res.GetDelivered())},
					{Label: "Answer", Value: code + ", " + output.Clean(res.GetPhrase())},
					{Label: "Took", Value: res.GetDuration().AsDuration().Round(time.Millisecond).String()},
					{Label: "Event id", Value: res.GetWebhookId()},
				})
			}); err != nil {
				return err
			}
			if !res.GetDelivered() {
				return testFailure(refusedCause(res.GetDestinationRefused(), res.GetUnreachable()), fmt.Sprintf("webhook %s of tenant %s: the test delivery was not taken: %s", output.Clean(args[1]), output.Clean(args[0]), output.Clean(res.GetPhrase())))
			}
			return nil
		}),
	}
}

// newWebhookDelete builds "webhook delete".
func (a *app) newWebhookDelete() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:   "delete <tenant> <name> [--yes | --dry-run]",
		Short: "Remove a webhook and its secrets",
		Long: `Remove a webhook, the secrets the server holds for it and its delivery log;
nothing is delivered after it. A repeated command finds no webhook and exits 4.

On a terminal the command asks for the webhook's name to be typed again; --yes
skips the question, and without a terminal --yes is required (exit 2
otherwise, nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs webhook delete lab1 platform --dry-run
  nopacs webhook delete lab1 platform --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of webhook", args[1], "removed",
				fmt.Sprintf("remove webhook %q of tenant %q and its secrets", output.Clean(args[1]), output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteWebhookResponse, error) {
				return c.Webhooks.DeleteWebhook(ctx, &v1.DeleteWebhookRequest{Tenant: webhookTenant(args[0]), Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "webhook %s of tenant %s removed\n", output.Clean(args[1]), output.Clean(args[0]))
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}
