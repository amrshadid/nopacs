// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// runWebhooks runs the tests of the webhook store.
func runWebhooks(t *testing.T, open OpenEvents) {
	tests := []struct {
		name string
		fn   func(*eenv)
	}{
		{"WebhookCreate", testWebhookCreate},
		{"WebhookValidates", testWebhookValidates},
		{"WebhookRotate", testWebhookRotate},
		{"WebhookCursor", testWebhookCursor},
		{"WebhookStops", testWebhookStops},
		{"WebhookPauseResume", testWebhookPauseResume},
		{"WebhookSkip", testWebhookSkip},
		{"WebhookHistoryFollowsCursor", testWebhookHistoryFollowsCursor},
		{"WebhookChangeRemove", testWebhookChangeRemove},
		{"WebhookURLChangeClearsRetry", testWebhookURLChangeClearsRetry},
		{"WebhookLog", testWebhookLog},
		{"WebhookFHIR", testWebhookFHIR},
		{"WebhookHeldForCredential", testWebhookHeldForCredential},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t, SuiteTenant)
			tt.fn(&eenv{penv: &penv{env: &env{T: t, s: s, ctx: context.Background()}, p: s}, ev: s})
		})
	}
}

// runWebhooksShared runs the tests of the webhook store that need two
// instances on one database, as two processes would deliver.
func runWebhooksShared(t *testing.T, open OpenEventsPair) {
	t.Run("WebhookOneAdvance", func(t *testing.T) {
		t.Parallel()
		first, second := open(t, SuiteTenant)
		e := &eenv{penv: &penv{env: &env{T: t, s: first, ctx: context.Background()}, p: first}, ev: first}
		testWebhookOneAdvance(e, second)
	})
}

// sealedOf returns stand-in sealed bytes for secret version v: the store
// keeps what it is given and never opens it.
func sealedOf(v int) []byte { return bytes.Repeat([]byte{byte(0xA0 + v%16)}, 45) } //nolint:gosec // G115: 0xA0 to 0xAF.

// addWebhook adds a webhook named name delivering types, at the feed's
// place now.
func (e *eenv) addWebhook(name string, types ...tenant.EventType) tenant.Webhook {
	e.Helper()
	w, err := e.ev.AddWebhook(e.ctx, tenant.NewWebhook{Name: name, URL: "https://hooks.example/" + name, EventTypes: types,
		Cursor: e.now(), Sealed: sealedOf(1), Now: at(0)}, e.audit(), nil)
	e.ok("AddWebhook", err)
	return w
}

// webhook reads a webhook.
func (e *eenv) webhook(name string) tenant.Webhook {
	e.Helper()
	w, err := e.ev.Webhook(e.ctx, name)
	e.ok("Webhook", err)
	return w
}

// healthEvents reads every webhook_health event after the cursor.
func (e *eenv) healthEvents(after string) []*tenant.WebhookHealthChanged {
	e.Helper()
	events, _ := e.readAll(after, 100, tenant.EventWebhookHealth)
	var out []*tenant.WebhookHealthChanged
	for _, ev := range events {
		p, ok := ev.Payload.(*tenant.WebhookHealthChanged)
		if !ok {
			e.Fatalf("a webhook_health event carries %T", ev.Payload)
		}
		out = append(out, p)
	}
	return out
}

