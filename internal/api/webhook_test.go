// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// webhookDestinations is webhook.destinations in these tests.
const webhookDestinations = "hooks.lab.example ports=443,8443\n10.20.0.0/24"

// fakeWebhooks stands for the part of the server that delivers webhooks:
// it counts the changes it is told of and answers a test as set.
type fakeWebhooks struct {
	mu      sync.Mutex
	changed []string
	result  api.WebhookTestResult
	err     error
	// candidates are the webhooks not saved a test delivery was made to,
	// and fresh whether each was signed with a secret made for it alone.
	candidates []tenant.Webhook
	fresh      []bool
}

// TestCandidate implements api.WebhookDeliveries: it records the webhook
// not saved and answers as set.
func (f *fakeWebhooks) TestCandidate(_ context.Context, _ string, w tenant.Webhook, fresh bool) (api.WebhookTestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.candidates = append(f.candidates, w)
	f.fresh = append(f.fresh, fresh)
	return f.result, f.err
}

// WebhooksChanged implements api.WebhookDeliveries.
func (f *fakeWebhooks) WebhooksChanged(tenantName string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed = append(f.changed, tenantName)
}

// TestWebhook implements api.WebhookDeliveries.
func (f *fakeWebhooks) TestWebhook(context.Context, string, string) (api.WebhookTestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result, f.err
}

// changes returns how many changes it was told of.
func (f *fakeWebhooks) changes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.changed)
}

// webhookFixture is the place fixture with webhook.destinations set, a
// masked key with admin on lab1, and the fake delivery.
type webhookFixture struct {
	*placeFixture
	masked caller
	hooks  *fakeWebhooks
}

// newWebhookFixture returns the webhook fixture.
func newWebhookFixture(t *testing.T) *webhookFixture {
	t.Helper()
	f := &webhookFixture{placeFixture: newPlaceFixture(t), hooks: &fakeWebhooks{}}
	f.setSetting(installation(), settings.WebhookDestinations, webhookDestinations)
	f.masked, _ = f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	api.SetWebhooks(f.handlers, f.hooks)
	return f
}

// createWebhook is a call of CreateWebhook.
func createWebhook(tenantName, name, url string, types ...v1.EventType) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: tenantName, Name: name, Url: url, EventTypes: types})
	}
}

// getWebhook is a call of GetWebhook on lab1.
func getWebhook(name string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.webhooks.GetWebhook, &v1.GetWebhookRequest{Tenant: "lab1", Name: name})
	}
}

// added makes a webhook on lab1 as its admin and returns it and its secret.
func (f *webhookFixture) added(t *testing.T, name string, types ...v1.EventType) (*v1.Webhook, string) {
	t.Helper()
	o := createWebhook("lab1", name, "https://hooks.lab.example/in/"+name, types...)(f.as(f.lab1Admin))
	if o.err != nil {
		t.Fatalf("CreateWebhook %s: %v", name, o.err)
	}
	r := o.res.(*v1.CreateWebhookResponse)
	return r.GetWebhook(), r.GetSecret()
}

// noWebhookSecretInLogs fails the test when a secret's text, or its
// base64, is in any entry of lab1's or the installation's log.
func (f *webhookFixture) noWebhookSecretInLogs(t *testing.T, secrets ...string) {
	t.Helper()
	for name, log := range map[string][]master.AuditEntry{"lab1": f.tenantLog("lab1"), "installation": f.masterLog()} {
		text := fmt.Sprintf("%+v", log)
		for _, s := range secrets {
			if s == "" || strings.Contains(text, s) || strings.Contains(text, strings.TrimPrefix(s, secret.WebhookSecretPrefix)) {
				t.Errorf("a webhook secret is in the %s's audit log", name)
			}
		}
	}
}

