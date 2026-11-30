package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the webhooks screen of a tenant: each webhook with where its
// delivery stands, refreshed from the tenant's event stream (a webhook's
// health is one of its events), and the keys that make, try, pause, resume,
// rotate, skip and delete one. Every change is the tenant's admin's and never
// a masked key's: where the archive's events go is a person's choice.

// eventTypePrefix starts the name of every event type in the contract.
const eventTypePrefix = "EVENT_TYPE_"

// eventWord is an event type as the command line writes it: session-settled.
func eventWord(t v1.EventType) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(t.String(), eventTypePrefix)), "_", "-")
}

// eventTypes reads a comma list of event type words; empty is every type.
func eventTypes(list string) ([]v1.EventType, error) {
	var out []v1.EventType
	for _, w := range commaList(list) {
		n, ok := v1.EventType_value[eventTypePrefix+strings.ToUpper(strings.ReplaceAll(w, "-", "_"))]
		if !ok || n == 0 {
			return nil, fault.New(fault.Invalid, "\""+w+"\" is not an event type; such as session-settled, reception-done, job-ended")
		}
		out = append(out, v1.EventType(n))
	}
	return out, nil
}

// webhookStateText is a webhook's state with its reason when it is not active.
func webhookStateText(w *v1.Webhook) string {
	s := strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(w.GetState().String(), "WEBHOOK_STATE_")), "_", "-")
	if w.GetReason() != v1.WebhookReason_WEBHOOK_REASON_UNSPECIFIED {
		s += " (" + strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(w.GetReason().String(), "WEBHOOK_REASON_")), "_", " ") + ")"
	}
	return s
}

