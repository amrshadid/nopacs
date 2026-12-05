// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// idleFlaky is the test driver as a file-backed driver is: its stores close
// idle connections after a minute, so the registry may skip a ready tenant's
// timer check until then.
type idleFlaky struct{ *flaky }

// IdleClose implements IdleCloser.
func (idleFlaky) IdleClose() time.Duration { return time.Minute }

// TestAQuietReadyTenantIsCheckedOnlyAfterItsIdleTime guards the files a
// quiet tenant holds: a ping opens a connection, so a check at every round
// kept each quiet SQLite tenant's database open for as long as it was
// served. A ready tenant of a driver that closes idle connections is not
// checked before the idle time and half a round have passed; one that is
// not ready is checked at every round; a driver that does not close idle
// connections is checked at every round.
func TestAQuietReadyTenantIsCheckedOnlyAfterItsIdleTime(t *testing.T) {
	const round = 30 * time.Second
	e := newEnv(t)
	cfg := e.config()
	cfg.Interval = round
	cfg.Drivers[flakyDriver] = idleFlaky{e.flaky}
	r := e.newRegistry(cfg)
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.create(r, "t1", "lab", flakyDriver, flakyAddress("lab"))
	if st, _ := r.State("lab"); st.State != master.StateReady {
		t.Fatalf("lab is %s, want ready", st.State)
	}
	e.flaky.set("lab", down)
	for _, at := range []time.Duration{round, round} { // 30 s and 60 s after the open
		e.clock.Add(at)
		checkNow(r)
		if st, _ := r.State("lab"); st.State != master.StateReady {
			t.Fatalf("a quiet ready tenant was checked %v after its last answer: %s", at, st.State)
		}
	}
	e.clock.Add(round) // 90 s: past the idle minute and half a round
	checkNow(r)
	if st, _ := r.State("lab"); st.State != master.StateUnreachable {
		t.Fatalf("a quiet ready tenant that went down is %s after 90 s, want unreachable", st.State)
	}
	// Not ready: checked at every round, so its return is seen at once.
	e.flaky.set("lab", up)
	e.clock.Add(round)
	checkNow(r)
	if st, _ := r.State("lab"); st.State != master.StateReady {
		t.Fatalf("an unreachable tenant that came back is %s one round later, want ready", st.State)
	}
}

// TestAReadyTenantOfADriverWithoutIdleClosingIsCheckedEveryRound guards the
// other side of the skip: a driver that does not close idle connections
// (a database reached over the network) is pinged at every round, so a
// database that goes down is seen within one round.
func TestAReadyTenantOfADriverWithoutIdleClosingIsCheckedEveryRound(t *testing.T) {
	e := newEnv(t)
	cfg := e.config()
	cfg.Interval = 30 * time.Second
	r := e.newRegistry(cfg)
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.create(r, "t1", "lab", flakyDriver, flakyAddress("lab"))
	e.flaky.set("lab", down)
	e.clock.Add(30 * time.Second)
	checkNow(r)
	if st, _ := r.State("lab"); st.State != master.StateUnreachable {
		t.Fatalf("a tenant that went down is %s one round later, want unreachable", st.State)
	}
}
