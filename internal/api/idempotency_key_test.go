// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// keyedCase is one create sent twice with one idempotency key: first makes
// something and is sent again, which must be answered what first made;
// reused asks for something else under the same key and must be refused;
// name reads what an answer names; gone reads whether the thing reused
// asked for exists, which it must not.
type keyedCase struct {
	as          clients
	first       func(clients) outcome
	reused      func(clients) outcome
	name        func(outcome) string
	gone        func(clients) outcome
	differently func(clients) outcome
}

// check runs the case: the repeat answers the first's name and makes
// nothing; another request under the key is refused IDEMPOTENCY_KEY_REUSED
// and makes nothing; and the other request under another key is not taken
// for a repeat.
func (k keyedCase) check(t *testing.T) {
	t.Helper()
	first := k.first(k.as)
	if first.err != nil {
		t.Fatalf("the first request: %v", first.err)
	}
	again := k.first(k.as)
	if again.err != nil {
		t.Fatalf("the request sent again with its key: %v", again.err)
	}
	if got, want := k.name(again), k.name(first); got != want || want == "" {
		t.Errorf("the request sent again with its key answered %q, want what the first made, %q", got, want)
	}
	if o := k.reused(k.as); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("another request under the first key: %v, want FAILED_PRECONDITION with IDEMPOTENCY_KEY_REUSED", o.err)
	}
	if o := k.gone(k.as); connect.CodeOf(o.err) != connect.CodeNotFound {
		t.Errorf("what only the reused key asked for exists, or another error: %v", o.err)
	}
	if k.differently != nil {
		if o := k.differently(k.as); o.err != nil {
			t.Errorf("the same request under another key was refused: %v", o.err)
		} else if k.name(o) == k.name(first) {
			t.Errorf("the same request under another key answered what the first key made, %q", k.name(o))
		}
	}
}