// testWebhookCreate guards AddWebhook and the reads: the webhook is active
// at the cursor it was given, in that cursor's history, with secret version
// 1; a read never answers a secret, the secret read answers the sealed bytes
// as given; a name taken is Conflict; the audit entry names the URL and the
// types and holds no secret.
func testWebhookCreate(e *eenv) {
	start := e.now()
	w := e.addWebhook("platform", tenant.EventStudySettled, tenant.EventJobStep)
	history, err := e.ev.EventCursorHistory(start)
	e.ok("EventCursorHistory", err)
	if w.State != tenant.WebhookActive || w.Reason != "" || w.Cursor != start || w.History != history || w.Attempt != 0 ||
		!w.NextAttempt.IsZero() || !w.LastAttempt.IsZero() || w.LastCode != 0 || w.ConsecutiveFailures != 0 {
		e.Errorf("a new webhook: %+v", w)
	}
	if !slices.Equal(w.EventTypes, []tenant.EventType{tenant.EventStudySettled, tenant.EventJobStep}) {
		e.Errorf("event types %v, want the two given in order", w.EventTypes)
	}
	if len(w.Secrets) != 1 || w.Secrets[0].Version != 1 || !w.Secrets[0].NotAfter.IsZero() || !w.Created.Equal(at(0)) {
		e.Errorf("a new webhook's secrets %+v, created %v", w.Secrets, w.Created)
	}
	if got := e.webhook("platform"); got.URL != w.URL || got.Cursor != start || len(got.Secrets) != 1 {
		e.Errorf("a read answered %+v", got)
	}
	secrets, err := e.ev.WebhookSecrets(e.ctx, "platform", at(10))
	e.ok("WebhookSecrets", err)
	if len(secrets) != 1 || secrets[0].Version != 1 || !bytes.Equal(secrets[0].Sealed, sealedOf(1)) {
		e.Errorf("secrets %+v, want version 1 as sealed", secrets)
	}
	_, err = e.ev.AddWebhook(e.ctx, tenant.NewWebhook{Name: "platform", URL: "https://other.example/", Cursor: start,
		Sealed: sealedOf(1), Now: at(1)}, e.audit(), nil)
	e.wantKind("AddWebhook of a name taken", err, fault.Conflict)
	e.addWebhook("another")
	list, next, err := e.ev.ListWebhooks(e.ctx, master.Page{Limit: 1})
	e.ok("ListWebhooks", err)
	if len(list) != 1 || list[0].Name != "another" || next == "" || len(list[0].Secrets) != 1 {
		e.Fatalf("first page %+v, %q", list, next)
	}
	list, next, err = e.ev.ListWebhooks(e.ctx, master.Page{Limit: 1, Cursor: next})
	e.ok("ListWebhooks", err)
	if len(list) != 1 || list[0].Name != "platform" || next != "" {
		e.Errorf("second page %+v, %q", list, next)
	}
	_, err = e.ev.Webhook(e.ctx, "missing")
	e.wantKind("Webhook not there", err, fault.NotFound)
	_, err = e.ev.WebhookSecrets(e.ctx, "missing", at(0))
	e.wantKind("WebhookSecrets of a webhook not there", err, fault.NotFound)
	found := false
	for _, a := range e.allAudit(master.AuditFilter{}) {
		if a.Details[tenant.DetailWebhookURL] == tenant.WebhookAuditURL("https://hooks.example/platform") {
			found = a.Details[tenant.DetailWebhookEventTypes] == "study_settled,job_step"
		}
		for k, v := range a.Details {
			if bytes.Contains([]byte(v), sealedOf(1)) {
				e.Errorf("the audit detail %s holds the sealed secret", k)
			}
			// A URL's path may carry a platform's token: the sealed log,
			// kept for good, holds only its digest.
			if bytes.Contains([]byte(v), []byte("/platform")) {
				e.Errorf("the audit detail %s holds the webhook URL's path: %q", k, v)
			}
		}
	}
	if !found {
		e.Error("no audit entry names the webhook's URL and types")
	}
}

