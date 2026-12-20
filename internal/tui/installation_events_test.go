// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// instEvents are one event of each kind of the installation's feed, a
// tenant's change of configuration among them.
func instEvents() []*v1.Event {
	return []*v1.Event{
		{Type: v1.EventType_EVENT_TYPE_KEY_CHANGED, Cursor: "i1", Time: timestamp(-1), Payload: &v1.Event_KeyChanged{KeyChanged: &v1.KeyChanged{
			Key: "k00000000777", Change: v1.KeyChange_KEY_CHANGE_REVOKED, ActorKey: "k00000000100", AuditEntry: "au-key"}}},
		{Type: v1.EventType_EVENT_TYPE_GRANT_CHANGED, Cursor: "i2", Time: timestamp(-1), Payload: &v1.Event_GrantChanged{GrantChanged: &v1.GrantChanged{
			Key: "k00000000777", Tenant: "lab1", Change: v1.GrantChange_GRANT_CHANGE_SET, Role: v1.Role_ROLE_READER, ActorKey: "k00000000100", AuditEntry: "au-grant"}}},
		{Type: v1.EventType_EVENT_TYPE_TENANT_CHANGED, Cursor: "i3", Time: timestamp(-1), Payload: &v1.Event_TenantChanged{TenantChanged: &v1.TenantChanged{
			Tenant: "lab2", Change: v1.TenantChange_TENANT_CHANGE_CREATED, ActorKey: "k00000000100", AuditEntry: "au-tenant"}}},
		{Type: v1.EventType_EVENT_TYPE_CONFIG_CHANGED, Cursor: "i4", Time: timestamp(-1), Tenant: "lab1", Payload: &v1.Event_ConfigChanged{ConfigChanged: &v1.ConfigChanged{
			Kind: v1.ConfigKind_CONFIG_KIND_RECEIVER, Name: "scanner1", Change: v1.ConfigChange_CONFIG_CHANGE_UPDATED, Fields: []string{"dimse.worklist"},
			ActorKey: "k00000000100", AuditEntry: "au-config"}}},
	}
}

// instSetup is the lab with the installation's feed queued and the audit
// entry the change of configuration names.
func instSetup(f *fakeserver.Server) {
	addLab(f)
	for _, e := range instEvents() {
		f.QueueInstallationEvent(e)
	}
	f.AddAudit(&v1.AuditEntry{Id: "au-other", Time: timestamp(-1), KeyId: "k00000000100", Tenant: "lab1", Method: "/nopacs.v1.SenderService/UpdateSender",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, Object: "pacs1"})
	f.AddAudit(&v1.AuditEntry{Id: "au-config", Time: timestamp(-1), KeyId: "k00000000100", Tenant: "lab1", Method: "/nopacs.v1.ReceiverService/UpdateReceiver",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, Object: "scanner1"})
}

// TestInstallationEventsFollowTheFeed guards Home, Events at three sizes: the
// screen follows the installation's feed (installation_feed), one line an
// event in the command line's words, newest first, with the tenant of a
// copied change and the audit entry; f shows one kind at a time.
func TestInstallationEventsFollowTheFeed(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, instSetup)
		r.key("7")
		r.expect("Installation events  [4 rows]", "configuration", "keys", "grants", "tenants", "row 1 of 4")
		var req v1.WatchRequest
		lastRequest(t, r, "Watch", &req)
		if !req.GetInstallationFeed() || req.GetScope().GetInstallation() == nil {
			t.Errorf("the feed asked %v", &req)
		}
		if h >= 30 {
			r.expect("receiver scanner1 updated in tenant lab1 (dimse.worklist)", "au-config")
		}
		r.key("f")
		r.expect("the feed shows keys", "Installation events  [1 row]", "$ nopacs tenant watch --installation --type key-changed")
		r.refuse("grants  ")
	})
}

// TestInstallationEventsWordedAsTheCommand guards that the screen and the
// command line word an event the same: the lines come from one place.
func TestInstallationEventsWordedAsTheCommand(t *testing.T) {
	r := newRig(t, 200, 50, instSetup)
	r.key("7")
	for _, e := range instEvents() {
		r.expect(output.EventSummary(e))
	}
}

// TestInstallationEventOpensItsAuditEntry guards enter on an event: its
// entry, found among the acting key's entries of the scope that recorded it
// (the tenant's for a tenant's change of configuration), is opened; an entry
// not among them is said not found, and no other entry is opened.
func TestInstallationEventOpensItsAuditEntry(t *testing.T) {
	r := newRig(t, 140, 40, instSetup)
	r.key("7")
	r.expect("Installation events  [4 rows]")
	r.key("enter")
	r.expect("Audit entry au-config")
	var req v1.ListAuditEntriesRequest
	lastRequest(t, r, "ListAuditEntries", &req)
	if req.GetKeyId() != "k00000000100" || req.GetScope().GetTenant() != "lab1" {
		t.Errorf("the audit list asked %v", &req)
	}
	r.key("esc", "down")
	r.key("enter")
	r.expect("audit entry au-tenant was not found among the 0 newest entries of key k00000000100", "Installation events")
	if _, ok := r.m.top().(listScreen); !ok {
		t.Errorf("another screen was opened: %T", r.m.top())
	}
}

// TestInstallationScreensAreTheInstallationAdmins guards who is offered the
// installation's events and webhooks: an admin on the installation, not a
// tenant's admin.
func TestInstallationScreensAreTheInstallationAdmins(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addLab)
	r.refuse("Events", "Webhooks")
	r = newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, addLab)
	r.expect("Installation events", "Webhooks")
}

// TestInstallationWebhooks guards Home, Webhooks: the installation's own
// webhooks, made with no tenant named, delivering event JSON only, with no
// body to choose and no allow-identified mark.
func TestInstallationWebhooks(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.key("9")
		r.expect("Webhooks of the installation", "$ nopacs webhook list @installation")
		r.key("a")
		r.expect("Add a webhook to the installation", lblHookTypes)
		r.refuseWhole(lblHookBody, lblHookIdent)
		r.put(lblHookName, "audit-sink")
		r.put(lblHookURL, "https://sink.example/in")
		r.testAndAdd()
		var req v1.CreateWebhookRequest
		lastRequest(t, r, "CreateWebhook", &req)
		if req.GetTenant() != "" || req.GetName() != "audit-sink" || req.GetFormat() == v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY || req.GetAllowIdentified() {
			t.Errorf("the installation's webhook was asked as %v", &req)
		}
		r.expect("New webhook secret")
		r.key("esc", "y")
		// Leaving the secret lands on the webhook, from where it is tested
		// again and its deliveries are read.
		r.expect("Webhook audit-sink", "t test delivery", "deliveries")
		r.key("esc")
		r.expect("Webhooks of the installation  [1 row]")
	})
}

// TestInstallationEventsWithNoneYet guards the feed of a quiet installation:
// it says that nothing has happened yet, where it once read "loading" until
// the first event came.
func TestInstallationEventsWithNoneYet(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("7")
	r.expect("Installation events  [0 rows]", "no event yet")
}
