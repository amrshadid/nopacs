// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// etagCase is one resource's Update guarded by its etag: update sends a
// change naming etag and answers the etag of the resource after it; read
// answers the resource's etag now.
type etagCase struct {
	as     clients
	read   func(clients) string
	update func(c clients, etag string) (outcome, string)
}

// check runs the case: the etag read lets one change through and moves;
// the etag read before that change is refused as ABORTED with the reason
// STALE_ETAG, and the resource is left as the first change made it; an
// etag no resource could have is invalid; no etag changes whatever is
// stored.
func (k etagCase) check(t *testing.T) {
	t.Helper()
	before := k.read(k.as)
	if before == "" {
		t.Fatal("the resource is answered without an etag")
	}
	o, after := k.update(k.as, before)
	if o.err != nil {
		t.Fatalf("a change with the etag read: %v", o.err)
	}
	if after == before || after == "" || k.read(k.as) != after {
		t.Errorf("the etag after a change is %q (read %q), before %q: want a new one, the same as a read answers", after, k.read(k.as), before)
	}
	if o, _ := k.update(k.as, before); connect.CodeOf(o.err) != connect.CodeAborted || !strings.Contains(o.message(), "STALE_ETAG") {
		t.Errorf("a change with the etag read before another change: %v, want ABORTED with STALE_ETAG", o.err)
	}
	if got := k.read(k.as); got != after {
		t.Errorf("a refused change moved the etag from %q to %q", after, got)
	}
	if o, _ := k.update(k.as, "not an etag!"); connect.CodeOf(o.err) != connect.CodeInvalidArgument {
		t.Errorf("an etag no resource could have: %v, want INVALID_ARGUMENT", o.err)
	}
	if o, _ := k.update(k.as, ""); o.err != nil {
		t.Errorf("a change without an etag: %v", o.err)
	}
}

