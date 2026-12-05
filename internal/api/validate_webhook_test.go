// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestCreateWebhookValidateOnly guards CreateWebhook with validate_only:
// one test delivery is made to the webhook as given, signed with a secret
// made for it alone, and answered (an endpoint that answers 500 is not
// delivered, a result and not an error); no secret is answered, the entry
// says validate_only and whether it was delivered, and nothing is saved;
// a host webhook.destinations does not list and a name the tenant holds
// are refused as the add refuses them, the second by the store's own
// check; an operator and a masked admin are refused as for the add.
func TestCreateWebhookValidateOnly(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	f.added(t, "held")
	validate := func(name, url string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: "lab1", Name: name, Url: url, ValidateOnly: true})
		}
	}
	f.hooks.result = api.WebhookTestResult{ID: "evt_1", Code: 204, Phrase: "delivered", Delivered: true, Duration: time.Millisecond}
	f.run(t, []tcase{
		{name: "operator", as: f.lab1Operator, call: validate("platform", "https://hooks.lab.example/in"), code: connect.CodePermissionDenied},
		{name: "masked admin", as: f.masked, call: validate("platform", "https://hooks.lab.example/in"), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "not a destination", as: f.lab1Admin, call: validate("platform", "https://elsewhere.example/in"), code: connect.CodeFailedPrecondition},
		{name: "a name held", as: f.lab1Admin, call: validate("held", "https://hooks.lab.example/in"), code: connect.CodeAlreadyExists},
		{name: "good", as: f.lab1Admin, call: validate("platform", "https://hooks.lab.example/in"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "delivered": "true", "passed": "true"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateWebhookResponse)
				if !res.GetTest().GetDelivered() || res.GetTest().GetCode() != 204 || res.GetSecret() != "" || res.GetWebhook().GetName() != "platform" {
					t.Errorf("answered %v", res)
				}
				if len(f.hooks.candidates) != 1 || f.hooks.candidates[0].URL != "https://hooks.lab.example/in" || !f.hooks.fresh[0] {
					t.Errorf("delivered to %+v (fresh %v)", f.hooks.candidates, f.hooks.fresh)
				}
			}},
		{name: "not saved", as: f.lab1Admin, call: getWebhook("platform"), code: connect.CodeNotFound},
	})
	f.hooks.result = api.WebhookTestResult{ID: "evt_2", Code: 500, Phrase: "the endpoint answered a server error"}
	f.run(t, []tcase{{name: "an endpoint that answers 500", as: f.lab1Admin, call: validate("platform", "https://hooks.lab.example/broken"),
		audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "delivered": "false"}},
		check: func(t *testing.T, o outcome) {
			res := o.res.(*v1.CreateWebhookResponse)
			if res.GetTest().GetDelivered() || res.GetTest().GetCode() != 500 || res.GetTest().GetPhrase() == "" {
				t.Errorf("answered %v", res.GetTest())
			}
		}}})
	f.hooks.result = api.WebhookTestResult{Phrase: "the host resolves to no address webhook.destinations allows", Refused: true}
	f.run(t, []tcase{{name: "a destination refused at dial", as: f.lab1Admin, call: validate("platform", "https://hooks.lab.example/in"),
		audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "delivered": "false"}},
		check: func(t *testing.T, o outcome) {
			test := o.res.(*v1.CreateWebhookResponse).GetTest()
			if test.GetDelivered() || !test.GetDestinationRefused() || test.GetUnreachable() {
				t.Errorf("test %v, want refused and not unreachable", test)
			}
		}}})
	if n := f.hooks.changes(); n != 1 {
		t.Errorf("the deliveries were told of %d changes, want only the one real add", n)
	}
}

// TestUpdateWebhookValidateOnly guards UpdateWebhook with validate_only:
// the test delivery goes to the webhook as the change would leave it (the
// new URL), signed with its own secrets, and the stored webhook keeps its
// URL.
func TestUpdateWebhookValidateOnly(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	f.added(t, "platform")
	f.hooks.result = api.WebhookTestResult{ID: "evt_1", Code: 200, Delivered: true}
	f.run(t, []tcase{
		{name: "a new URL", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: &v1.Webhook{Name: "platform", Url: "https://hooks.lab.example/moved"},
				UpdateMask: mask("url"), ValidateOnly: true})
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "delivered": "true"}},
			check: func(t *testing.T, o outcome) {
				if len(f.hooks.candidates) != 1 || f.hooks.candidates[0].URL != "https://hooks.lab.example/moved" || f.hooks.fresh[0] {
					t.Errorf("delivered to %+v (fresh %v)", f.hooks.candidates, f.hooks.fresh)
				}
			}},
		{name: "unchanged", as: f.lab1Admin, call: getWebhook("platform"), check: func(t *testing.T, o outcome) {
			if u := o.res.(*v1.GetWebhookResponse).GetWebhook().GetUrl(); u != "https://hooks.lab.example/in/platform" {
				t.Errorf("the URL is %q after a test only", u)
			}
		}},
	})
}