// allEventWords are the names of every event type the contract has, in the
// order of its numbers, as the command line writes them.
func allEventWords() []string {
	nums := make([]int32, 0, len(v1.EventType_name))
	for n := range v1.EventType_name {
		if n != 0 {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	out := make([]string, 0, len(nums))
	for _, n := range nums {
		out = append(out, eventWord(v1.EventType(n)))
	}
	return out
}

// webhookTypesText is a webhook's event types as one line.
func webhookTypesText(w *v1.Webhook) string {
	if len(w.GetEventTypes()) == 0 {
		return "every type"
	}
	words := make([]string, len(w.GetEventTypes()))
	for i, t := range w.GetEventTypes() {
		words[i] = eventWord(t)
	}
	return strings.Join(words, ", ")
}

// lastAnswer is what a webhook's last attempt was answered.
func lastAnswer(w *v1.Webhook) string {
	switch {
	case w.GetLastCode() != 0 && w.GetLastPhrase() != "":
		return "HTTP " + itoa(int64(w.GetLastCode())) + ", " + w.GetLastPhrase()
	case w.GetLastCode() != 0:
		return "HTTP " + itoa(int64(w.GetLastCode()))
	case w.GetLastPhrase() != "":
		return w.GetLastPhrase()
	}
	return "-"
}

// webhookRow is one webhook's cells.
func webhookRow(w *v1.Webhook, c *ctx) row {
	next := "-"
	if t := w.GetNextAttemptTime(); t != nil {
		next = relTime(t.AsTime(), c.now())
	}
	return row{cells: []string{w.GetName(), webhookStateText(w), itoa(w.GetConsecutiveFailures()), next, lastAnswer(w), w.GetUrl()}, ref: w}
}

// webhooksPage reads a page of a tenant's webhooks.
func webhooksPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "webhook list", func(ctx context.Context) (*v1.ListWebhooksResponse, error) {
			return cl.Webhooks.ListWebhooks(ctx, &v1.ListWebhooksRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListWebhooksResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetWebhooks()))
			for _, w := range r.GetWebhooks() {
				rows = append(rows, webhookRow(w, c))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// webhookPane says under the list where the selected webhook's delivery
// stands and what to do about it.
func webhookPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	w, _ := sel.ref.(*v1.Webhook)
	next := "as soon as an event comes"
	if t := w.GetNextAttemptTime(); t != nil {
		next = whenText(c, t)
	}
	ps := []pair{
		{"State", webhookStateText(w)},
		{"Delivers", webhookTypesText(w) + " to " + w.GetUrl()},
		{"Attempts", itoa(int64(w.GetAttempt())) + " at the next event, " + itoa(w.GetConsecutiveFailures()) + " failure(s) in a row; next " + next},
		{"Last answer", lastAnswer(w)},
	}
	// The line names only the keys this list offers: a reader or a masked key
	// is told who acts instead of keys that do nothing for it.
	offered := func(k string) bool {
		return slices.ContainsFunc(l.actions, func(a action) bool { return a.key == k })
	}
	switch {
	case !offered("t") && !offered("p"):
		ps = append(ps, pair{"Next", "an admin on the tenant tests, pauses, resumes or skips it; this key only looks"})
	case w.GetState() == v1.WebhookState_WEBHOOK_STATE_ACTIVE:
		ps = append(ps, pair{"Next", "t tries the URL now; s skips an event the platform refuses whatever it is sent"})
	default:
		ps = append(ps, pair{"Next", "p resumes it, from its place or from now"})
	}
	return paneCard(c, l.paneRoom(c), w.GetName(), ps)
}

// newWebhookList makes the webhooks screen of a tenant.
func newWebhookList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicWebhooks, "Webhooks of "+clean(tenant), []column{{"NAME", 8, 30}, {"STATE", 8, 30}, {"FAILURES", 8, 8},
		{"NEXT ATTEMPT", 12, 16}, {"LAST", 6, 40}, {"URL", 8, 60}},
		"no webhook yet: press a to make one, which delivers the tenant's events to a platform's URL")
	l.live = true
	l.watch = tenant
	l.watchTypes = []v1.EventType{v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH}
	l.crumbText = "webhooks"
	l.cmd = "nopacs webhook list " + clean(tenant)
	l.paneRows, l.pane = 7, webhookPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return webhooksPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		w, _ := r.ref.(*v1.Webhook)
		return push(newWebhookDetail(c, tenant, w), nil)
	}
	l.actions = append([]action{{key: "a", help: "add", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newCreateWebhook(c, tenant), nil)
	}}}, webhookActions(tenant, true)...)
	l.actions = allowed(c, tenant, l.actions)
	if !c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.empty = "no webhook yet: only an admin on the tenant makes one"
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// webhookActions are the keys that act on one webhook, on its row or its
// screen: each is the tenant's admin's and never a masked key's.
func webhookActions(tenant string, onRow bool) []action {
	act := func(key, help, group string, do func(c *ctx, self screen, w *v1.Webhook) tea.Cmd) action {
		return action{key: key, help: help, group: group, needsRow: onRow, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
			w, _ := ref.(*v1.Webhook)
			if w == nil {
				return nil
			}
			return do(c, self, w)
		}}
	}
	return []action{
		act("t", "test", "Check", func(c *ctx, _ screen, w *v1.Webhook) tea.Cmd {
			s, cmd := newWebhookTest(c, tenant, w.GetName())
			return push(s, cmd)
		}),
		act("p", "pause/resume", "Change", func(c *ctx, self screen, w *v1.Webhook) tea.Cmd {
			if w.GetState() == v1.WebhookState_WEBHOOK_STATE_ACTIVE {
				return pauseWebhook(c, self.sid(), tenant, w.GetName())
			}
			return push(newResumeWebhook(c, tenant, w), nil)
		}),
		act("R", "rotate secret", "Change", func(c *ctx, _ screen, w *v1.Webhook) tea.Cmd {
			return push(newRotateWebhook(c, tenant, w.GetName()), nil)
		}),
		act("s", "skip event", "Change", func(c *ctx, _ screen, w *v1.Webhook) tea.Cmd {
			return push(newSkipWebhook(c, tenant, w), nil)
		}),
		act("d", "delete", "Change", func(c *ctx, _ screen, w *v1.Webhook) tea.Cmd {
			pop := 1
			if !onRow {
				pop = 2
			}
			return push(newDeleteWebhook(c, tenant, w.GetName(), pop), nil)
		}),
	}
}

// newWebhookDetail makes the screen of one webhook.
func newWebhookDetail(c *ctx, tenant string, w *v1.Webhook) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Webhook " + clean(w.GetName()), ref: w}
	d.topic = topicWebhooks
	d.crumbText = w.GetName()
	d.cmd = "nopacs webhook show " + clean(tenant) + " " + clean(w.GetName())
	d.panels = func(c *ctx, ref any) []panelSpec {
		w, _ := ref.(*v1.Webhook)
		return webhookPanels(c, w)
	}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		w, _ := ref.(*v1.Webhook)
		return getWebhook(c, id, tenant, w.GetName())
	}
	d.actions = allowed(c, tenant, webhookActions(tenant, false))
	return d
}