// testCreateWebhook guards CreateWebhook: admin on the tenant only and
// never a masked key; each rule of a webhook's fields; the installation's
// destinations and plain http as preconditions; the secret answered once,
// sealed for the webhook's row and version 1, never logged; a name taken;
// the entry with the URL (its path and query as a digest) and the types.
func testCreateWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	f.downTenant("down")
	ok := createWebhook("lab1", "platform", "https://hooks.lab.example/in?token=abc", v1.EventType_EVENT_TYPE_STUDY_SETTLED)
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: ok, code: connect.CodeUnauthenticated},
		{name: "no grant", as: f.noGrant, call: ok, code: connect.CodePermissionDenied},
		{name: "reader", as: f.lab1Reader, call: ok, code: connect.CodePermissionDenied},
		{name: "operator", as: f.lab1Operator, call: ok, code: connect.CodePermissionDenied},
		{name: "admin of another tenant", as: f.lab2Admin, call: ok, code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: ok, code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "no such tenant, may list", as: local, call: createWebhook("nolab", "platform", "https://hooks.lab.example/in"), code: connect.CodeNotFound},
		{name: "a bad name", as: f.lab1Admin, call: createWebhook("lab1", "Platform", "https://hooks.lab.example/in"), code: connect.CodeInvalidArgument, msg: "name",
			audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "no URL", as: f.lab1Admin, call: createWebhook("lab1", "platform", ""), code: connect.CodeInvalidArgument, msg: "url"},
		{name: "a URL with a password", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://u:p@hooks.lab.example/"), code: connect.CodeInvalidArgument, msg: "url"},
		{name: "a URL with a fragment", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://hooks.lab.example/#x"), code: connect.CodeInvalidArgument, msg: "url"},
		{name: "an ftp URL", as: f.lab1Admin, call: createWebhook("lab1", "platform", "ftp://hooks.lab.example/"), code: connect.CodeInvalidArgument, msg: "url"},
		{name: "an unspecified type", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://hooks.lab.example/", v1.EventType_EVENT_TYPE_UNSPECIFIED), code: connect.CodeInvalidArgument, msg: "event_types"},
		{name: "a type twice", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://hooks.lab.example/", v1.EventType_EVENT_TYPE_JOB_STEP, v1.EventType_EVENT_TYPE_JOB_STEP), code: connect.CodeInvalidArgument, msg: "once"},
		{name: "a host not listed", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://elsewhere.example/"), code: connect.CodeFailedPrecondition, msg: "webhook.destinations"},
		{name: "a port not listed", as: f.lab1Admin, call: createWebhook("lab1", "platform", "https://hooks.lab.example:9443/"), code: connect.CodeFailedPrecondition, msg: "port"},
		{name: "the metadata address", as: f.lab1Admin, call: createWebhook("lab1", "platform", "http://169.254.169.254/"), code: connect.CodeFailedPrecondition},
		{name: "plain http while not allowed", as: f.lab1Admin, call: createWebhook("lab1", "platform", "http://10.20.0.5/in"), code: connect.CodeFailedPrecondition, msg: "plain http"},
		{name: "a tenant not ready", as: local, call: createWebhook("down", "platform", "https://hooks.lab.example/"), code: connect.CodeUnavailable, audit: inMasterRerouted("down")},
		{name: "made", as: f.lab1Admin, call: ok,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", tenant: "lab1",
				details: map[string]string{"url": tenant.WebhookAuditURL("https://hooks.lab.example/in?token=abc"), "event_types": "study_settled"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.CreateWebhookResponse)
				w := r.GetWebhook()
				if w.GetState() != v1.WebhookState_WEBHOOK_STATE_ACTIVE || w.GetCursor() == "" || w.GetHistory() == "" || len(w.GetSecretVersions()) != 1 ||
					w.GetSecretVersions()[0].GetVersion() != 1 || w.GetCreateTime() == nil || len(w.GetEventTypes()) != 1 {
					t.Errorf("the webhook made: %v", w)
				}
				s, err := secret.ParseWebhookSecret(r.GetSecret())
				if err != nil || len(s.Bytes()) != secret.WebhookSecretSize {
					t.Fatalf("the secret answered: %v", err)
				}
				sealed, err := f.pipelineOf("lab1").WebhookSecrets(ctx, "platform", f.now())
				if err != nil || len(sealed) != 1 {
					t.Fatalf("the sealed secrets: %v, %v", sealed, err)
				}
				opened, err := place.OpenWebhookSecret(f.keys, f.tenantID("lab1"), "platform", 1, sealed[0].Sealed)
				if err != nil || string(opened.Bytes()) != string(s.Bytes()) {
					t.Errorf("the sealed secret opens to another: %v", err)
				}
				if _, err := place.OpenWebhookSecret(f.keys, f.tenantID("lab1"), "other", 1, sealed[0].Sealed); fault.KindOf(err) != fault.Internal {
					t.Error("the secret opens for another webhook's row")
				}
				f.noWebhookSecretInLogs(t, r.GetSecret())
			}},
		{name: "a name taken", as: f.lab1Admin, call: ok, code: connect.CodeAlreadyExists},
	})
	if f.hooks.changes() != 1 {
		t.Errorf("the delivery was told of %d changes, want 1", f.hooks.changes())
	}
	f.setSetting(installation(), settings.WebhookAllowPlainHTTP, "true")
	f.run(t, []tcase{{name: "plain http, allowed", as: f.lab1Admin, call: createWebhook("lab1", "plain", "http://10.20.0.5/in")}})
}

// testWebhookSettingsTakenAway guards the settings of where webhooks may
// deliver: a value that would take away where a webhook of a tenant
// delivers, or plain http one uses, is refused until the webhook is changed
// or removed, as for senders; so is a line of a webhook's host name that
// loses private-address, since the name may resolve to such an address.
func testWebhookSettingsTakenAway(t *testing.T, f *webhookFixture) {
	t.Helper()
	f.setSetting(installation(), settings.WebhookAllowPlainHTTP, "true")
	f.run(t, []tcase{{name: "plain http, allowed", as: f.lab1Admin, call: createWebhook("lab1", "plain", "http://10.20.0.5/in")}})
	set := func(name, value string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: installation(), Value: value}})
		}
	}
	f.run(t, []tcase{
		{name: "plain http taken away", as: local, call: set(settings.WebhookAllowPlainHTTP, "false"), code: connect.CodeFailedPrecondition, msg: "plain http"},
		{name: "a destination taken away", as: local, call: set(settings.WebhookDestinations, "10.20.0.0/24"), code: connect.CodeFailedPrecondition, msg: "webhook platform"},
		{name: "a destination kept", as: local, call: set(settings.WebhookDestinations, webhookDestinations+"\nmore.example")},
		{name: "private addresses let in", as: local, call: set(settings.WebhookDestinations, "hooks.lab.example ports=443,8443 private-address\n10.20.0.0/24")},
		{name: "private addresses taken away", as: local, call: set(settings.WebhookDestinations, webhookDestinations), code: connect.CodeFailedPrecondition, msg: "private"},
	})
}

