// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestWalkByArrowsOnly guards the arrow way through the program at both
// sizes: from home to a tenant, its catalog, a patient, a study and a series,
// pressing nothing but the arrows and enter.
func TestWalkByArrowsOnly(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.key("enter")
		r.expect("Tenants  [")
		r.key("enter")
		r.expect("Tenant lab1", selMarker+"catalog")
		r.key("enter")
		r.expect("Patients of lab1")
		r.key("enter")
		r.expect("Studies of pat-u7ltdkd4")
		r.key("down", "enter")
		r.expect("Series of pat-u7ltdkd4/stu-")
		r.key("enter")
		r.expect("Instances of ser-", "enter header")
		if got := r.pathLine(); !strings.Contains(got, "lab1") {
			t.Errorf("the path lost the tenant: %q", got)
		}
	})
}

// TestTenantPlacesAreAnArrowList guards the tenant's screen: the places stand
// as one list the arrows move through in the order drawn, the selection
// marked so it reads without color, enter opens the selected one, and no
// letter is drawn beside a place.
func TestTenantPlacesAreAnArrowList(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter")
	r.expect(selMarker + "catalog")
	r.refuse(selMarker+"c catalog", "c catalog")
	r.send(keyMsg("down"))
	r.expect(selMarker + "nodes")
	r.refuse(selMarker + "catalog")
	r.send(keyMsg("up"))
	r.send(keyMsg("up"))
	r.expect(selMarker + "catalog")
	for range 3 {
		r.send(keyMsg("down"))
	}
	r.expect(selMarker + "receivers")
	r.send(keyMsg("enter"))
	r.expect("Receivers of lab1", "scanner1")
	r.send(keyMsg("esc"))
	r.expect(selMarker + "receivers")
}

// TestTenantSectionsOpenByArrowsAndEnterOnly guards the tenant's screen
// against jump letters: left and right move between its groups, up and down
// between places, enter opens the selected place, and a letter that used to
// open a place (c, r, o, S, g, A, W) does nothing, as does a letter that is
// no place's. Only the universal keys work as everywhere: / opens the bar and
// ? the help.
func TestTenantSectionsOpenByArrowsAndEnterOnly(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter")
	r.expect("Tenant lab1")
	for _, letter := range []string{"c", "N", "r", "o", "S", "g", "A", "W", "h", "s", "d", "x", "z"} {
		r.send(keyMsg(letter))
		if _, ok := r.m.top().(tenantScreen); !ok {
			t.Fatalf("the letter %q left the tenant's screen for a %T", letter, r.m.top())
		}
		r.expect(selMarker + "catalog")
	}
	// Each group is reached by right, and the first place of it is selected.
	groups := []struct{ group, first string }{{"Data in", "receivers"}, {"Data out", "senders"}, {"Care", "status"}, {"De-identify", "profiles"}, {"Admin", "grants"}}
	for _, g := range groups {
		r.send(keyMsg("right"))
		r.expect(selMarker + g.first)
	}
	// Right on the last group stays there; left goes back one group.
	r.send(keyMsg("right"))
	r.expect(selMarker + "grants")
	r.send(keyMsg("left"))
	r.expect(selMarker + "profiles")
	// Left inside a group goes to its first place, then to the group before.
	r.send(keyMsg("down"))
	r.send(keyMsg("left"))
	r.expect(selMarker + "profiles")
	// Every place opens by enter on it.
	for range 6 {
		r.send(keyMsg("left"))
	}
	r.expect(selMarker + "catalog")
	r.send(keyMsg("enter"))
	r.expect("Patients of lab1")
	r.send(keyMsg("esc"))
	r.send(keyMsg("right"))
	r.send(keyMsg("enter"))
	r.expect("Receivers of lab1")
	r.send(keyMsg("esc"))
	// The bar and the help are the universal keys.
	r.send(keyMsg("?"))
	r.expect("Help: Tenant lab1", "left/right", "catalog")
	r.send(keyMsg("esc"))
	r.send(keyMsg("/"))
	if !r.m.bar.open {
		t.Errorf("/ did not open the command bar")
	}
}

// TestRowActionsByTab guards the menu over a list's row: tab opens the row's
// actions with their letters, the arrows choose one and enter does it on the
// row, and esc closes the menu without doing anything.
func TestRowActionsByTab(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 2) })
	r.key("1")
	r.expect("Tenants  [2 rows]")
	r.key("tab")
	r.expect("Actions on t000", selMarker+"a new", "d remove")
	r.key("esc")
	r.refuse("Actions on t000")
	r.expect("Tenants  [2 rows]")
	r.key("down", "tab", "down", "enter")
	r.expect("Delete tenant t001")
}

// TestDetailActionsByArrows guards a detail screen's actions: up and down
// choose among them and enter does the one chosen.
func TestDetailActionsByArrows(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "r", "enter")
	r.expect("Receiver scanner1", selMarker+"routes")
	r.key("down")
	r.expect(selMarker + "versions")
	r.key("enter")
	r.expect("Rule sets of scanner1")
}