// TestCreatesAnswerTheirIdempotencyKey guards the idempotency key of every
// create that was given one: the same request with the same key from the
// same caller within the window answers what the first request made and
// makes nothing more; another request under the key is refused; another
// key makes its own.
func TestCreatesAnswerTheirIdempotencyKey(t *testing.T) {
	t.Parallel()
	t.Run("CreateStorage", func(t *testing.T) {
		f := newPlaceFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage(name, "fast", name), IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("s-1", "one"), reused: mk("s-1", "two"), differently: mk("s-2", "two"),
			name: func(o outcome) string { return o.res.(*v1.CreateStorageResponse).GetStorage().GetName() },
			gone: func(c clients) outcome {
				return call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "three"})
			}}.check(t)
		// A key that breaks its rule is refused before anything is made.
		if o := mk("no spaces", "four")(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.message(), "idempotency_key") {
			t.Errorf("an idempotency key with a space: %v", o.err)
		}
	})
	t.Run("CreateReceiver", func(t *testing.T) {
		f := newPlaceFixture(t)
		mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.receivers.CreateReceiver, &v1.CreateReceiverRequest{Tenant: "lab1", Receiver: dimseReceiver(name, "main", 11112), IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("r-1", "scanner1"), reused: mk("r-1", "scanner2"),
			name: func(o outcome) string { return o.res.(*v1.CreateReceiverResponse).GetReceiver().GetName() },
			gone: func(c clients) outcome {
				return call(c.receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "scanner2"})
			}}.check(t)
	})
	t.Run("CreateSender", func(t *testing.T) {
		f := newSenderFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.senders.CreateSender, &v1.CreateSenderRequest{Tenant: "lab1", Sender: dimseTo(name, "pacs.lab.example", 104), IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("p-1", "pacs"), reused: mk("p-1", "spare"), differently: mk("p-2", "spare"),
			name: func(o outcome) string { return o.res.(*v1.CreateSenderResponse).GetSender().GetName() },
			gone: func(c clients) outcome {
				return call(c.senders.GetSender, &v1.GetSenderRequest{Tenant: "lab1", Name: "third"})
			}}.check(t)
	})
	t.Run("CreateNode", func(t *testing.T) {
		f := newNodeFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.nodes.CreateNode, &v1.CreateNodeRequest{Tenant: "lab1", Node: f.peerNode(name, "scanner"), IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("n-1", "pacs"), reused: mk("n-1", "other"), differently: mk("n-2", "other"),
			name: func(o outcome) string { return o.res.(*v1.CreateNodeResponse).GetNode().GetName() },
			gone: func(c clients) outcome {
				return call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: "lab1", Name: "third"})
			}}.check(t)
	})
	t.Run("CreateWebhook", func(t *testing.T) {
		f := newWebhookFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: "lab1", Name: name, Url: "https://hooks.lab.example/in",
					EventTypes: []v1.EventType{v1.EventType_EVENT_TYPE_STUDY_SETTLED}, IdempotencyKey: key})
			}
		}
		name := func(o outcome) string { return o.res.(*v1.CreateWebhookResponse).GetWebhook().GetName() }
		keyedCase{as: f.as(f.lab1Admin), first: mk("w-1", "platform"), reused: mk("w-1", "other"), name: name,
			gone: func(c clients) outcome {
				return call(c.webhooks.GetWebhook, &v1.GetWebhookRequest{Tenant: "lab1", Name: "other"})
			}}.check(t)
		// The secret is answered once: never to the repeat.
		if o := mk("w-1", "platform")(f.as(f.lab1Admin)); o.err != nil || o.res.(*v1.CreateWebhookResponse).GetSecret() != "" {
			t.Errorf("a repeat answered a secret, or failed: %v", o.err)
		}
	})
	t.Run("CreateRuleSet", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.receiving(t)
		mk := func(key, comment string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: "lab1", Receiver: "scanner1", RuleSet: &v1.RuleSet{Comment: comment},
					IdempotencyKey: key})
			}
		}
		version := func(o outcome) string {
			rs := o.res.(*v1.CreateRuleSetResponse).GetRuleSet()
			return rs.GetReceiver() + "@" + strconv.Itoa(int(rs.GetVersion()))
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("v-1", "first"), reused: mk("v-1", "second"), differently: mk("v-2", "second"), name: version,
			gone: func(c clients) outcome {
				return call(c.routes.GetRuleSet, &v1.GetRuleSetRequest{Tenant: "lab1", Receiver: "scanner1", Version: 3})
			}}.check(t)
	})
	t.Run("CreateRetentionRule", func(t *testing.T) {
		f := newFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.retention.CreateRetentionRule, &v1.CreateRetentionRuleRequest{Tenant: "lab1",
					Rule: &v1.RetentionRule{Name: name, KeepAtLeast: years(10)}, IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.lab1Admin), first: mk("rr-1", "trial7"), reused: mk("rr-1", "trial8"), differently: mk("rr-2", "trial8"),
			name: func(o outcome) string { return o.res.(*v1.CreateRetentionRuleResponse).GetRule().GetName() },
			gone: func(c clients) outcome {
				return call(c.retention.GetRetentionRule, &v1.GetRetentionRuleRequest{Tenant: "lab1", Name: "trial9"})
			}}.check(t)
	})
	t.Run("PlaceHold", func(t *testing.T) {
		c := newCorrectionArchive(t)
		mk := func(key, reason string) func(clients) outcome {
			return func(cl clients) outcome {
				return call(cl.retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: "lab1", Target: &v1.HoldTarget{PatientLabel: c.patient},
					Reason: reason, IdempotencyKey: key})
			}
		}
		as := c.as(c.lab1Admin)
		id := func(o outcome) string { return o.res.(*v1.PlaceHoldResponse).GetHold().GetId() }
		holds := func() int {
			l := mustCall[*v1.ListHoldsResponse](t, "list", call(as.retention.ListHolds, &v1.ListHoldsRequest{Tenant: "lab1"}))
			return len(l.GetHolds())
		}
		first := mk("h-1", "a lawsuit")(as)
		again := mk("h-1", "a lawsuit")(as)
		if first.err != nil || again.err != nil || id(again) != id(first) {
			t.Fatalf("the repeat: %v, %v; want the first hold answered again", first.err, again.err)
		}
		if o := mk("h-1", "an audit")(as); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
			t.Errorf("another reason under the first key: %v, want IDEMPOTENCY_KEY_REUSED", o.err)
		}
		if n := holds(); n != 1 {
			t.Errorf("the tenant holds %d holds after a repeat, want 1", n)
		}
		if o := mk("h-2", "an audit")(as); o.err != nil || id(o) == id(first) {
			t.Errorf("another key's hold: %v", o.err)
		}
	})
	t.Run("CreateTenant", func(t *testing.T) {
		f := newFixture(t)
		mk := func(key, name string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.tenants.CreateTenant, &v1.CreateTenantRequest{Name: name, DatabaseType: sqliteType, IdempotencyKey: key})
			}
		}
		keyedCase{as: f.as(f.instAdmin), first: mk("t-1", "lab2"), reused: mk("t-1", "lab3"), differently: mk("t-2", "lab3"),
			name: func(o outcome) string { return o.res.(*v1.CreateTenantResponse).GetTenant().GetName() },
			gone: func(c clients) outcome { return call(c.tenants.GetTenant, &v1.GetTenantRequest{Name: "lab4"}) }}.check(t)
	})
	t.Run("CreatePixelTemplates", func(t *testing.T) {
		f := newFixture(t)
		mk := func(key, model string) func(clients) outcome {
			return func(c clients) outcome {
				return call(c.deid.CreatePixelTemplates, &v1.CreatePixelTemplatesRequest{Tenant: "lab1",
					Templates: []*v1.PixelTemplate{validTemplate("Acme", model, 32, 32)}, IdempotencyKey: key})
			}
		}
		first := mustCall[*v1.CreatePixelTemplatesResponse](t, "first", mk("pt-1", "One")(f.as(f.lab1Admin)))
		again := mustCall[*v1.CreatePixelTemplatesResponse](t, "again", mk("pt-1", "One")(f.as(f.lab1Admin)))
		if first.GetAdded() != 1 || again.GetAdded() != 1 {
			t.Errorf("added %d, then %d on the repeat; want 1 and 1", first.GetAdded(), again.GetAdded())
		}
		if o := mk("pt-1", "Two")(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
			t.Errorf("another template under the first key: %v, want IDEMPOTENCY_KEY_REUSED", o.err)
		}
		list := mustCall[*v1.ListPixelTemplatesResponse](t, "list", call(f.as(f.lab1Admin).deid.ListPixelTemplates, &v1.ListPixelTemplatesRequest{Tenant: "lab1"}))
		if n := len(list.GetTemplates()); n != 1 || list.GetTemplates()[0].GetModel() != "One" {
			t.Errorf("the tenant holds %v after a repeat, want the first template alone", list.GetTemplates())
		}
	})
}
