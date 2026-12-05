// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Supervisor runs every tenant's webhook deliveries. Make it with New, run
// it with Start, end it with Stop.
type Supervisor struct {
	cfg Config
	log *slog.Logger

	mu      sync.Mutex
	tenants map[string]*tenantRun
	started bool
	stopped bool

	poke chan struct{}
	stop chan struct{}
	// hard ends every request in flight, at Stop.
	hard   context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New checks cfg and returns a supervisor that runs nothing until Start.
func New(cfg Config) (*Supervisor, error) {
	cfg, err := cfg.check()
	if err != nil {
		return nil, err
	}
	s := &Supervisor{cfg: cfg, log: cfg.Logger, tenants: map[string]*tenantRun{}, poke: make(chan struct{}, 1), stop: make(chan struct{})}
	s.hard, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Start starts the reading of the tenants, which starts a worker for each;
// it returns without waiting for them. A second Start is an error.
func (s *Supervisor) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return fault.New(fault.Internal, "webhook: the supervisor is already running")
	}
	s.started = true
	s.wg.Add(1)
	go s.run()
	return nil
}

// Stop stops every worker, cutting a request in flight: its event was not
// recorded as delivered, so it is delivered again, with the same
// webhook-id, after the next start (at least once). It returns once all
// have ended, or when ctx ends.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.stopped || !s.started {
		s.stopped = true
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	s.mu.Unlock()
	close(s.stop)
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fault.Wrap(fault.Unavailable, ctx.Err(), "the webhooks' deliveries did not all stop in time")
	}
}

// Poke makes the tenant named name read its webhooks, and every idle one
// read its feed, at once: the API calls it after every change of a tenant's
// webhooks. It never blocks.
func (s *Supervisor) Poke(name string) {
	s.mu.Lock()
	t := s.tenants[name]
	s.mu.Unlock()
	if t != nil {
		t.wake()
		return
	}
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// TenantRemoved makes the supervisor read the list of tenants at once. It
// never blocks.
func (s *Supervisor) TenantRemoved(string) {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// run reads the list of tenants every Interval, or when poked, starts a
// worker for each new tenant and retires the worker of each one gone.
func (s *Supervisor) run() {
	defer s.wg.Done()
	for {
		s.syncTenants()
		t := time.NewTimer(s.cfg.Interval)
		select {
		case <-s.stop:
			t.Stop()
			s.retireAll()
			return
		case <-s.poke:
		case <-t.C:
		}
		t.Stop()
	}
}

// syncTenants starts a worker for each tenant the list holds that has none,
// and retires the worker of each tenant the list no longer holds. A list
// that cannot be read changes nothing.
func (s *Supervisor) syncTenants() {
	ctx, cancel := context.WithTimeout(s.hard, opTimeout)
	defer cancel()
	names, err := s.cfg.Tenants.Names(ctx)
	if err != nil {
		s.log.Warn("webhooks: the list of tenants could not be read; nothing changes", "reason", fault.Message(err))
		return
	}
	if s.cfg.InstallationFeed != nil {
		// The installation's webhooks run beside the tenants', under the
		// one name no tenant has.
		names = append(names, InstallationName)
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	for _, n := range names {
		if s.tenants[n] != nil {
			continue
		}
		t := newTenantRun(s, n)
		s.tenants[n] = t
		s.wg.Add(1)
		go t.run()
	}
	for n, t := range s.tenants {
		if !want[n] {
			delete(s.tenants, n)
			t.retire()
		}
	}
}

// retireAll retires every tenant's worker, at Stop.
func (s *Supervisor) retireAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n, t := range s.tenants {
		delete(s.tenants, n)
		t.retire()
	}
}

// InstallationName is the name the installation's webhooks run, are poked
// and are tested under: the empty name, which no tenant has, and which a
// request for the installation's webhooks names (an empty tenant).
const InstallationName = ""

// tenantID returns the id a tenant's webhooks' secrets are sealed under:
// the tenant's, or none for the installation's (place.WebhookSecretContext).
func (s *Supervisor) tenantID(ctx context.Context, name string) (string, error) {
	if name == InstallationName {
		return "", nil
	}
	return s.cfg.TenantID(ctx, name)
}

// bodyTenant is the tenant a delivery's body names for ev, read from the
// feed of the tenant named name: that tenant's; for the installation's, the
// tenant a copied change of configuration was made in, or none.
func bodyTenant(name string, ev tenant.Event) string {
	if name != InstallationName {
		return name
	}
	if c, ok := ev.Payload.(*tenant.ConfigChanged); ok {
		return c.Tenant
	}
	return ""
}

// store returns the tenant's database as delivery reads it; for
// InstallationName, the installation's feed.
func (s *Supervisor) store(name string) (Store, error) {
	if name == InstallationName {
		if s.cfg.InstallationFeed == nil {
			return nil, fault.New(fault.NotFound, "webhook: this server delivers no installation webhooks")
		}
		return s.cfg.InstallationFeed, nil
	}
	st, err := s.cfg.Tenants.Store(name)
	if err != nil {
		return nil, err
	}
	w, ok := st.(Store)
	if !ok {
		return nil, fault.New(fault.Internal, "webhook: the tenant's database keeps no webhooks")
	}
	return w, nil
}

// openSecret opens one sealed secret version of a webhook.
func openSecret(k Keys, tenantID, webhook string, x tenant.WebhookSecret) (secret.WebhookSecret, error) {
	return place.OpenWebhookSecret(k, tenantID, webhook, x.Version, x.Sealed)
}