// webhookPanels draws a webhook: what it delivers, where its delivery stands,
// and its secrets' versions (never a secret).
func webhookPanels(c *ctx, w *v1.Webhook) []panelSpec {
	versions := make([]string, 0, len(w.GetSecretVersions()))
	for _, v := range w.GetSecretVersions() {
		text := itoa(int64(v.GetVersion()))
		if v.GetNotAfterTime() != nil {
			text += " (signs until " + whenText(c, v.GetNotAfterTime()) + ")"
		}
		versions = append(versions, text)
	}
	next := whenText(c, w.GetNextAttemptTime())
	if next == "" {
		next = "as soon as an event comes"
	}
	last := whenText(c, w.GetLastAttemptTime())
	if last == "" {
		last = "never"
	}
	return []panelSpec{
		rowsPanel(c, "Delivers", []pair{{"URL", w.GetUrl()}, {"Event types", webhookTypesText(w)}, {"Place in the feed", output.Dash(w.GetCursor())}}),
		rowsPanel(c, "Delivery", []pair{
			{"State", webhookStateText(w)},
			{"Attempts", itoa(int64(w.GetAttempt())) + " at the next event"},
			{"Failures", itoa(w.GetConsecutiveFailures()) + " in a row"},
			{"Next attempt", next},
			{"Last attempt", last},
			{"Last answer", lastAnswer(w)},
		}),
		rowsPanel(c, "Secret", append([]pair{{"Versions", output.Dash(strings.Join(versions, ", "))}}, madePairs(c, w.GetCreateTime(), w.GetUpdateTime())...)),
	}
}

// getWebhook reads one webhook again.
func getWebhook(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "webhook show", func(ctx context.Context) (*v1.GetWebhookResponse, error) {
			return cl.Webhooks.GetWebhook(ctx, &v1.GetWebhookRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.GetWebhookResponse) tea.Msg { return detailMsg{ref: r.GetWebhook()} })
	})
}

// webhookSecretMsg is the answer of a call that made a webhook's secret; the
// secret is in the type that prints as a placeholder.
type webhookSecretMsg struct {
	webhook *v1.Webhook
	secret  secret
}

// secretShown is what a form that made a webhook's secret does with the
// answer: the form is replaced by the screen that shows the secret once.
func secretShown(heading string) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		made, ok := msg.(webhookSecretMsg)
		if !ok {
			return f, nil, false
		}
		w := made.webhook
		facts := []pair{{"Webhook", w.GetName()}, {"URL", w.GetUrl()}, {"Delivers", webhookTypesText(w)}, {"State", webhookStateText(w)}}
		s := newOtherSecretScreen(c, heading, "secret", facts, made.secret, topicWebhooks)
		return f, func() tea.Msg { return replaceMsg{s: s} }, true
	}
}