// testWebhookValidates guards the store's refusals of what is not a
// webhook: a URL that is not https or http, holds a password or a
// fragment, a type the feed does not write or one named twice, a cursor
// the tenant's feed did not make, no secret; and a delivery that is not
// one of the outcomes.
func testWebhookValidates(e *eenv) {
	start := e.now()
	good := tenant.NewWebhook{Name: "hook", URL: "https://hooks.example/a", Cursor: start, Sealed: sealedOf(1), Now: at(0)}
	for name, change := range map[string]func(w *tenant.NewWebhook){
		"ftp":      func(w *tenant.NewWebhook) { w.URL = "ftp://hooks.example/" },
		"password": func(w *tenant.NewWebhook) { w.URL = "https://user:pw@hooks.example/" },
		"fragment": func(w *tenant.NewWebhook) { w.URL = "https://hooks.example/#x" },
		"no host":  func(w *tenant.NewWebhook) { w.URL = "https:///path" },
		"port":     func(w *tenant.NewWebhook) { w.URL = "https://hooks.example:0/" },
		"type":     func(w *tenant.NewWebhook) { w.EventTypes = []tenant.EventType{"no_such_type"} },
		"twice": func(w *tenant.NewWebhook) {
			w.EventTypes = []tenant.EventType{tenant.EventJobStep, tenant.EventJobStep}
		},
		"cursor":       func(w *tenant.NewWebhook) { w.Cursor = "not-a-cursor" },
		"empty cursor": func(w *tenant.NewWebhook) { w.Cursor = "" },
		"no secret":    func(w *tenant.NewWebhook) { w.Sealed = nil },
		"name":         func(w *tenant.NewWebhook) { w.Name = "Bad Name" },
	} {
		w := good
		change(&w)
		_, err := e.ev.AddWebhook(e.ctx, w, e.audit(), nil)
		e.wantKind("AddWebhook with a bad "+name, err, fault.Invalid)
	}
	if _, err := e.ev.Webhook(e.ctx, "hook"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused webhook was kept: %v", err)
	}
	e.addWebhook("hook")
	_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: start, Outcome: "lost", Now: at(1)})
	e.wantKind("a delivery of no outcome", err, fault.Invalid)
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: start, Outcome: tenant.WebhookStopped,
		State: tenant.WebhookPaused, Reason: tenant.WebhookReasonGone, Now: at(1)})
	e.wantKind("a stop with a reason of another state", err, fault.Invalid)
}

// testWebhookRotate guards a rotation: the new version must be one more
// than the newest (another is Conflict); the one before signs on for the
// overlap, and stops after it; a second rotation inside an overlap stops
// every version but the two newest at once, so at most two sign; an overlap
// of 0 leaves the new one alone; versions past their time are removed.
func testWebhookRotate(e *eenv) {
	e.addWebhook("hook")
	rotate := func(v int, overlap time.Duration, s int) (tenant.Webhook, error) {
		return e.ev.RotateWebhookSecret(e.ctx, tenant.WebhookRotation{Name: "hook", Version: v, Sealed: sealedOf(v), Overlap: overlap, Now: at(s)}, e.audit(), nil)
	}
	versions := func(s int) []int {
		e.Helper()
		secrets, err := e.ev.WebhookSecrets(e.ctx, "hook", at(s))
		e.ok("WebhookSecrets", err)
		var out []int
		for _, x := range secrets {
			if !bytes.Equal(x.Sealed, sealedOf(x.Version)) {
				e.Errorf("version %d answered other bytes", x.Version)
			}
			out = append(out, x.Version)
		}
		return out
	}
	w, err := rotate(2, time.Hour, 100)
	e.ok("RotateWebhookSecret", err)
	if len(w.Secrets) != 2 || w.Secrets[0].Version != 2 || w.Secrets[1].Version != 1 || !w.Secrets[1].NotAfter.Equal(at(100).Add(time.Hour)) {
		e.Errorf("after a rotation: %+v", w.Secrets)
	}
	if got := versions(160); !slices.Equal(got, []int{2, 1}) {
		e.Errorf("inside the overlap %v sign, want 2 and 1", got)
	}
	if got := versions(100 + 3600); !slices.Equal(got, []int{2}) {
		e.Errorf("at the overlap's end %v sign, want 2 alone", got)
	}
	_, err = rotate(2, time.Hour, 200)
	e.wantKind("a rotation to a version held", err, fault.Conflict)
	_, err = rotate(4, time.Hour, 200)
	e.wantKind("a rotation past the next version", err, fault.Conflict)
	_, err = rotate(3, time.Hour, 600)
	e.ok("RotateWebhookSecret", err)
	if got := versions(601); !slices.Equal(got, []int{3, 2}) {
		e.Errorf("after a second rotation inside an overlap %v sign, want 3 and 2", got)
	}
	w, err = rotate(4, 0, 700)
	e.ok("RotateWebhookSecret", err)
	if got := versions(700); !slices.Equal(got, []int{4}) {
		e.Errorf("after a rotation without overlap %v sign, want 4 alone", got)
	}
	if len(w.Secrets) != 1 || w.Secrets[0].Version != 4 {
		e.Errorf("versions past their time are kept: %+v", w.Secrets)
	}
	_, err = rotate(5, tenant.MaxWebhookOverlap+time.Second, 800)
	e.wantKind("an overlap past seven days", err, fault.Invalid)
}

