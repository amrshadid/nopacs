// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testListWebhookDeliveries guards ListWebhookDeliveries: a reader on the
// tenant reads the log, newest first, over pages, each row with its time,
// status, fixed phrase, latency, event cursor and webhook-id and never the URL or its
// query; another tenant's admin, a webhook not there and a page token of
// another webhook are refused; the read is audited with the webhook's name.
func testListWebhookDeliveries(t *testing.T) {
	f := newWebhookFixture(t)
	f.downTenant("down")
	w, _ := f.added(t, "platform")
	f.added(t, "other")
	raw, err := f.registry.Store("lab1")
	if err != nil {
		t.Fatal(err)
	}
	st, ok := raw.(tenant.WebhookDeliveries)
	if !ok {
		t.Fatal("the tenant's store takes no delivery writes")
	}
	// The webhook-id of a row is what the delivery carried: derived from
	// the event's cursor and the feed's history that cursor names.
	feed, ok := raw.(tenant.Feed)
	if !ok {
		t.Fatal("the tenant's store keeps no event feed")
	}
	history, err := feed.EventCursorHistory(w.GetCursor())
	if err != nil {
		t.Fatal(err)
	}
	wantID := tenant.WebhookMessageID(history, w.GetCursor())
	base := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	for i := range 3 {
		if _, err := st.RecordWebhookDelivery(t.Context(), tenant.WebhookDelivery{Name: "platform", From: w.GetCursor(), Outcome: tenant.WebhookRetry,
			Code: 502 + i, Phrase: "the endpoint answered an error", NextAttempt: base.Add(time.Hour), Now: base.Add(time.Duration(i) * time.Second),
			Attempted: true, Latency: time.Duration(i+1) * 40 * time.Millisecond, Event: w.GetCursor()}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(name string, size int32, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.ListWebhookDeliveries, &v1.ListWebhookDeliveriesRequest{Tenant: "lab1", Name: name, PageSize: size, PageToken: token})
		}
	}
	var token string
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list("platform", 0, ""), code: connect.CodeUnauthenticated},
		{name: "no grant", as: f.noGrant, call: list("platform", 0, ""), code: connect.CodePermissionDenied},
		{name: "admin of another tenant", as: f.lab2Admin, call: list("platform", 0, ""), code: connect.CodePermissionDenied},
		{name: "no name", as: f.lab1Reader, call: list("", 0, ""), code: connect.CodeInvalidArgument, msg: "name"},
		{name: "a bad page size", as: f.lab1Reader, call: list("platform", 1001, ""), code: connect.CodeInvalidArgument},
		{name: "no such webhook", as: f.lab1Reader, call: list("missing", 0, ""), code: connect.CodeNotFound, msg: "no webhook"},
		{name: "a tenant not ready", as: local, call: func(c clients) outcome {
			return call(c.webhooks.ListWebhookDeliveries, &v1.ListWebhookDeliveriesRequest{Tenant: "down", Name: "platform"})
		}, code: connect.CodeUnavailable, audit: inMasterRerouted("down")},
		{name: "first page", as: f.lab1Reader, call: list("platform", 2, ""),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "platform"},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ListWebhookDeliveriesResponse)
				if len(r.GetDeliveries()) != 2 || r.GetNextPageToken() == "" {
					t.Fatalf("%v", r)
				}
				d := r.GetDeliveries()[0]
				if d.GetCode() != 504 || d.GetPhrase() != "the endpoint answered an error" || d.GetLatency().AsDuration() != 120*time.Millisecond ||
					!d.GetAttemptTime().AsTime().Equal(base.Add(2*time.Second)) || d.GetEventCursor() != w.GetCursor() || d.GetWebhookId() != wantID {
					t.Errorf("the newest row = %v", d)
				}
				if strings.Contains(r.String(), "hooks.lab.example") {
					t.Errorf("a row names the webhook's URL: %v", r)
				}
				token = r.GetNextPageToken()
			}},
	})
	f.run(t, []tcase{
		{name: "second page", as: f.lab1Reader, call: list("platform", 2, token), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListWebhookDeliveriesResponse)
			if len(r.GetDeliveries()) != 1 || r.GetDeliveries()[0].GetCode() != 502 || r.GetNextPageToken() != "" {
				t.Errorf("%v", r)
			}
		}},
		{name: "another webhook's token", as: f.lab1Reader, call: list("other", 2, token), code: connect.CodeInvalidArgument},
		{name: "an empty log", as: f.lab1Reader, call: list("other", 0, ""), check: func(t *testing.T, o outcome) {
			if r := o.res.(*v1.ListWebhookDeliveriesResponse); len(r.GetDeliveries()) != 0 || r.GetNextPageToken() != "" {
				t.Errorf("%v", r)
			}
		}},
	})
}