// testGetWebhook guards GetWebhook: reader on the tenant and up, a webhook
// not there, a bad name, and a secret that is never answered; the whole URL
// is answered only to the tenant's admin whose key is not masked, a reader
// and a masked admin getting its scheme, host and port, since a platform's
// token may be in its path or query.
func testGetWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	_, sec := f.added(t, "platform")
	urlIs := func(want string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			if got := o.res.(*v1.GetWebhookResponse).GetWebhook().GetUrl(); got != want {
				t.Errorf("answered the URL %q, want %q", got, want)
			}
		}
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: getWebhook("platform"), code: connect.CodeUnauthenticated},
		{name: "no grant", as: f.noGrant, call: getWebhook("platform"), code: connect.CodePermissionDenied},
		{name: "a bad name", as: f.lab1Reader, call: getWebhook("Platform"), code: connect.CodeInvalidArgument, msg: "name"},
		{name: "no such webhook", as: f.lab1Reader, call: getWebhook("none"), code: connect.CodeNotFound, msg: "no webhook with this name"},
		{name: "reader", as: f.lab1Reader, call: getWebhook("platform"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform"},
			check: func(t *testing.T, o outcome) {
				text := prototext.Format(o.res)
				if strings.Contains(text, sec) || strings.Contains(text, strings.TrimPrefix(sec, secret.WebhookSecretPrefix)) {
					t.Error("the secret is in the answer")
				}
				if w := o.res.(*v1.GetWebhookResponse).GetWebhook(); w.GetName() != "platform" || w.GetUrl() != "https://hooks.lab.example" {
					t.Errorf("%v", w)
				}
			}},
		{name: "a masked key reads", as: f.masked, call: getWebhook("platform"), check: urlIs("https://hooks.lab.example")},
		{name: "the tenant's admin reads", as: f.lab1Admin, call: getWebhook("platform"), check: urlIs("https://hooks.lab.example/in/platform")},
		{name: "the local operator reads", as: local, call: getWebhook("platform"), check: urlIs("https://hooks.lab.example/in/platform")},
	})
}

