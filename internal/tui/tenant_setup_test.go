// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNewTenantWalksToAWorkingReceiver guards the chain a new tenant ends on:
// the list of next steps names storage, receiver, access and the tenant's
// screen, a storage and then a receiver are added by picking (the storage's
// root and the receiver's storage are never typed), each step is marked done
// when it comes back, and the cursor moves to the next step not done.
func TestNewTenantWalksToAWorkingReceiver(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 1) })
		setInstallation(t, r, "storage.directory-roots", "fast="+t.TempDir())
		r.key("1", "a")
		r.typeText("lab9")
		r.key("shift+tab", "enter")
		r.expect("Next steps for lab9", "Add a storage", "Add a receiver", "Give access", "Open the tenant", "$ nopacs storage create lab9 NAME")
		if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received",
			Scope: tenantScope("lab9"), Value: "true"}}); err != nil {
			t.Fatal(err)
		}
		r.key("enter")
		r.expect("Add a storage to lab9")
		r.put(lblName, "main")
		r.pick(lblRoot, "fast")
		r.submit()
		r.expect("Every step passed")
		r.key("enter")
		r.expect("Storage main")
		r.key("esc")
		r.expect("Next steps for lab9", "done: main", "> Add a receiver", "$ nopacs receiver create lab9 NAME")
		r.key("enter")
		r.expect("Add a receiver to lab9")
		r.put(lblName, "ct-1")
		r.put(lblAET, "CT1")
		r.submit()
		r.expect("Every step passed")
		r.key("enter")
		r.expect("What the sender must set to reach receiver ct-1", "Called AE title: CT1")
		r.key("enter")
		r.expect("Receiver ct-1")
		r.key("esc")
		r.expect("Next steps for lab9", "done: ct-1", "> Open the tenant")
		var req v1.CreateReceiverRequest
		lastRequest(t, r, "CreateReceiver", &req)
		if req.GetReceiver().GetStorage() != "main" || req.GetReceiver().GetAsReceived() == nil || req.GetReceiver().GetDimse().GetAeTitle() != "CT1" {
			t.Errorf("the receiver sent is not what the walk chose: %v", req.GetReceiver())
		}
		r.key("enter")
		r.expect("Tenant lab9")
	})
}

// TestTenantSetupGivesAccessThroughTheGrantForm guards the third step: it opens
// the grant form for this tenant, with the keys to pick from.
func TestTenantSetupGivesAccessThroughTheGrantForm(t *testing.T) {
	r := newRig(t, 100, 40, addPeers)
	r.exec(func() tea.Msg { return nil })
	s, cmd := newTenantSetup(r.m.c, "lab1", "ready")
	r.exec(push(s, cmd))
	r.key("down", "down", "enter")
	r.expect("Set a role on tenant lab1")
}

// TestReceiverAndStorageEntriesFollowTheRole guards who is offered the adds: a
// reader of the tenant is offered no add, change or remove of a receiver.
func TestReceiverAndStorageEntriesFollowTheRole(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addPeers)
	r.key("enter", "enter", "r")
	r.expect("Receivers of lab1")
	helpOf(r, "Receivers of lab1")
	r.refuse("a  add", "e  change", "d  remove")
}
