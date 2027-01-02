// SPDX-License-Identifier: Apache-2.0

package supervise_test

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAQueryRetrieveChangeRestartsTheListener guards that the
// Query/Retrieve block reaches the running listener, which fixes what it
// negotiates and whom it answers when it starts: adding the block, taking a
// caller off it, leaving a caller no destination, and removing it each stop
// the listener and start one from the new row, so a caller taken off is
// refused at once.
func TestAQueryRetrieveChangeRestartsTheListener(t *testing.T) {
	r := newRig(t)
	r.add("ct", 11112, true)
	r.start()
	r.waitFor("ct up", r.isUp("ct"))
	block := func(callers ...string) *tenant.QueryRetrieve {
		q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, AllowIdentified: true}
		for _, c := range callers {
			q.Callers = append(q.Callers, tenant.QRCaller{CallerRule: tenant.CallerRule{CallingAETitle: c, AddressRange: "127.0.0.0/8"}})
		}
		return q
	}
	narrowed := func(q *tenant.QueryRetrieve) *tenant.QueryRetrieve {
		q.Callers[0].Destinations = &tenant.QRCallerDestinations{}
		return q
	}
	for _, step := range []struct {
		what string
		q    *tenant.QueryRetrieve
	}{
		{"the block added", block("VIEWER", "WS1")},
		{"a caller taken off", block("VIEWER")},
		{"a caller left no destination", narrowed(block("VIEWER"))},
		{"the block removed", nil},
	} {
		before := r.running("ct")[0]
		r.set(tenant.Receiver{Name: "ct", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: step.q}}, tenant.FieldDIMSEQueryRetrieve)
		r.waitFor("a listener with "+step.what, func() bool {
			l := r.running("ct")
			return before.stopped.Load() && len(l) == 1 && l[0].spec.Receiver.DIMSE.QueryRetrieve.Equal(step.q) && r.isUp("ct")()
		})
	}
}