// testListWebhooks guards ListWebhooks: reader on the tenant, the order by
// name, paging, and no secret.
func testListWebhooks(t *testing.T) {
	f := newWebhookFixture(t)
	f.added(t, "c-hook")
	f.added(t, "a-hook")
	f.added(t, "b-hook")
	list := func(size int32, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.ListWebhooks, &v1.ListWebhooksRequest{Tenant: "lab1", PageSize: size, PageToken: token})
		}
	}
	var token string
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: list(0, ""), code: connect.CodePermissionDenied},
		{name: "a bad page size", as: f.lab1Reader, call: list(1001, ""), code: connect.CodeInvalidArgument},
		{name: "first page", as: f.lab1Reader, call: list(2, ""), audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListWebhooksResponse)
			if len(r.GetWebhooks()) != 2 || r.GetWebhooks()[0].GetName() != "a-hook" || r.GetNextPageToken() == "" {
				t.Fatalf("%v", r)
			}
			token = r.GetNextPageToken()
		}},
	})
	f.run(t, []tcase{{name: "second page", as: f.lab1Reader, call: list(2, token), check: func(t *testing.T, o outcome) {
		r := o.res.(*v1.ListWebhooksResponse)
		if len(r.GetWebhooks()) != 1 || r.GetWebhooks()[0].GetName() != "c-hook" || r.GetNextPageToken() != "" {
			t.Errorf("%v", r)
		}
	}}})
}

// testUpdateWebhook guards UpdateWebhook: admin and never a masked key;
// the mask's rules; the destinations checked for a new URL; the place in
// the feed kept; the entry with the URL and types before and after, a URL's
// path and query only as their keyed digest, since a token may be in either
// (TestWebhookURLDigestIsKeyed checks the digest's value).
func testUpdateWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	before, _ := f.added(t, "platform", v1.EventType_EVENT_TYPE_JOB_STEP)
	update := func(w *v1.Webhook, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: w, UpdateMask: mask(paths...)})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: update(&v1.Webhook{Name: "platform"}, "event_types"), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: update(&v1.Webhook{Name: "platform"}, "event_types"), code: connect.CodePermissionDenied},
		{name: "no webhook", as: f.lab1Admin, call: update(nil, "url"), code: connect.CodeInvalidArgument, msg: "webhook"},
		{name: "no mask", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform"}), code: connect.CodeInvalidArgument, msg: "update_mask"},
		{name: "a read-only path", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform"}, "cursor"), code: connect.CodeInvalidArgument, msg: "cursor"},
		{name: "a URL not listed", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform", Url: "https://elsewhere.example/"}, "url"), code: connect.CodeFailedPrecondition},
		{name: "no such webhook", as: f.lab1Admin, call: update(&v1.Webhook{Name: "none"}, "event_types"), code: connect.CodeNotFound},
		{name: "changed", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform", Url: "https://hooks.lab.example:8443/new"}, "url", "event_types"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{
				"url": tenant.WebhookAuditURL("https://hooks.lab.example:8443/new"), "event_types": "", "url_before": "*",
				"url_after": "*", "event_types_before": "EVENT_TYPE_JOB_STEP", "event_types_after": ""}},
			check: func(t *testing.T, o outcome) {
				w := o.res.(*v1.UpdateWebhookResponse).GetWebhook()
				if w.GetUrl() != "https://hooks.lab.example:8443/new" || len(w.GetEventTypes()) != 0 || w.GetCursor() != before.GetCursor() {
					t.Errorf("%v", w)
				}
			}},
		{name: "a URL with a token in its query", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform", Url: "https://hooks.lab.example:8443/tok?token=tok-in-query-77"}, "url"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{
				"url_before": "*", "url_after": "*"}}},
		{name: "a URL with a token in its path", as: f.lab1Admin, call: update(&v1.Webhook{Name: "platform", Url: "https://hooks.lab.example/services/T0/B0/tok-in-path-88"}, "url")},
	})
	for _, en := range f.tenantLog("lab1") {
		text := strings.Join(mapValues(en.Details), " ")
		if strings.Contains(text, "tok-in-query-77") || strings.Contains(text, "tok-in-path-88") {
			t.Errorf("an entry holds a URL's query or path: %v", en.Details)
		}
	}
	testWebhookSettingsTakenAway(t, f)
}

// testDeleteWebhook guards DeleteWebhook: admin and never a masked key, a
// webhook not there, and its secrets gone with it.
func testDeleteWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	f.added(t, "platform")
	del := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.DeleteWebhook, &v1.DeleteWebhookRequest{Tenant: "lab1", Name: name})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: del("platform"), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: del("platform"), code: connect.CodePermissionDenied},
		{name: "removed", as: f.lab1Admin, call: del("platform"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform"}},
		{name: "again", as: f.lab1Admin, call: del("platform"), code: connect.CodeNotFound, msg: "no webhook"},
	})
	if _, err := f.pipelineOf("lab1").WebhookSecrets(ctx, "platform", f.now()); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the secrets of a removed webhook: %v", err)
	}
}