// newCreateWebhook asks for a webhook's name, URL and event types, and shows
// its secret once.
func newCreateWebhook(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "New webhook in " + clean(tenant),
		intro: []string{
			"A webhook delivers each event of the tenant committed from now on to a platform's URL, one signed HTTP POST at a time, in order; a failed delivery is tried again for about three days.",
			"The URL is https (http only where the installation allows it) and its host must be in webhook.destinations. Do not put a secret in it: a reader of the tenant sees it. The signing secret is shown once, next.",
		},
		fields: []formField{
			{label: "Name", hint: "1 to 63 lowercase letters, digits and hyphens, such as platform"},
			{label: "URL", hint: "such as https://platform.lab.example/nopacs"},
			multiOf("Event types", "space marks the types to deliver; none marked delivers every type", allEventWords(), nil, nil),
		},
		verb:    "make it",
		refusal: true,
		cmd:     "nopacs webhook create " + clean(tenant) + " NAME URL --type TYPE",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name, url := f.value(0), f.value(1)
		if name == "" || url == "" {
			return nil, fault.New(fault.Invalid, "a webhook needs a name and a URL")
		}
		types, err := eventTypes(f.value(2))
		if err != nil {
			return nil, err
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook create", func(ctx context.Context) (*v1.CreateWebhookResponse, error) {
				return cl.Webhooks.CreateWebhook(ctx, &v1.CreateWebhookRequest{Tenant: tenant, Name: name, Url: url, EventTypes: types})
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

// overlapWords are how long a webhook's old secret keeps signing beside the
// new one, for the platform to move over without refusing a delivery.
var webhookOverlaps = []struct {
	words, flag string
	span        time.Duration
}{{"1 day", "24h", 24 * time.Hour}, {"1 hour", "1h", time.Hour}, {"7 days", "7d", 7 * 24 * time.Hour}, {"none", "0s", 0}}

// newRotateWebhook asks how long the old secret keeps signing, then makes a
// new one and shows it once.
func newRotateWebhook(c *ctx, tenant, name string) screen {
	words := make([]string, len(webhookOverlaps))
	for i, o := range webhookOverlaps {
		words[i] = o.words
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Rotate the secret of webhook " + clean(name),
		intro: []string{
			"A new secret is made and shown once. The one before it keeps signing beside it for the overlap, so the platform moves to the new one without refusing a delivery; any older one stops at once.",
		},
		fields:  []formField{{label: "Overlap", choices: words}},
		verb:    "rotate",
		refusal: true,
		cmdOf: func(f formScreen) string {
			return "nopacs webhook rotate " + clean(tenant) + " " + clean(name) + " --overlap " + webhookOverlaps[f.fields[0].sel].flag
		},
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		overlap := durationpb.New(webhookOverlaps[f.fields[0].sel].span)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook rotate", func(ctx context.Context) (*v1.RotateWebhookSecretResponse, error) {
				return cl.Webhooks.RotateWebhookSecret(ctx, &v1.RotateWebhookSecretRequest{Tenant: tenant, Name: name, Overlap: overlap})
			})
			if err != nil {
				return failMsg{err}
			}
			return webhookSecretMsg{webhook: res.GetWebhook(), secret: newSecret(res.GetSecret())}
		}), nil
	}
	f.result = secretShown("New secret of webhook " + clean(name))
	return f
}

// pauseWebhook stops an active webhook's deliveries, keeping its place; it
// asks nothing, since resuming from its place loses nothing.
func pauseWebhook(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "webhook pause", func(ctx context.Context) (*v1.PauseWebhookResponse, error) {
			return cl.Webhooks.PauseWebhook(ctx, &v1.PauseWebhookRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.PauseWebhookResponse) tea.Msg {
			return actionDoneMsg{note: "webhook " + clean(name) + " is " + webhookStateText(r.GetWebhook()) + "; it keeps its place, and p resumes it"}
		})
	})
}

// resumeFrom are the places a webhook resumes from.
var resumeFrom = []string{"its place: every event it has not delivered", "now: the events between are left undelivered"}

// newResumeWebhook asks where a paused, expired or disabled webhook resumes
// from; an expired one only from now, as the server asks.
func newResumeWebhook(c *ctx, tenant string, w *v1.Webhook) screen {
	choices := resumeFrom
	if w.GetState() == v1.WebhookState_WEBHOOK_STATE_EXPIRED {
		choices = resumeFrom[1:]
	}
	name := w.GetName()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Resume webhook " + clean(name),
		intro: []string{
			"It is " + webhookStateText(w) + ". Resuming makes it active again, its attempts starting again.",
			"From now leaves the events between undelivered: the platform reads the catalog for them.",
		},
		fields:  []formField{{label: "From", choices: choices}},
		verb:    "resume",
		pop:     1,
		refusal: true,
		cmd:     "nopacs webhook resume " + clean(tenant) + " " + clean(name) + " [--from-now]",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		fromNow := strings.HasPrefix(f.value(0), "now")
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook resume", func(ctx context.Context) (*v1.ResumeWebhookResponse, error) {
				return cl.Webhooks.ResumeWebhook(ctx, &v1.ResumeWebhookRequest{Tenant: tenant, Name: name, FromNow: fromNow})
			})
			return answer(res, err, func(r *v1.ResumeWebhookResponse) tea.Msg {
				return actionDoneMsg{note: "webhook " + clean(name) + " is " + webhookStateText(r.GetWebhook())}
			})
		}), nil
	}
	return f
}

