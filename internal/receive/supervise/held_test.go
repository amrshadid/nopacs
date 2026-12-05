// SPDX-License-Identifier: Apache-2.0

package supervise_test

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAFencedTenantStopsItsListeners guards a tenant held read only by a
// fence: its listeners are stopped, so the port is free for the
// installation that owns the tenant now, its receivers say down with the
// fence named, and a reclaim starts them again. Left listening, a
// modality would be answered a transient reject and retry without end.
func TestAFencedTenantStopsItsListeners(t *testing.T) {
	r := newRig(t)
	r.add("ct", 11112, true)
	r.start()
	r.waitFor("ct up", r.isUp("ct"))

	r.ts.hold(master.ReadOnlyError("lab", master.StateFenced, ""))
	r.waitFor("ct stopped", func() bool { return len(r.running("ct")) == 0 })
	r.waitFor("ct down for the fence", func() bool {
		h := r.health("ct")
		return h.State == tenant.ReceiverDown && h.Reason == tenant.DownTenantNotReady && h.Detail == tenant.PhraseTenantFenced
	})

	r.ts.hold(nil)
	r.waitFor("ct up after the reclaim", r.isUp("ct"))
	if made, running := len(r.made("ct")), len(r.running("ct")); made != 2 || running != 1 {
		t.Fatalf("%d listeners made, %d running; want 2 made, 1 running", made, running)
	}
}

// TestAMovedTenantAtStartListensNowhere guards a server started while its
// tenant is handed to another installation by an export: no listener is
// made, and each receiver says why instead of starting forever.
func TestAMovedTenantAtStartListensNowhere(t *testing.T) {
	r := newRig(t)
	r.add("ct", 11112, true)
	r.ts.hold(master.ReadOnlyError("lab", master.StateMoved, ""))
	r.start()
	r.waitFor("ct down for the move", func() bool {
		h := r.health("ct")
		return h.State == tenant.ReceiverDown && h.Detail == tenant.PhraseTenantMoved
	})
	if n := len(r.made("ct")); n != 0 {
		t.Fatalf("%d listeners made for a moved tenant", n)
	}
}
