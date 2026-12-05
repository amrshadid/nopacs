// SPDX-License-Identifier: Apache-2.0

package supervise_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestACommitmentChangeRestartsTheListener guards that the storage
// commitment block reaches the running listener, which fixes what it
// negotiates and whom it answers when it starts: adding the block, taking a
// caller off it, and removing it each stop the listener and start one from
// the new row, so a caller taken off is refused at once.
func TestACommitmentChangeRestartsTheListener(t *testing.T) {
	r := newRig(t)
	r.add("ct", 11113, true)
	r.start()
	r.waitFor("ct up", r.isUp("ct"))
	block := func(callers ...string) *tenant.Commitment {
		c := &tenant.Commitment{Wait: 10 * time.Second}
		for _, a := range callers {
			c.Callers = append(c.Callers, tenant.CallerRule{CallingAETitle: a, AddressRange: "127.0.0.0/8"})
		}
		return c
	}
	for _, step := range []struct {
		what string
		c    *tenant.Commitment
	}{
		{"the block added", block("CT1", "MR1")},
		{"a caller taken off", block("CT1")},
		{"the block removed", nil},
	} {
		before := r.running("ct")[0]
		r.set(tenant.Receiver{Name: "ct", DIMSE: tenant.DIMSEReceiver{Commitment: step.c}}, tenant.FieldDIMSECommitment)
		r.waitFor("a listener with "+step.what, func() bool {
			l := r.running("ct")
			return before.stopped.Load() && len(l) == 1 && l[0].spec.Receiver.DIMSE.Commitment.Equal(step.c) && r.isUp("ct")()
		})
	}
}
