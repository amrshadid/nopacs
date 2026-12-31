// SPDX-License-Identifier: Apache-2.0

package supervise_test

import (
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceiversMoveTogetherWhenTheDefaultAddressChanges guards the receivers
// that listen on the installation's default address, which may share a port:
// when the setting changes they all stop before the first starts again, on the
// new address, so no two are on different ones; one with an address of its own
// goes on. Each is announced before the first is started, and forgotten once
// it is disabled.
func TestReceiversMoveTogetherWhenTheDefaultAddressChanges(t *testing.T) {
	r := newRig(t)
	set := func(v string) {
		r.inst.mu.Lock()
		r.inst.v["receiver.bind-addresses"] = v
		r.inst.mu.Unlock()
	}
	set("192.0.2.1,192.0.2.3")
	r.add("a", 11112, true)
	r.add("b", 11113, true)
	if _, err := r.ts.pipe().CreateReceiver(t.Context(), tenant.Receiver{Name: "own", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{Port: 11114, BindAddress: "192.0.2.3", AETitle: "OWN", AnyCaller: true}}, t0, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	r.start()
	all := func() bool { return r.isUp("a")() && r.isUp("b")() && r.isUp("own")() }
	r.waitFor("all up", all)
	want := []string{"expect a@192.0.2.1", "expect b@192.0.2.1", "expect own@192.0.2.3", "start a@192.0.2.1", "start b@192.0.2.1", "start own@192.0.2.3"}
	if got := r.toldSince(0); !slices.Equal(got, want) {
		t.Errorf("at the start: %q, want %q", got, want)
	}
	n := len(want)
	set("192.0.2.2,192.0.2.3")
	r.waitFor("both on the new address", func() bool { return len(r.toldSince(n)) >= 6 && all() })
	got := r.toldSince(n)
	slices.Sort(got[:2]) // stopped side by side
	if want := []string{"stop a@192.0.2.1", "stop b@192.0.2.1", "expect a@192.0.2.2", "expect b@192.0.2.2", "start a@192.0.2.2", "start b@192.0.2.2"}; !slices.Equal(got, want) {
		t.Errorf("after the change: %q, want %q", got, want)
	}
	n += len(got)
	r.set(tenant.Receiver{Name: "a"}, tenant.FieldEnabled)
	r.waitFor("a to be disabled", func() bool { return len(r.toldSince(n)) >= 2 })
	if got := r.toldSince(n); !slices.Equal(got, []string{"stop a@192.0.2.2", "forget a@192.0.2.2"}) {
		t.Errorf("after a disable: %q", got)
	}
}
