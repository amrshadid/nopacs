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
		r.expect("Tenant lab1", selMarker+"c catalog")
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
// marked so it reads without color, enter opens the selected one, and the
// letters still open theirs.
func TestTenantPlacesAreAnArrowList(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter")
	r.expect(selMarker + "c catalog")
	r.key("down")
	r.expect(selMarker + "N nodes")
	r.refuse(selMarker + "c catalog")
	r.key("up", "up")
	r.expect(selMarker + "c catalog")
	r.key("down", "down", "down")
	r.expect(selMarker + "r receivers")
	r.key("enter")
	r.expect("Receivers of lab1", "scanner1")
	r.key("esc")
	r.expect(selMarker + "r receivers")
	r.key("o")
	r.expect("Storages of lab1")
}

// TestRowActionsByTab guards the menu over a list's row: tab opens the row's
// actions with their letters, the arrows choose one and enter does it on the
// row, and esc closes the menu without doing anything.
func TestRowActionsByTab(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 2) })
	r.key("1")
	r.expect("Tenants  [2 rows]")
	r.key("tab")
	r.expect("Actions on t000", selMarker+"n new", "d remove")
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
	r.expect("Receiver scanner1", selMarker+"r routes")
	r.key("down")
	r.expect(selMarker + "v versions")
	r.key("enter")
	r.expect("Rule sets of scanner1")
}