// testWebhookCursor guards a delivery's writes: a delivered event moves the
// cursor and starts the attempts again; a retry counts a failure, and an
// attempt only when it counts; a write from a cursor the webhook is no
// longer at is Conflict holding ErrWebhookMoved and changes nothing; a pass
// over events the types leave out moves the cursor alone.
func testWebhookCursor(e *eenv) {
	w := e.addWebhook("hook", tenant.EventStorageSpace)
	e.appendAll(e.space("main", 1), e.health("r1", 2), e.space("main", 3))
	page := e.read(w.Cursor, 1, tenant.EventStorageSpace)
	first := page.Events[0]
	got, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
		Code: 503, Phrase: "the endpoint answered an error", Counted: true, NextAttempt: at(20), Now: at(15)})
	e.ok("RecordWebhookDelivery retry", err)
	if got.Attempt != 1 || got.ConsecutiveFailures != 1 || got.LastCode != 503 || !got.NextAttempt.Equal(at(20)) || !got.LastAttempt.Equal(at(15)) {
		e.Errorf("after a counted retry: %+v", got)
	}
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
		Code: 429, Phrase: "the endpoint answered an error", NextAttempt: at(30), Now: at(20)})
	e.ok("RecordWebhookDelivery throttled", err)
	if got.Attempt != 1 || got.ConsecutiveFailures != 2 || got.Cursor != w.Cursor {
		e.Errorf("after a retry that does not count: %+v", got)
	}
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookDelivered,
		To: first.Cursor, Code: 204, Phrase: "delivered", Now: at(31)})
	e.ok("RecordWebhookDelivery delivered", err)
	if got.Cursor != first.Cursor || got.Attempt != 0 || got.ConsecutiveFailures != 0 || !got.NextAttempt.IsZero() || got.LastCode != 204 {
		e.Errorf("after a delivery: %+v", got)
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookDelivered,
		To: first.Cursor, Code: 204, Phrase: "delivered", Now: at(32)})
	if fault.KindOf(err) != fault.Conflict || !errors.Is(err, tenant.ErrWebhookMoved) {
		e.Errorf("a second delivery from the same place: %v, want Conflict holding ErrWebhookMoved", err)
	}
	next := e.read(first.Cursor, 1, tenant.EventStorageSpace).Events[0]
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: first.Cursor, Outcome: tenant.WebhookPassed,
		To: next.Cursor, Now: at(33)})
	e.ok("RecordWebhookDelivery passed", err)
	if got.Cursor != next.Cursor || got.LastCode != 204 || !got.LastAttempt.Equal(at(31)) {
		e.Errorf("a pass changed more than the cursor: %+v", got)
	}
	if e.webhook("hook").Cursor != next.Cursor {
		e.Error("the cursor written is not read back")
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "missing", From: next.Cursor, Outcome: tenant.WebhookPassed,
		To: next.Cursor, Now: at(34)})
	e.wantKind("a delivery of a webhook not there", err, fault.NotFound)
}

