// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestTenantSettingsInAreas guards the tenant's settings screen at both sizes:
// the settings grouped under headings, each with its value and whether it is
// the tenant's own or inherited, a line of what it means, a change from the
// line itself, and removal of the tenant's own value after typing its name.
func TestTenantSettingsInAreas(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 1) })
		r.key("1", "enter", "s")
		r.expect("Settings of tenant t000", "Receiving", "receiver.ports", "the ports this tenant's DICOM receivers may use", "setting 1 of ")
		// Walk down to a setting the fake's table holds and the tenant may set.
		for i := 0; i < 40 && !strings.Contains(selectedLine(r), "quota.warn"); i++ {
			r.key("down")
		}
		if !strings.Contains(selectedLine(r), "quota.warn") {
			t.Fatalf("quota.warn was not reached:\n%s", r.screen())
		}
		r.expect("90%", "default")
		r.key("enter")
		r.expect("Change quota.warn", "Now: 90%")
		r.key("backspace", "backspace", "backspace")
		r.typeText("80%")
		r.key("enter")
		r.expect("Nothing is changed yet", "now 90%", "then 80%")
		r.key("enter")
		r.expect("set quota.warn on tenant t000", "80%", "the tenant's own")
		r.key("d")
		r.expect("Remove the value of quota.warn")
		r.typeText("quota.warn")
		r.key("enter")
		r.expect("quota.warn unset on tenant t000")
		if strings.Contains(r.screen(), "the tenant's own") {
			t.Errorf("the tenant's own value is still shown after it was removed:\n%s", r.screen())
		}
	})
}

// TestSettingsFormsFollowTheServer guards what the settings screens take
// from the server's definitions: the line under the cursor with the
// tenant's own, the installation's and the built-in value and the range; a
// bool changed with a choice of true and false, not typed; the range said
// beside a typed value; and, on the installation, u going back to the
// built-in default.
func TestSettingsFormsFollowTheServer(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("1", "enter", "s")
	selectSetting(t, r, "quota.warn")
	r.expect("tenant's own: none", "installation: none", "built-in: 90%", "1% to 100%")
	r.key("enter")
	r.expect("Change quota.warn", "percent, 1% to 100%", "Built-in default: 90%")
	r.key("esc")
	selectSetting(t, r, "receiver.allow-as-received")
	r.key("enter")
	r.expect("Change receiver.allow-as-received", "true", "false")
	r.key("right", "enter")
	r.expect("Nothing is changed yet", "then true")
	r.key("enter")
	r.expect("set receiver.allow-as-received on tenant t000", "true (the tenant's own)")
	if got := r.calls("ListSettings"); got != 0 {
		t.Errorf("the areas read the plain list %d times; the definitions answer it", got)
	}

	r = newRig(t, 120, 40, nil)
	r.key("3")
	r.expect("Settings of the installation")
	selectSetting(t, r, "key.default-lifetime")
	r.key("enter")
	r.expect("duration, 1h to 3650d")
	r.key("backspace", "backspace", "backspace")
	r.typeText("30d")
	r.key("enter")
	r.expect("Nothing is changed yet", "then 30d")
	r.key("enter")
	r.expect("30d (installation)")
	r.key("d")
	r.expect("Remove the value of key.default-lifetime", "the built-in default applies again")
}

// selectSetting moves the cursor of the areas screen down to the setting named
// name.
func selectSetting(t *testing.T, r *rig, name string) {
	t.Helper()
	r.key("home")
	for i := 0; i < 80 && !strings.Contains(selectedLine(r), name); i++ {
		r.key("down")
	}
	if !strings.Contains(selectedLine(r), name) {
		t.Fatalf("%s was not reached:\n%s", name, r.screen())
	}
}

// TestTenantSettingKeysFollowWhatTheServerRequires guards the change and
// remove keys of the tenant's settings: a reader reads the values and is
// offered neither, a tenant's admin changes the settings the tenant may set
// and not one only the installation's admin sets (a quota), and an
// installation admin changes both.
func TestTenantSettingKeysFollowWhatTheServerRequires(t *testing.T) {
	setup := func(f *fakeserver.Server) { addTenants(f, 1) }
	open := func(grants []keyGrant) *rig {
		r := newKeyRig(t, 120, 40, grants, setup)
		r.key("enter", "enter", "s")
		r.expect("Settings of tenant t000")
		return r
	}

	r := open([]keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}})
	selectSetting(t, r, "quota.warn")
	r.key("enter")
	r.refuse("Change quota.warn")
	r.expect("90%")
	r.key("u")
	r.refuse("Unset")
	helpOf(r, "Settings of tenant t000")
	r.refuse("remove own value")
	if got := r.calls("SetSetting") + r.calls("RemoveSetting"); got != 0 {
		t.Errorf("a reader made %d calls that change a setting", got)
	}

	r = open([]keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}})
	selectSetting(t, r, "quota.bytes")
	r.key("enter")
	r.refuse("Change quota.bytes")
	selectSetting(t, r, "quota.warn")
	r.key("enter")
	r.expect("Change quota.warn")

	r = open([]keyGrant{{role: v1.Role_ROLE_ADMIN}})
	selectSetting(t, r, "quota.bytes")
	r.key("enter")
	r.expect("Change quota.bytes")
}
