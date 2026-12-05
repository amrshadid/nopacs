// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// countedTenants is the fixture's tenant that counts how often its database
// is asked for.
type countedTenants struct {
	oneTenant
	opens atomic.Int64
}

// Store counts the call.
func (c *countedTenants) Store(name string) (tenant.Store, error) {
	c.opens.Add(1)
	return c.oneTenant.Store(name)
}

// hooks returns how many webhook loops the tenant "lab" runs.
func hooks(s *Supervisor) int {
	s.mu.Lock()
	t := s.tenants["lab"]
	s.mu.Unlock()
	if t == nil {
		return 0
	}
	return t.hookCount()
}

// TestNextQuietDoublesUpToTheBound guards the backoff of a tenant that has
// nothing to deliver: the interval, then twice the last wait, up to
// MaxQuietInterval, which is past the minute a tenant database keeps an idle
// connection; an interval longer than the bound is kept.
func TestNextQuietDoublesUpToTheBound(t *testing.T) {
	var got []time.Duration
	for w := time.Duration(0); len(got) < 5; {
		w = nextQuiet(w, 30*time.Second)
		got = append(got, w)
	}
	want := []time.Duration{30 * time.Second, 60 * time.Second, 90 * time.Second, 90 * time.Second, 90 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("waits %v, want %v", got, want)
		}
	}
	if MaxQuietInterval <= time.Minute {
		t.Errorf("MaxQuietInterval %v does not pass a tenant database's idle minute", MaxQuietInterval)
	}
	if w := nextQuiet(time.Hour, time.Hour); w != time.Hour {
		t.Errorf("an interval of an hour backs off to %v, want the hour kept", w)
	}
}

// TestATenantWithoutWebhooksBacksOff guards the quiet tenant: listing its
// webhooks every Interval opened its database for ever, so each look that
// finds none doubles the wait.
func TestATenantWithoutWebhooksBacksOff(t *testing.T) {
	f := newFixture(t)
	cfg := f.config()
	counted := &countedTenants{oneTenant: oneTenant{st: f.raw}}
	cfg.Tenants = counted
	cfg.Interval = 20 * time.Millisecond
	f.start(cfg)
	time.Sleep(700 * time.Millisecond)
	// Looks at 0, 20, 60, 140, 300 and 620 ms; without the backoff, 35.
	if n := counted.opens.Load(); n > 10 {
		t.Errorf("%d looks at a tenant with no webhook in 700 ms, want about 6", n)
	}
}

// TestAPokeStartsAWebhookOnABackedOffTenant guards the wake: a webhook added
// to a tenant that is waiting out a long backoff, which the API pokes for,
// starts its loop at once, not at the end of the wait.
func TestAPokeStartsAWebhookOnABackedOffTenant(t *testing.T) {
	f := newFixture(t)
	cfg := f.config()
	cfg.Interval = 2 * time.Second
	s := f.start(cfg)
	time.Sleep(300 * time.Millisecond) // the first look is done; the next is two seconds away
	f.addWebhook("late", tenant.EventStorageSpace)
	if n := hooks(s); n != 0 {
		t.Fatalf("%d loops before the poke, want 0", n)
	}
	s.Poke("lab")
	deadline := time.Now().Add(500 * time.Millisecond)
	for hooks(s) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a poke did not start the new webhook's loop within 500 ms")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
