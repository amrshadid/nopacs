// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// maskedAdmin is a masked key that is an admin on the installation and on
// lab1, with a person's key and another masked key beside it.
func maskedAdmin(t *testing.T) *rig {
	t.Helper()
	return newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}, {tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(func(f *fakeserver.Server) {
		addLab(f)
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "a person", CreateTime: timestamp(-2), ExpireTime: timestamp(24 * 30)})
		f.AddKey(&v1.Key{Id: "k00000000200", Holder: "another model", Masked: true, CreateTime: timestamp(-2), ExpireTime: timestamp(24 * 30)})
	}))
}

// openKey opens the key with an id from the keys list.
func openKey(r *rig, id string) {
	r.t.Helper()
	r.key("2")
	r.expect("Keys")
	for range 6 {
		if l, ok := r.m.top().(listScreen); ok {
			if sel, ok := l.selected(); ok {
				if k, _ := sel.ref.(*v1.Key); k.GetId() == id {
					r.key("enter")
					r.expect("Key " + id)
					return
				}
			}
		}
		r.key("down")
	}
	r.t.Fatalf("the keys list has no %s:\n%s", id, r.screen())
}

// TestMaskedKeyHasNoPowerOverPeoplesKeys guards a masked admin on the keys:
// a person's key offers it no change (revoke on its row says why, with no
// call), another masked key offers extend, revoke and its rules, and its own
// key only its revocation.
func TestMaskedKeyHasNoPowerOverPeoplesKeys(t *testing.T) {
	r := maskedAdmin(t)
	openKey(r, "k00000000100")
	r.refuseWhole("w renew", "x extend", "r revoke", "networks and certificate")
	r.key("esc", "home")
	for range 6 {
		l, _ := r.m.top().(listScreen)
		if sel, ok := l.selected(); ok {
			if k, _ := sel.ref.(*v1.Key); k.GetId() == "k00000000100" {
				break
			}
		}
		r.key("down")
	}
	r.key("r")
	r.expect("not offered: a masked key changes only another masked key")
	r.key("w")
	r.expect("not offered: a masked key changes only another masked key")
	if r.calls("RevokeKey")+r.calls("RotateKey") != 0 {
		t.Error("a masked key's revocation or renewal of a person's key was sent")
	}
	r.key("esc")

	r = maskedAdmin(t)
	openKey(r, "k00000000200")
	r.expectWhole("renew", "extend", "revoke", "networks and certificate")

	r = maskedAdmin(t)
	openKey(r, "k00000000001")
	r.expectWhole("revoke")
	r.refuseWhole("w renew", "x extend", "networks and certificate")
}

// TestMaskedKeyGrantsOnlyMaskedKeys guards the grants a masked admin is
// offered to change: those of another masked key, never admin; none on a
// tenant's grants, whose keys it cannot tell apart.
func TestMaskedKeyGrantsOnlyMaskedKeys(t *testing.T) {
	r := maskedAdmin(t)
	openKey(r, "k00000000200")
	r.key("g")
	r.expect("Grants of key k00000000200")
	r.key("a")
	r.expect("Set a role for key k00000000200", "operator")
	r.refuse("admin")

	r = maskedAdmin(t)
	r.key("1", "enter")
	r.expect("Tenant lab1")
	r.key("g")
	r.expect("Grants on tenant lab1")
	helpOf(r, "Grants on tenant lab1")
	r.refuse("set a role", "remove")
}

// TestMaskedKeyNeverRemovesATenant guards that a masked admin on the
// installation is offered no removal of a tenant, on the tenants list or on
// the tenant's screen, while a person's key is.
func TestMaskedKeyNeverRemovesATenant(t *testing.T) {
	r := maskedAdmin(t)
	r.key("1")
	helpOf(r, "Tenants")
	r.refuse("remove")
	r.key("x", "enter")
	r.expect("Tenant lab1")
	r.refuseWhole("remove")

	r = newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, addLab)
	r.key("1", "enter")
	r.expectWhole("remove")
}

// TestMaskedKeyNotOfferedArchivingAsReceived guards the settings the server
// marks refused to a masked key (refused_to_masked): a masked admin is not
// offered their change or unset on the areas, is offered the others, and the
// plain list, which cannot tell them apart, offers it no change at all.
func TestMaskedKeyNotOfferedArchivingAsReceived(t *testing.T) {
	r := maskedAdmin(t)
	r.key("1", "enter", "s")
	for _, name := range []string{"receiver.allow-as-received", "quota.bytes", "worklist.keep", "deid.base-profile"} {
		selectSetting(t, r, name)
		r.key("enter", "d")
		r.refuse("Change "+name, "Remove the value of "+name)
	}
	selectSetting(t, r, "quota.warn")
	r.key("enter")
	r.expect("Change quota.warn")
	r.key("esc", "tab", "enter")
	r.expect("a masked key changes settings on the settings screen")
	helpOf(r, "Settings of tenant lab1")
	r.refuse("  s  ", "unset")
	if r.calls("SetSetting")+r.calls("UnsetSetting") != 0 {
		t.Error("a masked key's change of a refused setting was sent")
	}
}