// testWebhookStops guards the stops a delivery writes: paused when the
// schedule ran out, disabled on 410 Gone, expired with no attempt, each
// with a webhook_health event in its transaction; a stopped webhook takes
// no more delivery writes; a new history empties the cursor.
func testWebhookStops(e *eenv) {
	w := e.addWebhook("hook")
	after := e.now()
	got, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookStopped,
		State: tenant.WebhookPaused, Reason: tenant.WebhookReasonAttemptsRanOut, Code: 500, Phrase: "the endpoint answered an error", Now: at(5)})
	e.ok("RecordWebhookDelivery stopped", err)
	if got.State != tenant.WebhookPaused || got.Reason != tenant.WebhookReasonAttemptsRanOut || got.ConsecutiveFailures != 1 || got.LastCode != 500 {
		e.Errorf("after the schedule ran out: %+v", got)
	}
	h := e.healthEvents(after)
	if len(h) != 1 || h[0].Webhook != "hook" || h[0].State != tenant.WebhookPaused || h[0].Reason != tenant.WebhookReasonAttemptsRanOut || h[0].LastCode != 500 {
		e.Errorf("health events %+v, want one paused", h)
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
		NextAttempt: at(9), Now: at(6)})
	if !errors.Is(err, tenant.ErrWebhookMoved) {
		e.Errorf("a delivery write on a paused webhook: %v, want ErrWebhookMoved", err)
	}
	gone := e.addWebhook("gone")
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "gone", From: gone.Cursor, Outcome: tenant.WebhookStopped,
		State: tenant.WebhookDisabled, Reason: tenant.WebhookReasonGone, Code: 410, Phrase: "the endpoint answered 410 Gone", Now: at(7)})
	e.ok("RecordWebhookDelivery gone", err)
	if got.State != tenant.WebhookDisabled || got.Reason != tenant.WebhookReasonGone {
		e.Errorf("after 410: %+v", got)
	}
	old := e.addWebhook("old")
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "old", From: old.Cursor, Outcome: tenant.WebhookStopped,
		State: tenant.WebhookExpired, Reason: tenant.WebhookReasonCursorExpired, Now: at(8)})
	e.ok("RecordWebhookDelivery expired", err)
	if got.State != tenant.WebhookExpired || got.ConsecutiveFailures != 0 || !got.LastAttempt.IsZero() {
		e.Errorf("an expiry with no attempt: %+v", got)
	}
	if n := len(e.healthEvents(after)); n != 3 {
		e.Errorf("%d health events, want 3", n)
	}
	fresh := e.addWebhook("fresh")
	history := "0123456789abcdef0123456789abcdef"
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "fresh", From: fresh.Cursor, Outcome: tenant.WebhookRestarted,
		History: history, Now: at(9)})
	e.ok("RecordWebhookDelivery restarted", err)
	if got.Cursor != "" || got.History != history || got.State != tenant.WebhookActive {
		e.Errorf("after a new history: %+v", got)
	}
}

// testWebhookPauseResume guards a person's pause and resume: a pause stops
// an active webhook with a health event, and one not active is answered as
// it stands with no event; a resume starts it again with its attempts
// cleared; an expired webhook resumes only from now; a resume from now
// moves its place to the cursor given.
func testWebhookPauseResume(e *eenv) {
	w := e.addWebhook("hook")
	after := e.now()
	got, err := e.ev.PauseWebhook(e.ctx, "hook", at(1), e.audit(), nil)
	e.ok("PauseWebhook", err)
	if got.State != tenant.WebhookPaused || got.Reason != tenant.WebhookReasonRequested {
		e.Errorf("after a pause: %+v", got)
	}
	_, err = e.ev.PauseWebhook(e.ctx, "hook", at(2), e.audit(), nil)
	e.ok("PauseWebhook again", err)
	if n := len(e.healthEvents(after)); n != 1 {
		e.Errorf("%d health events after two pauses, want 1", n)
	}
	got, err = e.ev.ResumeWebhook(e.ctx, "hook", "", at(3), e.audit(), nil)
	e.ok("ResumeWebhook", err)
	if got.State != tenant.WebhookActive || got.Reason != "" || got.Cursor != w.Cursor || got.Attempt != 0 {
		e.Errorf("after a resume: %+v", got)
	}
	if h := e.healthEvents(after); len(h) != 2 || h[1].State != tenant.WebhookActive {
		e.Errorf("health events %+v, want the pause and the resume", h)
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookStopped,
		State: tenant.WebhookExpired, Reason: tenant.WebhookReasonCursorExpired, Now: at(4)})
	e.ok("RecordWebhookDelivery expired", err)
	_, err = e.ev.ResumeWebhook(e.ctx, "hook", "", at(5), e.audit(), nil)
	e.wantKind("a resume of an expired webhook at its place", err, fault.Precondition)
	e.appendAll(e.space("main", 6))
	now := e.now()
	got, err = e.ev.ResumeWebhook(e.ctx, "hook", now, at(7), e.audit(), nil)
	e.ok("ResumeWebhook from now", err)
	if got.State != tenant.WebhookActive || got.Cursor != now {
		e.Errorf("after a resume from now: %+v", got)
	}
	_, err = e.ev.ResumeWebhook(e.ctx, "hook", "not-a-cursor", at(8), e.audit(), nil)
	e.wantKind("a resume from a cursor not the feed's", err, fault.Invalid)
	_, err = e.ev.PauseWebhook(e.ctx, "missing", at(9), e.audit(), nil)
	e.wantKind("a pause of a webhook not there", err, fault.NotFound)
}

