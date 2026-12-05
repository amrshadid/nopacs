// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWebhookErrorsNameTheirScope guards the wording of a missing or a
// duplicate webhook: the installation's webhooks are the installation's,
// never "the tenant's", and a reader of the installation, who holds no
// tenant grant, can neither read nor list them (they deliver every key and
// grant change).
func TestWebhookErrorsNameTheirScope(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	getIn := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.GetWebhook, &v1.GetWebhookRequest{Name: name})
		}
	}
	listIn := func(c clients) outcome {
		return call(c.webhooks.ListWebhooks, &v1.ListWebhooksRequest{})
	}
	f.run(t, []tcase{
		{name: "installation: none", as: f.instAdmin, call: getIn("none"), code: connect.CodeNotFound, msg: "the installation has no webhook with this name"},
		{name: "tenant: none", as: f.lab1Reader, call: getWebhook("none"), code: connect.CodeNotFound, msg: "the tenant has no webhook with this name"},
		{name: "installation reader cannot get", as: f.instReader, call: getIn("none"), code: connect.CodePermissionDenied},
		{name: "installation reader cannot list", as: f.instReader, call: listIn, code: connect.CodePermissionDenied},
		{name: "installation: add", as: f.instAdmin, call: createWebhook("", "feed", "https://hooks.lab.example/in/feed", v1.EventType_EVENT_TYPE_STUDY_SETTLED)},
		{name: "installation: add again", as: f.instAdmin, call: createWebhook("", "feed", "https://hooks.lab.example/in/feed", v1.EventType_EVENT_TYPE_STUDY_SETTLED),
			code: connect.CodeAlreadyExists, msg: "the installation has a webhook named feed"},
		{name: "tenant: add", as: f.lab1Admin, call: createWebhook("lab1", "feed", "https://hooks.lab.example/in/feed", v1.EventType_EVENT_TYPE_STUDY_SETTLED)},
		{name: "tenant: add again", as: f.lab1Admin, call: createWebhook("lab1", "feed", "https://hooks.lab.example/in/feed", v1.EventType_EVENT_TYPE_STUDY_SETTLED),
			code: connect.CodeAlreadyExists, msg: "the tenant has a webhook named feed"},
	})
}