// testRotateWebhookSecret guards RotateWebhookSecret: admin and never a
// masked key; the overlap's bounds; the next version sealed for its row and
// answered once, the one before signing for the overlap; nothing logged.
func testRotateWebhookSecret(t *testing.T) {
	f := newWebhookFixture(t)
	_, first := f.added(t, "platform")
	rotate := func(overlap *durationpb.Duration) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.RotateWebhookSecret, &v1.RotateWebhookSecretRequest{Tenant: "lab1", Name: "platform", Overlap: overlap})
		}
	}
	var second string
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: rotate(nil), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: rotate(nil), code: connect.CodePermissionDenied},
		{name: "an overlap past seven days", as: f.lab1Admin, call: rotate(durationpb.New(8 * 24 * time.Hour)), code: connect.CodeInvalidArgument, msg: "overlap"},
		{name: "an overlap in fractions", as: f.lab1Admin, call: rotate(durationpb.New(1500 * time.Millisecond)), code: connect.CodeInvalidArgument, msg: "overlap"},
		{name: "rotated", as: f.lab1Admin, call: rotate(durationpb.New(time.Hour)),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{"secret_version": "2"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.RotateWebhookSecretResponse)
				second = r.GetSecret()
				vs := r.GetWebhook().GetSecretVersions()
				if second == "" || second == first || len(vs) != 2 || vs[0].GetVersion() != 2 || vs[1].GetNotAfterTime() == nil {
					t.Errorf("%v", r.GetWebhook())
				}
			}},
	})
	sealed, err := f.pipelineOf("lab1").WebhookSecrets(ctx, "platform", f.now())
	if err != nil || len(sealed) != 2 || sealed[0].Version != 2 {
		t.Fatalf("the secrets that sign: %v, %v", sealed, err)
	}
	opened, err := place.OpenWebhookSecret(f.keys, f.tenantID("lab1"), "platform", 2, sealed[0].Sealed)
	if err != nil || opened.Text() != second {
		t.Errorf("version 2 does not open to the secret answered: %v", err)
	}
	f.noWebhookSecretInLogs(t, first, second)
}

// testPauseWebhook guards PauseWebhook: admin and never a masked key, a
// webhook not there, and the state and event of a pause.
func testPauseWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	f.added(t, "platform")
	pause := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.PauseWebhook, &v1.PauseWebhookRequest{Tenant: "lab1", Name: name})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: pause("platform"), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: pause("platform"), code: connect.CodePermissionDenied},
		{name: "no such webhook", as: f.lab1Admin, call: pause("none"), code: connect.CodeNotFound},
		{name: "paused", as: f.lab1Admin, call: pause("platform"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform"},
			check: func(t *testing.T, o outcome) {
				w := o.res.(*v1.PauseWebhookResponse).GetWebhook()
				if w.GetState() != v1.WebhookState_WEBHOOK_STATE_PAUSED || w.GetReason() != v1.WebhookReason_WEBHOOK_REASON_REQUESTED {
					t.Errorf("%v", w)
				}
			}},
		{name: "paused again", as: f.lab1Admin, call: pause("platform")},
	})
}

// testResumeWebhook guards ResumeWebhook: admin and never a masked key; a
// resume at the place kept, and one from now, which moves the place.
func testResumeWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	before, _ := f.added(t, "platform")
	f.added(t, "other")
	resume := func(fromNow bool) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.ResumeWebhook, &v1.ResumeWebhookRequest{Tenant: "lab1", Name: "platform", FromNow: fromNow})
		}
	}
	if o := call(f.as(f.lab1Admin).webhooks.PauseWebhook, &v1.PauseWebhookRequest{Tenant: "lab1", Name: "platform"}); o.err != nil {
		t.Fatal(o.err)
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: resume(false), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: resume(false), code: connect.CodePermissionDenied},
		{name: "resumed at its place", as: f.lab1Admin, call: resume(false),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{"from_now": "false"}},
			check: func(t *testing.T, o outcome) {
				w := o.res.(*v1.ResumeWebhookResponse).GetWebhook()
				if w.GetState() != v1.WebhookState_WEBHOOK_STATE_ACTIVE || w.GetCursor() != before.GetCursor() {
					t.Errorf("%v", w)
				}
			}},
		{name: "resumed from now", as: f.lab1Admin, call: resume(true), check: func(t *testing.T, o outcome) {
			// The pause and the resume wrote health events after its place.
			if w := o.res.(*v1.ResumeWebhookResponse).GetWebhook(); w.GetCursor() == before.GetCursor() {
				t.Errorf("a resume from now kept the place: %v", w)
			}
		}},
	})
}

