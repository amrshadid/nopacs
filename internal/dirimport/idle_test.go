// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// emptyTenants is an installation of tenants with no import work: every
// claim finds nothing.
type emptyTenants struct {
	names  []string
	claims atomic.Int64
}

// Names answers the tenants.
func (e *emptyTenants) Names(context.Context) ([]string, error) { return e.names, nil }

// Store answers a database that holds no work and counts every claim.
func (e *emptyTenants) Store(string) (tenant.Store, error) { return &emptyStore{e: e}, nil }

// emptyStore is a tenant database with no jobs and no work.
type emptyStore struct {
	tenant.Pipeline
	e *emptyTenants
}

// ClaimWork counts the call and finds nothing.
func (s *emptyStore) ClaimWork(context.Context, string, string, time.Time, time.Duration) (tenant.Work, error) {
	s.e.claims.Add(1)
	return tenant.Work{}, fault.New(fault.NotFound, "no work")
}

// ReclaimWorkOfKinds reclaims nothing.
func (*emptyStore) ReclaimWorkOfKinds(context.Context, []string, time.Time) (int, error) {
	return 0, nil
}

// ListJobs lists no jobs.
func (*emptyStore) ListJobs(context.Context, tenant.JobFilter, master.Page) ([]tenant.Job, string, error) {
	return nil, "", nil
}

// TestIdleTenantsDoNotWakeEachOther guards the claim that finds nothing: it
// gave its place back by waking every tenant, so with two tenants each
// empty look woke the other without end and an idle server spun on claims
// (tens of thousands a second). A look that finds nothing wakes no one.
func TestIdleTenantsDoNotWakeEachOther(t *testing.T) {
	cfg := bareConfig()
	tenants := &emptyTenants{names: []string{"a", "b"}}
	cfg.Tenants = tenants
	units := &fakeSettings{}
	units.maxUnits.Store(4)
	cfg.Installation = units
	cfg.TenantSettings = func(tenant.Store) TenantSettings { return units }
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := tenants.claims.Load(); n > 10 {
		t.Errorf("%d claims in a second by two idle tenants, want a handful", n)
	}
}

// TestAPlaceFreedUnderAWaiterWakesIt guards the one wake an empty look
// keeps: a tenant refused a place because another's claim held it must look
// again when the claim finds nothing, or it would wait out its poll for a
// place that is free.
func TestAPlaceFreedUnderAWaiterWakesIt(t *testing.T) {
	s, err := New(bareConfig())
	if err != nil {
		t.Fatal(err)
	}
	w := &tenantRun{sup: s, name: "lab", log: slog.New(slog.DiscardHandler), poke: make(chan struct{}, 1), retired: make(chan struct{})}
	s.tenants["lab"] = w

	if !s.reserve(1) {
		t.Fatal("the first place was refused")
	}
	s.unreserve()
	if len(w.poke) != 0 {
		t.Error("a place given back with no one refused woke a tenant")
	}

	if !s.reserve(1) || s.reserve(1) {
		t.Fatal("the limit of one place was not held")
	}
	s.unreserve()
	if len(w.poke) != 1 {
		t.Error("a place given back under a refused tenant woke no one")
	}
}

// TestAQuietTenantBacksOffPastTheIdleMinuteAndWakesAtOnce guards the poll of
// a tenant with no work: its wait doubles up to MaxPollInterval, which is
// past the minute a tenant database keeps an idle connection, so the quiet
// tenant's store can close whole; and a poke, as the API makes after a job
// is made, ends the wait at once.
func TestAQuietTenantBacksOffPastTheIdleMinuteAndWakesAtOnce(t *testing.T) {
	if MaxPollInterval <= time.Minute {
		t.Errorf("MaxPollInterval is %v: a quiet tenant would look again before its database's idle minute is over", MaxPollInterval)
	}
	cfg := bareConfig()
	tenants := &emptyTenants{names: []string{"lab"}}
	cfg.Tenants = tenants
	units := &fakeSettings{}
	units.maxUnits.Store(4)
	cfg.Installation = units
	cfg.TenantSettings = func(tenant.Store) TenantSettings { return units }
	cfg.PollInterval = 10 * time.Millisecond
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	time.Sleep(700 * time.Millisecond)
	// Looks at 0, 10, 30, 70, 150, 310 and 630 ms; at a fixed wait, 70.
	before := tenants.claims.Load()
	if before > 10 {
		t.Errorf("%d looks in 700 ms by a tenant with no work, want about 7", before)
	}
	s.Poke("lab")
	deadline := time.Now().Add(300 * time.Millisecond) // the next look is 600 ms away
	for tenants.claims.Load() == before {
		if time.Now().After(deadline) {
			t.Fatal("a poke did not make the quiet tenant look for work at once")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