// testWebhookSkip guards a skip: from a place the webhook is not at it is a
// precondition failure; otherwise the cursor moves to the event skipped,
// its attempts and failures start again, and the audit entry names the
// event's type.
func testWebhookSkip(e *eenv) {
	w := e.addWebhook("hook")
	e.appendAll(e.space("main", 1), e.space("main", 2))
	events, _ := e.readAll(w.Cursor, 10)
	_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
		Code: 400, Phrase: "the endpoint answered an error", Counted: true, NextAttempt: at(10), Now: at(3)})
	e.ok("RecordWebhookDelivery", err)
	_, err = e.ev.SkipWebhookEvent(e.ctx, "hook", events[0].Cursor, events[1].Cursor, events[1].Type, at(4), e.audit(), nil)
	e.wantKind("a skip from a place the webhook is not at", err, fault.Precondition)
	got, err := e.ev.SkipWebhookEvent(e.ctx, "hook", w.Cursor, events[0].Cursor, events[0].Type, at(4), e.audit(), nil)
	e.ok("SkipWebhookEvent", err)
	if got.Cursor != events[0].Cursor || got.Attempt != 0 || got.ConsecutiveFailures != 0 || !got.NextAttempt.IsZero() || got.State != tenant.WebhookActive {
		e.Errorf("after a skip: %+v", got)
	}
	found := false
	for _, a := range e.allAudit(master.AuditFilter{}) {
		found = found || a.Details[tenant.DetailWebhookSkipped] == string(tenant.EventStorageSpace)
	}
	if !found {
		e.Error("no audit entry names the event skipped")
	}
}

// testWebhookHistoryFollowsCursor guards the history a delivery writes: a
// webhook restarted into one history, whose first event read from the
// empty cursor is of the feed's history now, holds the feed's history once
// that event is delivered (and once a pass moves it), so a skip from its
// place is taken, not refused for ever as a place that moved.
func testWebhookHistoryFollowsCursor(e *eenv) {
	w := e.addWebhook("hook")
	feed := w.History
	stale := "0123456789abcdef0123456789abcdef"
	e.appendAll(e.space("main", 1), e.space("main", 2), e.space("main", 3))
	events, _ := e.readAll(w.Cursor, 10)
	_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRestarted,
		History: stale, Now: at(1)})
	e.ok("RecordWebhookDelivery restarted", err)
	got, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: "", Outcome: tenant.WebhookDelivered,
		To: events[0].Cursor, Code: 204, Phrase: "delivered", Now: at(2)})
	e.ok("RecordWebhookDelivery delivered", err)
	if got.Cursor != events[0].Cursor || got.History != feed {
		e.Errorf("after a delivery in the feed's history: cursor %q history %q, want history %q", got.Cursor, got.History, feed)
	}
	got, err = e.ev.SkipWebhookEvent(e.ctx, "hook", events[0].Cursor, events[1].Cursor, events[1].Type, at(3), e.audit(), nil)
	e.ok("SkipWebhookEvent after the delivery", err)
	if got.Cursor != events[1].Cursor || got.History != feed {
		e.Errorf("after the skip: %+v", got)
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: events[1].Cursor, Outcome: tenant.WebhookRestarted,
		History: stale, Now: at(4)})
	e.ok("RecordWebhookDelivery restarted", err)
	got, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: "", Outcome: tenant.WebhookPassed,
		To: events[2].Cursor, Now: at(5)})
	e.ok("RecordWebhookDelivery passed", err)
	if got.History != feed {
		e.Errorf("after a pass in the feed's history: history %q, want %q", got.History, feed)
	}
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: events[2].Cursor, Outcome: tenant.WebhookPassed,
		To: "not-a-cursor", Now: at(6)})
	e.wantKind("a pass to a cursor not the feed's", err, fault.Invalid)
}

