// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestRequestKeyAnswersNoSoonerThanTheFloor guards that a request made, and
// each refusal that answers as a call without a key (a tenant not listed,
// one that does not exist, a full one, an address outside the tenant's
// networks), is held until RequestKeyFloor after the call began, so their
// times do not tell them apart; and that a request not valid and one past
// key.request.per-address, which answer the same whatever tenant they name,
// are answered at once.
func TestRequestKeyAnswersNoSoonerThanTheFloor(t *testing.T) {
	e := newAskEnv(t, func(c *access.Config) {
		c.TenantNetworks = func(_ context.Context, tr access.TenantRef) (settings.Networks, error) {
			if tr.Name == "clinic" {
				return settings.Networks{netip.MustParsePrefix("10.0.0.0/8")}, nil
			}
			return nil, nil
		}
	})
	held := access.HoldKeyRequestAnswers(e.access)
	e.set(settings.KeyRequestTenants, "lab,ghost,clinic")
	e.set(settings.KeyRequestOpenPerTenant, "1")
	e.set(settings.KeyRequestPerAddress, "1")
	// before and after bracket the call: the answer is held until the
	// floor past its start, which lies between them, however long the
	// call's own work took on a loaded machine.
	var before, after time.Time
	var earlier int // answers held before the call
	request := func(remote string, ask access.KeyAsk) error {
		earlier = len(held())
		before = time.Now()
		_, err, _ := e.requestKey(remote, ask)
		after = time.Now()
		return err
	}
	wantHeld := func(what string, n int) {
		t.Helper()
		got := held()
		if len(got) != n {
			t.Fatalf("%s: %d answers held, want %d", what, len(got), n)
		}
		if n == earlier {
			return // answered at once: the call added no hold
		}
		if u := got[n-1]; u.Before(before.Add(access.RequestKeyFloor)) || u.After(after.Add(access.RequestKeyFloor)) {
			t.Fatalf("%s: held until %v past the call's start at the latest, want %v past it",
				what, u.Sub(before), access.RequestKeyFloor)
		}
	}
	if err := request("192.0.2.1:1", newAsker(t).ask("lab")); err != nil {
		t.Fatalf("a request made: %v", err)
	}
	wantHeld("a request made", 1)
	cases := []struct{ name, tenant string }{
		{"a tenant not listed", "other"},
		{"a tenant that does not exist", "ghost"},
		{"a full tenant", "lab"},
		{"an address outside the tenant's networks", "clinic"},
	}
	for i, c := range cases {
		remote := "192.0.2." + string(rune('2'+i)) + ":1"
		err := request(remote, newAsker(t).ask(c.tenant))
		wantErr(t, c.name, err, fault.Unauthenticated, access.MessageUnauthenticated)
		wantHeld(c.name, 2+i)
	}
	n := len(held())
	bad := newAsker(t).ask("other")
	bad.Holder = ""
	err := request("192.0.2.20:1", bad)
	wantErr(t, "a request not valid", err, fault.Invalid, "")
	wantHeld("a request not valid", n)
	// 192.0.2.20 asked once above, as many as key.request.per-address allows.
	err = request("192.0.2.20:1", newAsker(t).ask("other"))
	wantErr(t, "a request past key.request.per-address", err, fault.Exhausted, access.MessageTooManyRequests)
	wantHeld("a request past key.request.per-address", n)
}

// TestRequestKeyHoldEndsWithTheCall guards that a caller who goes away is
// not held to the floor: a refusal whose call was canceled is answered at
// once, so the hold keeps no goroutine waiting for no one.
func TestRequestKeyHoldEndsWithTheCall(t *testing.T) {
	e := newAskEnv(t)
	ctx, cancel := context.WithCancel(access.KeylessCall(e.ctx, access.APIKey(""), askFacts(methodAsk, "192.0.2.9:1")))
	cancel()
	start := time.Now()
	_, err := e.access.RequestKey(ctx, askFacts(methodAsk, "192.0.2.9:1"), newAsker(t).ask("other"))
	elapsed := time.Since(start)
	wantErr(t, "a canceled request on a tenant not listed", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if elapsed >= access.RequestKeyFloor {
		t.Fatalf("a canceled call was held %v, want an answer at once", elapsed)
	}
}
