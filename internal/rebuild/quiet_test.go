// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// quietStore is a tenant database with no work: it counts the claims made
// of it and answers each with NotFound.
type quietStore struct {
	tenant.Pipeline
	claims atomic.Int64
}

// ClaimWork counts the call and finds nothing.
func (s *quietStore) ClaimWork(context.Context, string, string, time.Time, time.Duration) (tenant.Work, error) {
	s.claims.Add(1)
	return tenant.Work{}, fault.New(fault.NotFound, "no work")
}

// ReclaimWorkOfKinds reclaims nothing.
func (*quietStore) ReclaimWorkOfKinds(context.Context, []string, time.Time) (int, error) {
	return 0, nil
}

// ShadowsLeft lists none.
func (*quietStore) ShadowsLeft(context.Context) ([]string, error) { return nil, nil }

// quietTenants answers the one store.
type quietTenants struct{ st *quietStore }

// Names answers the one tenant.
func (quietTenants) Names(context.Context) ([]string, error) { return []string{"lab"}, nil }

// Store answers the quiet store.
func (q quietTenants) Store(string) (tenant.Store, error) { return q.st, nil }

// TestAQuietTenantBacksOffPastTheIdleMinuteAndWakesAtOnce guards the poll of
// a tenant with no work: its wait doubles up to MaxPollInterval, which is
// past the minute a tenant database keeps an idle connection, so the quiet
// tenant's store can close whole; and a poke, as the API makes after a job
// is made, ends the wait at once.
func TestAQuietTenantBacksOffPastTheIdleMinuteAndWakesAtOnce(t *testing.T) {
	if MaxPollInterval <= time.Minute {
		t.Errorf("MaxPollInterval is %v: a quiet tenant would look again before its database's idle minute is over", MaxPollInterval)
	}
	st := &quietStore{}
	sup := &Supervisor{units: make(chan struct{}, MaxUnits), cfg: Config{PollInterval: 10 * time.Millisecond, Now: time.Now, Tenants: quietTenants{st}, Logger: slog.New(slog.DiscardHandler)}, log: slog.New(slog.DiscardHandler),
		tenants: map[string]*tenantRun{}, poke: make(chan struct{}, 1), stop: make(chan struct{})}
	sup.hard, sup.cancel = context.WithCancel(context.Background())
	w := &tenantRun{sup: sup, name: "lab", log: slog.New(slog.DiscardHandler), poke: make(chan struct{}, 1), retired: make(chan struct{})}
	sup.wg.Add(1)
	go w.run()
	t.Cleanup(func() { w.retire(); sup.wg.Wait(); sup.cancel() })

	time.Sleep(700 * time.Millisecond)
	// Looks at 0, 10, 30, 70, 150, 310 and 630 ms; at a fixed wait, 70.
	before := st.claims.Load()
	if before > 10 {
		t.Errorf("%d looks in 700 ms by a tenant with no work, want about 7", before)
	}
	w.wake()
	deadline := time.Now().Add(300 * time.Millisecond) // the next look is 600 ms away
	for st.claims.Load() == before {
		if time.Now().After(deadline) {
			t.Fatal("a poke did not make the quiet tenant look for work at once")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