// testWebhookURLChangeClearsRetry guards a change of URL: the retry time
// set by the old endpoint's failure is cleared, so the new endpoint is
// tried at once; a change of types alone keeps it.
func testWebhookURLChangeClearsRetry(e *eenv) {
	w := e.addWebhook("hook")
	_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
		Code: 503, Phrase: "the endpoint answered an error", Counted: true, NextAttempt: at(3600), Now: at(1)})
	e.ok("RecordWebhookDelivery retry", err)
	got, err := e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "hook", Fields: []tenant.WebhookField{tenant.WebhookFieldEventTypes},
		EventTypes: []tenant.EventType{tenant.EventJobStep}, Now: at(2)}, e.audit(), nil)
	e.ok("SetWebhook types", err)
	if !got.NextAttempt.Equal(at(3600)) {
		e.Errorf("a change of types alone moved the retry: %v", got.NextAttempt)
	}
	got, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "hook", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
		URL: "https://other.example/hook", Now: at(3)}, e.audit(), nil)
	e.ok("SetWebhook URL", err)
	if !got.NextAttempt.IsZero() || got.Attempt != 1 || got.Cursor != w.Cursor {
		e.Errorf("after a change of URL: next attempt %v, attempt %d, cursor %q; want no next attempt, the attempt kept, the place kept",
			got.NextAttempt, got.Attempt, got.Cursor)
	}
}

// testWebhookChangeRemove guards a change and a removal: a change sets the
// fields it names and keeps the place in the feed; a removal takes the
// webhook and its secrets, and a name removed can be used again.
func testWebhookChangeRemove(e *eenv) {
	w := e.addWebhook("hook", tenant.EventJobStep)
	got, err := e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "hook", Fields: []tenant.WebhookField{tenant.WebhookFieldEventTypes},
		Now: at(5)}, e.audit(), nil)
	e.ok("SetWebhook", err)
	if len(got.EventTypes) != 0 || got.URL != w.URL || got.Cursor != w.Cursor || !got.Updated.Equal(at(5)) {
		e.Errorf("after a change of types to every type: %+v", got)
	}
	got, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "hook", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
		URL: "http://hooks.example:8080/new", Now: at(6)}, e.audit(), nil)
	e.ok("SetWebhook", err)
	if got.URL != "http://hooks.example:8080/new" {
		e.Errorf("after a change of URL: %+v", got)
	}
	_, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "hook", Now: at(7)}, e.audit(), nil)
	e.wantKind("a change of no field", err, fault.Invalid)
	removed, err := e.ev.RemoveWebhook(e.ctx, "hook", e.audit(), nil)
	e.ok("RemoveWebhook", err)
	if removed.URL != got.URL {
		e.Errorf("the removal answered %+v", removed)
	}
	_, err = e.ev.WebhookSecrets(e.ctx, "hook", at(8))
	e.wantKind("the secrets of a webhook removed", err, fault.NotFound)
	_, err = e.ev.RemoveWebhook(e.ctx, "hook", e.audit(), nil)
	e.wantKind("a removal of a webhook not there", err, fault.NotFound)
	again := e.addWebhook("hook")
	if len(again.Secrets) != 1 || again.Secrets[0].Version != 1 {
		e.Errorf("a name used again starts at secret version 1: %+v", again.Secrets)
	}
}

// testWebhookOneAdvance guards the cursor's one conditional write across
// two instances, as two processes would deliver one webhook: of writes from
// one place at once, exactly one moves it, and every other is Conflict
// holding ErrWebhookMoved.
func testWebhookOneAdvance(e *eenv, second EventStore) {
	w := e.addWebhook("hook")
	e.appendAll(e.space("main", 1))
	ev := e.read(w.Cursor, 1).Events[0]
	stores := []EventStore{e.ev, second, e.ev, second, e.ev, second}
	var wg sync.WaitGroup
	errs := make([]error, len(stores))
	for i, s := range stores {
		wg.Go(func() {
			_, errs[i] = s.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookDelivered,
				To: ev.Cursor, Code: 200, Phrase: "delivered", Now: at(2 + i)})
		})
	}
	wg.Wait()
	moved := 0
	for _, err := range errs {
		switch {
		case err == nil:
			moved++
		case !errors.Is(err, tenant.ErrWebhookMoved):
			e.Errorf("a write that lost: %v, want ErrWebhookMoved", err)
		}
	}
	if moved != 1 {
		e.Errorf("%d writes moved the webhook from one place, want exactly 1", moved)
	}
	if got := e.webhook("hook"); got.Cursor != ev.Cursor {
		e.Errorf("the webhook is at %q, want the event's cursor", got.Cursor)
	}
}
