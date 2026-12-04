// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// createKeyProc is the procedure of the one call that makes a key.
const createKeyProc = "/nopacs.v1.AccessService/CreateKey"

// TestKeyIsMadeFromItsSummaryInOneRequest guards the flow that makes a key
// from a tenant's grants at three sizes: the form is preset to the tenant, a
// summary preview says "key for X, reader on lab1, expires DATE, in N days"
// before anything is made, one CreateKey request then carries the key with
// its grant and the flow's idempotency key, the secret is on one screen
// only, and leaving it lands on the tenant's grants with the new key
// selected.
func TestKeyIsMadeFromItsSummaryInOneRequest(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 2) })
		r.key("1", "enter", "g")
		r.expect("Grants on tenant t000")
		r.key("m")
		r.expect("New key", lblKeyHolder, lblKeyExpires, "90 days: until", lblKeyWhere, "t000")
		r.put(lblKeyHolder, "ci runner")
		r.submit()
		// The summary is the preview: nothing is made until it is chosen.
		r.expect("Nothing is made yet", "key for ci runner, reader on t000, expires", "in 90 days", "Make the key", "$ nopacs key create --holder 'ci runner'")
		if got := r.calls("CreateKey"); got != 0 {
			t.Fatalf("%d CreateKey calls before the summary was chosen", got)
		}
		r.key("enter")
		r.expect(testSecret, "New key", "ci runner", "This is the only time the key is shown")
		if n := r.calls("CreateKey"); n != 1 {
			t.Fatalf("%d CreateKey calls, want one that carries the grant", n)
		}
		req, _ := r.fake.LastRequest(createKeyProc).(*v1.CreateKeyRequest)
		if req.GetHolder() != "ci runner" || len(req.GetGrants()) != 1 || req.GetGrants()[0].GetScope().GetTenant() != "t000" ||
			req.GetGrants()[0].GetRole() != v1.Role_ROLE_READER || len(req.GetIdempotencyKey()) < 8 || req.GetExpireAfter().AsDuration() != 90*24*time.Hour {
			t.Errorf("the key was asked for as %v", req)
		}
		for i, f := range r.frames {
			if strings.Contains(f, "SSSSSSSS") && r.tops[i] != "tui.secretScreen" {
				t.Errorf("frame %d, of %s, shows the secret", i, r.tops[i])
			}
		}
		r.key("enter", "y")
		r.expect("Grants on tenant t000", "was shown once and is gone from this screen")
		r.refuse("SSSSSSSS")
		if stateHolds(r.m, testSecret) {
			t.Error("the program's state still holds the secret after its screen was left")
		}
		if got := selectedLine(r); !strings.Contains(got, "k00000000001") {
			t.Errorf("the new key is not the selected row of the grants: %q", got)
		}
		// One copy of the grants is on the stack: one esc leaves them.
		r.key("esc")
		r.refuse("Grants on tenant t000")
	})
}

// TestKeyMadeFromTheKeysGoesToItsScreen guards where leaving the secret of a
// key made from the keys list lands: on the key's own screen, from where its
// roles are given, and the key can still be made with more than one grant in
// the one request.
func TestKeyMadeFromTheKeysGoesToItsScreen(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 3) })
	r.key("2", "a")
	r.put(lblKeyHolder, "pipeline")
	r.pick(lblKeyRole, "reader")
	r.focus(lblKeyWhere)
	r.key("enter", "down", "enter")
	r.submit()
	r.expect("key for pipeline, reader on t000", "Add a role")
	r.key("down", "enter")
	r.expect("Another role for the new key")
	r.pick(lblKeyRole, "operator")
	r.focus(lblKeyWhere)
	r.key("enter", "down", "down", "enter")
	r.key("enter")
	r.expect("key for pipeline, reader on t000, operator on t001")
	// The cursor is still on the item that added the role: Make the key is the
	// one above.
	r.key("up", "enter")
	r.expect(testSecret)
	if n := r.calls("CreateKey"); n != 1 {
		t.Fatalf("%d CreateKey calls, want one", n)
	}
	req, _ := r.fake.LastRequest(createKeyProc).(*v1.CreateKeyRequest)
	if len(req.GetGrants()) != 2 {
		t.Errorf("the key was asked for with %d grants: %v", len(req.GetGrants()), req)
	}
	r.key("enter", "y")
	r.expect("Key k00000000001", "pipeline")
}

// TestKeyExpiryIsBoundedByTheInstallationsMaximum guards the expiry choices
// against key.max-lifetime: the lengths past it are not offered, and a date
// past it is refused in words before any call.
func TestKeyExpiryIsBoundedByTheInstallationsMaximum(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "key.max-lifetime", Scope: installationScope(), Value: "60d"}}); err != nil {
		t.Fatal(err)
	}
	r.key("2", "a")
	r.expect("30 days: until")
	r.refuseWhole("90 days: until", "a year: until")
	r.put(lblKeyHolder, "ci")
	r.pickPrefix(lblKeyExpires, "a date")
	r.put(lblKeyDate, fixedNow.AddDate(0, 0, 90).Format("2006-01-02"))
	r.submit()
	r.expect("the date is past the installation's longest key lifetime (60 days)")
	if got := r.calls("CreateKey"); got != 0 {
		t.Errorf("CreateKey was called %d times with a date past the maximum", got)
	}
}

// TestKeyGrantIsOnlyOfferedWhereTheCallerMayGrant guards the Where choices of
// the key flow: a tenant's admin is offered its own tenant and neither the
// installation nor another tenant, and the installation's admin is offered
// the installation and every tenant.
func TestKeyGrantIsOnlyOfferedWhereTheCallerMayGrant(t *testing.T) {
	where := func(r *rig) []string {
		t.Helper()
		r.exec(newKeyFlow(r.m.c, ""))
		f := r.formOnTop()
		return f.fields[f.index(lblKeyWhere)].choices
	}
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, func(f *fakeserver.Server) { addTenants(f, 3) })
	if got := strings.Join(where(r), ","); got != "t000" {
		t.Errorf("a tenant's admin is offered %q, want its tenant alone", got)
	}
	r = newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, func(f *fakeserver.Server) { addTenants(f, 3) })
	if got := strings.Join(where(r), ","); got != "installation,t000,t001,t002" {
		t.Errorf("an installation admin is offered %q", got)
	}
}

// TestKeyFlowRefusesWriterOnTheInstallation guards the grant the server
// refuses: writer is a tenant's role, so the flow says so before any call.
func TestKeyFlowRefusesWriterOnTheInstallation(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("2", "a")
	r.put(lblKeyHolder, "ci")
	r.pick(lblKeyRole, "writer")
	r.focus(lblKeyWhere)
	r.key("enter", "enter")
	r.submit()
	r.expect("writer is given on a tenant only")
	if got := r.calls("CreateKey"); got != 0 {
		t.Errorf("CreateKey was called %d times with a writer on the installation", got)
	}
}