// testSkipWebhookEvent guards SkipWebhookEvent: admin and never a masked
// key; a cursor required and equal to the webhook's place; nothing to skip;
// and a skip that moves past exactly the next event, naming its type.
func testSkipWebhookEvent(t *testing.T) {
	f := newWebhookFixture(t)
	// The webhook asks for health events only: its own creation writes a
	// configuration change after its place, which it does not take.
	w, _ := f.added(t, "platform", v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH)
	skip := func(cursor string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.SkipWebhookEvent, &v1.SkipWebhookEventRequest{Tenant: "lab1", Name: "platform", Cursor: cursor})
		}
	}
	f.run(t, []tcase{
		{name: "nothing to skip", as: f.lab1Admin, call: skip(w.GetCursor()), code: connect.CodeFailedPrecondition, msg: "nothing to skip"},
	})
	// Another webhook's pause writes an event after this one's place.
	f.added(t, "other")
	if o := call(f.as(f.lab1Admin).webhooks.PauseWebhook, &v1.PauseWebhookRequest{Tenant: "lab1", Name: "other"}); o.err != nil {
		t.Fatal(o.err)
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: skip(w.GetCursor()), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: skip(w.GetCursor()), code: connect.CodePermissionDenied},
		{name: "no cursor", as: f.lab1Admin, call: skip(""), code: connect.CodeInvalidArgument, msg: "cursor"},
		{name: "another cursor", as: f.lab1Admin, call: skip("elsewhere"), code: connect.CodeFailedPrecondition, msg: "moved"},
		{name: "skipped", as: f.lab1Admin, call: skip(w.GetCursor()),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{tenant.DetailWebhookSkipped: "webhook_health"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.SkipWebhookEventResponse)
				if r.GetSkippedType() != v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH || r.GetWebhook().GetCursor() != r.GetSkippedCursor() || r.GetSkippedCursor() == w.GetCursor() {
					t.Errorf("%v", r)
				}
			}},
	})
}

// testTestWebhook guards TestWebhook: admin and never a masked key; a
// webhook not there; the delivery's answer as the part of the server that
// delivers gives it; and unavailable from a server that delivers none.
func testTestWebhook(t *testing.T) {
	f := newWebhookFixture(t)
	f.added(t, "platform")
	f.hooks.result = api.WebhookTestResult{ID: "evt_abc", Code: 204, Phrase: "delivered", Delivered: true, Duration: 30 * time.Millisecond}
	test := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.TestWebhook, &v1.TestWebhookRequest{Tenant: "lab1", Name: name})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: test("platform"), code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: test("platform"), code: connect.CodePermissionDenied},
		{name: "no such webhook", as: f.lab1Admin, call: test("none"), code: connect.CodeNotFound},
		{name: "delivered", as: f.lab1Admin, call: test("platform"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform", details: map[string]string{"delivered": "true"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.TestWebhookResponse)
				if !r.GetDelivered() || r.GetCode() != 204 || r.GetPhrase() != "delivered" || r.GetWebhookId() != "evt_abc" {
					t.Errorf("%v", r)
				}
			}},
	})
	// A delivery the installation's rules do not allow is a state that
	// forbids the test, not an endpoint that did not answer.
	f.hooks.result = api.WebhookTestResult{Phrase: "the host resolves to no address webhook.destinations allows", Refused: true}
	f.run(t, []tcase{{name: "not allowed", as: f.lab1Admin, call: test("platform"), code: connect.CodeFailedPrecondition}})
	// A setting the server cannot read is its own fault: unavailable, not a
	// precondition the caller could change.
	f.hooks.result = api.WebhookTestResult{Phrase: "webhook.destinations cannot be read", Unreadable: true}
	f.run(t, []tcase{{name: "destinations unreadable", as: f.lab1Admin, call: test("platform"), code: connect.CodeUnavailable}})
	api.SetWebhooks(f.handlers, nil)
	f.hooks.err = fault.New(fault.Unavailable, "the server delivers no webhooks yet")
	api.SetWebhooks(f.handlers, f.hooks)
	f.run(t, []tcase{{name: "no delivery", as: f.lab1Admin, call: test("platform"), code: connect.CodeUnavailable}})
}
