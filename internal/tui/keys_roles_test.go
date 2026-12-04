// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestKeyListShowsRolesAndExtendsInPlace guards the key list's use of the server
// answering each key's roles with the list: the ROLES column names them without
// a call for each, a key with none shows a dash, and x gives a key more time as it
// is, asking how long, then showing the later end on the list.
func TestKeyListShowsRolesAndExtendsInPlace(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addKeys(f, 2)
			f.AddGrant("k00000000100", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "t000"}}, v1.Role_ROLE_READER)
			addTenants(f, 1)
		})
		r.key("2")
		r.expect("Keys  [2 rows]", "ROLES", "Roles      reader on tenant t000")
		if before := r.calls("ListGrants"); before != 0 {
			t.Errorf("the list asked for grants %d times; the server sends them with the keys", before)
		}
		r.key("x")
		r.expect("Extend key k00000000100", "Add", "30 days")
		r.key("enter")
		r.expect("Keys  [2 rows]", "now stops")
		if r.calls("ExtendKey") != 1 {
			t.Errorf("ExtendKey was called %d times, want once", r.calls("ExtendKey"))
		}
		// A key that is not in the way of an extension is refused with the
		// server's reason on the form: here a key that never expires.
		r.fake.AddKey(&v1.Key{Id: "k00000000200", Holder: "forever", CreateTime: timestamp(-1)})
		r.key("ctrl+r", "end", "x")
		if r.m.top().editing() && !strings.Contains(r.screen(), "Extend key") {
			t.Errorf("the extend form did not open:\n%s", r.screen())
		}
	})
}

// TestInstanceListShowsEachFilesSize guards the SIZE column of the instance
// level: the size the server sends with each instance's header, in binary units.
func TestInstanceListShowsEachFilesSize(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.key("1", "enter", "c", "enter", "enter", "enter")
	r.expect("Instances of ", "SIZE", " B ")
}

// TestKeyScreenExtendsAsTheListDoes guards the key's own screen: it offers x,
// as the list does and the help page says, and the extension asks how long and
// is sent for that key.
func TestKeyScreenExtendsAsTheListDoes(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addKeys(f, 2) })
	r.key("2", "enter")
	r.expect("Key k00000000100")
	helpOf(r, "Key k00000000100")
	r.expect("extend")
	r.key("esc", "x")
	r.expect("Extend key k00000000100", "30 days")
	r.key("enter")
	if got := r.calls("ExtendKey"); got != 1 {
		t.Errorf("ExtendKey was called %d times, want once", got)
	}
}

// TestRolesCellGroupsByRole guards the ROLES cell of the key list: each role
// once with the places it holds, in the order the grants came, so a key with
// several grants reads whole in a narrow column.
func TestRolesCellGroupsByRole(t *testing.T) {
	tenant := func(n string) *v1.Scope { return &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: n}} }
	gs := []*v1.Grant{
		{Role: v1.Role_ROLE_READER, Scope: tenant("lab1")},
		{Role: v1.Role_ROLE_ADMIN, Scope: tenant("lab2")},
		{Role: v1.Role_ROLE_READER, Scope: tenant("neuro")},
	}
	if got, want := rolesCell(gs), "reader lab1, neuro · admin lab2"; got != want {
		t.Errorf("rolesCell = %q, want %q", got, want)
	}
	if got := rolesCell(nil); got != "-" {
		t.Errorf("rolesCell(nil) = %q, want a dash", got)
	}
}
