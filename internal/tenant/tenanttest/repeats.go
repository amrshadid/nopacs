// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// testRequestRepeats guards the claim of a request id a change's entry
// carries in a tenant's store, as the master's suite does in the master's:
// a second change of the same key, method and id within the window is a
// Conflict naming what the first made and its request's fingerprint, and changes nothing; another key is
// its own; past the window the id is free again; and changes with one
// claim at once make one change, each other refused naming it.
func testRequestRepeats(e *env) {
	set := func(value, key, id string, at time.Time) error {
		a := e.audit()
		a.Time, a.KeyID, a.Object = at, key, "repeat.object-"+value
		a.ClaimFingerprint = "fp-" + value
		a = a.WithDetails(master.DetailClientRequestID, id)
		return e.s.SetSetting(e.ctx, "repeat.test", value, a, nil)
	}
	e.ok("SetSetting, first", set("1", "K1234567890a", "req-a", T0))
	err := set("2", "K1234567890a", "req-a", T0.Add(time.Minute))
	var rep *master.RequestRepeated
	if fault.KindOf(err) != fault.Conflict || !errors.As(err, &rep) || rep.Result != "repeat.object-1" || rep.Fingerprint != "fp-1" {
		e.Errorf("SetSetting, repeated: %v (%+v), want Conflict naming repeat.object-1 and its fingerprint", err, rep)
	}
	if v, err := e.s.Setting(e.ctx, "repeat.test"); err != nil || v != "1" {
		e.Errorf("the repeated change was made: %q, %v", v, err)
	}
	if rc, ok := e.s.(master.RequestClaims); !ok {
		e.Errorf("the store reads no request claims")
	} else if r, err := rc.RequestClaim(e.ctx, "key:K1234567890a", "Test", "req-a", T0); err != nil || r != (master.Claim{Result: "repeat.object-1", Fingerprint: "fp-1"}) {
		e.Errorf("RequestClaim = %+v, %v; want repeat.object-1 and fp-1", r, err)
	}
	e.ok("SetSetting, another key", set("3", "K1234567890b", "req-a", T0.Add(time.Minute)))
	e.ok("SetSetting, past the window", set("4", "K1234567890a", "req-a", T0.Add(master.RequestRepeatWindow+time.Minute)))

	// Eight changes with one claim at once: one is made, and each other is
	// refused with the claim the first took, never a failure of its own, so
	// the API answers every racing retry what the first made.
	const racing = 8
	errs := make([]error, racing)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = set("race-"+strconv.Itoa(i), "K1234567890c", "req-race", T0.Add(2*master.RequestRepeatWindow))
		}()
	}
	close(start)
	wg.Wait()
	made, winner := 0, ""
	for i, err := range errs {
		if err == nil {
			made++
			winner = "repeat.object-race-" + strconv.Itoa(i)
		}
	}
	if made != 1 {
		e.Fatalf("%d of %d racing changes with one claim were made (%v), want 1", made, racing, errs)
	}
	for i, err := range errs {
		var lost *master.RequestRepeated
		if err != nil && (fault.KindOf(err) != fault.Conflict || !errors.As(err, &lost) || lost.Result != winner) {
			e.Errorf("racing change %d: %v, want a Conflict naming %s", i, err, winner)
		}
	}
}