// newSkipWebhook asks for the webhook's name to be typed, then moves it past
// the one event it would deliver next, at the place the person saw.
func newSkipWebhook(c *ctx, tenant string, w *v1.Webhook) screen {
	name, cursor := w.GetName(), w.GetCursor()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Skip the next event of webhook " + clean(name),
		intro: []string{
			"Delivery is in order, so an event the platform refuses whatever it is sent holds back every one after it. This moves the webhook past that one event, at the place shown (" + output.Dash(cursor) + "); the event is not delivered again.",
			"Its attempts start again; a paused webhook stays paused.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "skip",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs webhook skip " + clean(tenant) + " " + clean(name) + " --yes     (reads the webhook's place itself)",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if cursor == "" {
			return nil, fault.New(fault.Precondition, "the webhook has no place in the feed yet: there is no event to skip")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook skip", func(ctx context.Context) (*v1.SkipWebhookEventResponse, error) {
				return cl.Webhooks.SkipWebhookEvent(ctx, &v1.SkipWebhookEventRequest{Tenant: tenant, Name: name, Cursor: cursor})
			})
			return answer(res, err, func(r *v1.SkipWebhookEventResponse) tea.Msg {
				return actionDoneMsg{note: "webhook " + clean(name) + " skipped one " + eventWord(r.GetSkippedType()) + " event"}
			})
		}), nil
	}
	return f
}

// newDeleteWebhook asks for the webhook's name to be typed, then deletes it
// and its secrets.
func newDeleteWebhook(c *ctx, tenant, name string, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete webhook " + clean(name),
		intro:   []string{"This removes the webhook and its secrets; a delivery in flight finishes, and nothing is delivered after it."},
		fields:  []formField{{label: "Type the name", hint: name}},
		want:    name, confirms: true, verb: "delete", pop: pop, refusal: true,
		cmd: "nopacs webhook delete " + clean(tenant) + " " + clean(name) + " --yes",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook delete", func(ctx context.Context) (*v1.DeleteWebhookResponse, error) {
				return cl.Webhooks.DeleteWebhook(ctx, &v1.DeleteWebhookRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteWebhookResponse) tea.Msg {
				return actionDoneMsg{note: "webhook " + clean(name) + " deleted"}
			})
		}), nil
	}
	return f
}

// webhookTest is the answer of a test delivery, for the screen that shows it.
type webhookTest struct {
	name string
	res  *v1.TestWebhookResponse
}

// newWebhookTest makes the screen that delivers one test body to a webhook's
// URL and says what the platform answered; a failed delivery is a result.
func newWebhookTest(c *ctx, tenant, name string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Test of webhook " + clean(name), ref: webhookTest{name: name}, loading: true}
	d.cmd = "nopacs webhook test " + clean(tenant) + " " + clean(name)
	d.panels = func(c *ctx, ref any) []panelSpec {
		t, _ := ref.(webhookTest)
		if t.res == nil {
			return nil
		}
		verdict := "delivered: the platform answered 2xx"
		if !t.res.GetDelivered() {
			verdict = "not delivered: see the answer, and check the URL and webhook.destinations"
		}
		answer := "no answer"
		if t.res.GetCode() != 0 {
			answer = "HTTP " + itoa(int64(t.res.GetCode())) + " " + t.res.GetPhrase()
		} else if t.res.GetPhrase() != "" {
			answer = t.res.GetPhrase()
		}
		return []panelSpec{rowsPanel(c, "Test delivery", []pair{{"Outcome", verdict}, {"Answer", answer},
			{"Took", durationWords(t.res.GetDuration())}, {"Delivery id", t.res.GetWebhookId()},
			{"Note", "a test records nothing on the webhook and writes no event; r tries again"}})}
	}
	cl := c.client
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd {
		return c.call(id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "webhook test", func(ctx context.Context) (*v1.TestWebhookResponse, error) {
				return cl.Webhooks.TestWebhook(ctx, &v1.TestWebhookRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(r *v1.TestWebhookResponse) tea.Msg { return detailMsg{ref: webhookTest{name: name, res: r}} })
		})
	}
	d.actions = []action{{key: "r", help: "try again", group: "Check", do: func(c *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
	}}}
	return d, d.refetch(c, d.id, nil)
}