// TestUpdatesRefuseAStaleEtag guards the etag of every resource that has an
// Update: a change that names the etag a read answered is made, one that
// names an etag another change made stale is refused as ABORTED with the
// reason STALE_ETAG, so two writers never undo each other unseen.
func TestUpdatesRefuseAStaleEtag(t *testing.T) {
	t.Parallel()
	t.Run("UpdateStorage", func(t *testing.T) {
		f := newPlaceFixture(t)
		made := mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
		size := made.GetStorage().GetCapacityBytes()
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetStorageResponse](t, "get", call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "main"})).GetStorage().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				size += 1 << 30
				o := call(c.storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "lab1", Storage: &v1.Storage{Name: "main", CapacityBytes: size},
					UpdateMask: mask("capacity_bytes"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateStorageResponse).GetStorage().GetEtag()
			}}.check(t)
	})
	t.Run("UpdateReceiver", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.receiving(t)
		quiet := 10 * time.Second
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetReceiverResponse](t, "get", call(c.receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "scanner1"})).GetReceiver().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				quiet += time.Second
				o := call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: "scanner1", QuietPeriod: durationpb.New(quiet)},
					UpdateMask: mask("quiet_period"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetEtag()
			}}.check(t)
	})
	t.Run("UpdateSender", func(t *testing.T) {
		f := newSenderFixture(t)
		f.addedSenders(t, dimseTo("pacs", "pacs.lab.example", 104))
		n := int32(1)
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetSenderResponse](t, "get", call(c.senders.GetSender, &v1.GetSenderRequest{Tenant: "lab1", Name: "pacs"})).GetSender().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				n++
				o := call(c.senders.UpdateSender, &v1.UpdateSenderRequest{Tenant: "lab1", Sender: &v1.Sender{Name: "pacs", MaxAssociations: n},
					UpdateMask: mask("max_associations"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateSenderResponse).GetSender().GetEtag()
			}}.check(t)
	})
	t.Run("UpdateNode", func(t *testing.T) {
		f := newNodeFixture(t)
		f.added(t, f.peerNode("pacs", "scanner"))
		port := int32(104)
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetNodeResponse](t, "get", call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: "lab1", Name: "pacs"})).GetNode().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				port++
				o := call(c.nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: "lab1", Node: &v1.Node{Name: "pacs", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Port: port}}},
					UpdateMask: mask("dimse.port"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateNodeResponse).GetNode().GetEtag()
			}}.check(t)
	})
	t.Run("UpdateWebhook", func(t *testing.T) {
		f := newWebhookFixture(t)
		f.added(t, "platform", v1.EventType_EVENT_TYPE_JOB_STEP)
		types := []v1.EventType{v1.EventType_EVENT_TYPE_STUDY_SETTLED, v1.EventType_EVENT_TYPE_JOB_STEP}
		i := 0
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetWebhookResponse](t, "get", call(c.webhooks.GetWebhook, &v1.GetWebhookRequest{Tenant: "lab1", Name: "platform"})).GetWebhook().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				i++
				o := call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: &v1.Webhook{Name: "platform", EventTypes: types[:1+i%2]},
					UpdateMask: mask("event_types"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateWebhookResponse).GetWebhook().GetEtag()
			}}.check(t)
	})
	t.Run("UpdateRetentionRule", func(t *testing.T) {
		f := newFixture(t)
		mustAddRule(t, f.env, &v1.RetentionRule{Name: "trial7", KeepAtLeast: years(10)})
		n := int32(10)
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				return mustCall[*v1.GetRetentionRuleResponse](t, "get", call(c.retention.GetRetentionRule, &v1.GetRetentionRuleRequest{Tenant: "lab1", Name: "trial7"})).GetRule().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				n++
				o := call(c.retention.UpdateRetentionRule, &v1.UpdateRetentionRuleRequest{Tenant: "lab1", Rule: &v1.RetentionRule{Name: "trial7", KeepAtLeast: years(n)},
					UpdateMask: mask("keep_at_least"), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateRetentionRuleResponse).GetRule().GetEtag()
			}}.check(t)
	})
	t.Run("UpdatePixelTemplate", func(t *testing.T) {
		f := newFixture(t)
		mustCall[*v1.CreatePixelTemplatesResponse](t, "add", addTemplates(validTemplate("Acme", "One", 32, 32))(f.as(f.lab1Admin)))
		width := int32(4)
		etagCase{as: f.as(f.lab1Admin),
			read: func(c clients) string {
				l := mustCall[*v1.ListPixelTemplatesResponse](t, "list", call(c.deid.ListPixelTemplates, &v1.ListPixelTemplatesRequest{Tenant: "lab1"}))
				if len(l.GetTemplates()) != 1 {
					t.Fatalf("the tenant holds %d templates, want 1", len(l.GetTemplates()))
				}
				return l.GetTemplates()[0].GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				width++
				next := validTemplate("Acme", "One", 32, 32)
				next.Rectangles[0].Width = width
				o := call(c.deid.UpdatePixelTemplate, &v1.UpdatePixelTemplateRequest{Tenant: "lab1", Template: next, Etag: etag})
				if o.err != nil {
					return o, ""
				}
				// The answer carries the template's new etag, so a caller
				// changes it again without listing first.
				return o, o.res.(*v1.UpdatePixelTemplateResponse).GetEtag()
			}}.check(t)
		// A template's etag is of its content: one of another kind (a time
		// etag, as a storage has) or of no kind is refused as invalid,
		// naming the field, never as a stale etag.
		for _, bad := range []string{"tho9sy9ax14", "NOT-AN-ETAG"} {
			o := call(f.as(f.lab1Admin).deid.UpdatePixelTemplate, &v1.UpdatePixelTemplateRequest{Tenant: "lab1",
				Template: validTemplate("Acme", "One", 32, 32), Etag: bad})
			if connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.message(), "etag") {
				t.Errorf("the etag %q: %v, want INVALID_ARGUMENT naming etag", bad, o.err)
			}
		}
	})
	t.Run("UpdateStep", func(t *testing.T) {
		f := newWorklistFixture(t)
		id := f.made(t)
		patients := []string{"PAT002", "PAT003"}
		i := 0
		etagCase{as: f.as(f.writer),
			read: func(_ clients) string {
				return mustCall[*v1.GetStepResponse](t, "get", call(f.as(f.lab1Operator).worklist.GetStep, &v1.GetStepRequest{Tenant: "lab1", Id: id})).GetStep().GetEtag()
			},
			update: func(c clients, etag string) (outcome, string) {
				i++
				o := call(c.worklist.UpdateStep, &v1.UpdateStepRequest{Tenant: "lab1", Id: id, Attributes: stepJSON(patients[i%2]), Etag: etag})
				if o.err != nil {
					return o, ""
				}
				return o, o.res.(*v1.UpdateStepResponse).GetStep().GetEtag()
			}}.check(t)
	})
}
