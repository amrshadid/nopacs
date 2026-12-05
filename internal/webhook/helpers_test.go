// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fixtureTenantID is the fixture tenant's id, which its secrets are sealed
// under.
const fixtureTenantID = "T0000000000001"

// clock is a clock a test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the time now.
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// add moves the clock forward.
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// installation is the installation's settings as a test sets them.
type installation struct {
	mu    sync.Mutex
	dests settings.Destinations
	plain bool
}

// WebhookDestinations implements Installation.
func (i *installation) WebhookDestinations(context.Context) (settings.Destinations, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.dests, nil
}

// WebhookAllowPlainHTTP implements Installation.
func (i *installation) WebhookAllowPlainHTTP(context.Context) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.plain, nil
}

// oneTenant is an installation of the one tenant "lab".
type oneTenant struct{ st tenant.Store }

// Names implements Tenants.
func (o oneTenant) Names(context.Context) ([]string, error) { return []string{"lab"}, nil }

// Store implements Tenants.
func (o oneTenant) Store(string) (tenant.Store, error) { return o.st, nil }

// feedStore is the fixture's tenant database as the tests use it.
type feedStore interface {
	Store
	tenant.Webhooks
	tenant.Events
}

// delivery is one request an endpoint received.
type delivery struct {
	id, timestamp, signature string
	body                     []byte
	// method, uri, contentType and authorization are the request's method,
	// path and query, Content-Type and Authorization.
	method, uri, contentType, authorization string
}

// endpoint is a platform's endpoint over TLS: it records each request and
// answers what answer says for it, 204 when answer is nil.
type endpoint struct {
	srv    *httptest.Server
	mu     sync.Mutex
	got    []delivery
	answer func(n int, d delivery) (int, http.Header)
	// open and closed count the connections open now and closed so far.
	open, closed int
}

// newEndpoint starts an endpoint, closed when t ends.
func newEndpoint(t *testing.T) *endpoint {
	e := &endpoint{}
	e.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d := delivery{id: r.Header.Get("webhook-id"), timestamp: r.Header.Get("webhook-timestamp"),
			signature: r.Header.Get("webhook-signature"), body: body, method: r.Method, uri: r.URL.RequestURI(),
			contentType: r.Header.Get("Content-Type"), authorization: r.Header.Get("Authorization")}
		e.mu.Lock()
		e.got = append(e.got, d)
		n := len(e.got)
		answer := e.answer
		e.mu.Unlock()
		code, h := http.StatusNoContent, http.Header(nil)
		if answer != nil {
			code, h = answer(n, d)
		}
		for k, v := range h {
			w.Header()[k] = v
		}
		w.WriteHeader(code)
	}))
	e.srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch s {
		case http.StateNew:
			e.open++
		case http.StateClosed, http.StateHijacked:
			e.open--
			e.closed++
		}
	}
	e.srv.StartTLS()
	t.Cleanup(e.srv.Close)
	return e
}

// connections returns the connections open now and closed so far.
func (e *endpoint) connections() (open, closed int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.open, e.closed
}

// deliveries returns what the endpoint received so far.
func (e *endpoint) deliveries() []delivery {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]delivery(nil), e.got...)
}

// port returns the endpoint's port.
func (e *endpoint) port() int {
	return int(netip.MustParseAddrPort(e.srv.Listener.Addr().String()).Port())
}

// fixture is a tenant's SQLite database, the installation's key and
// settings, and an endpoint, for a supervisor over them.
type fixture struct {
	t     *testing.T
	ctx   context.Context
	st    feedStore
	raw   tenant.Store
	keys  *secret.Keys
	inst  *installation
	clock *clock
	ep    *endpoint
	seq   int
	// wakes counts the supervisor's wakes of the tenant's feed.
	wakes int
	mu    sync.Mutex
}

// newFixture makes the tenant "lab" and an endpoint the installation lets
// webhooks reach.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: context.Background(), inst: &installation{}, clock: &clock{now: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)}}
	s, err := (driver.SQLiteTenants{DataDir: dir}).Open(f.ctx, fixtureTenantID, "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.st, f.raw = s.(feedStore), s
	keyFile := filepath.Join(dir, "nopacs.key")
	if err := secret.CreateKeyFile(keyFile); err != nil {
		t.Fatal(err)
	}
	if f.keys, err = secret.LoadKeyFile(keyFile); err != nil {
		t.Fatal(err)
	}
	f.ep = newEndpoint(t)
	f.allow("127.0.0.1 ports=" + strconv.Itoa(f.ep.port()))
	return f
}

// allow sets webhook.destinations.
func (f *fixture) allow(v string) {
	f.t.Helper()
	d, err := settings.ParseDestinations(v)
	if err != nil {
		f.t.Fatal(err)
	}
	f.inst.mu.Lock()
	f.inst.dests = d
	f.inst.mu.Unlock()
}

// audit returns an audit entry with a fresh id.
func (f *fixture) audit() master.AuditEntry {
	f.mu.Lock()
	f.seq++
	n := f.seq
	f.mu.Unlock()
	return master.AuditEntry{ID: "A" + strconv.Itoa(1000000000+n), Time: f.clock.Now(), KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000",
		Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone}
}

// addWebhook adds a webhook to the endpoint delivering types, with a secret
// sealed under the installation key, and returns the secret.
func (f *fixture) addWebhook(name string, types ...tenant.EventType) secret.WebhookSecret {
	f.t.Helper()
	sec, err := secret.MakeWebhookSecret()
	if err != nil {
		f.t.Fatal(err)
	}
	sealed, err := place.SealWebhookSecret(f.keys, fixtureTenantID, name, 1, sec)
	if err != nil {
		f.t.Fatal(err)
	}
	cursor, err := f.st.EventCursor(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.AddWebhook(f.ctx, tenant.NewWebhook{Name: name, URL: f.ep.srv.URL + "/hooks/" + name, EventTypes: types,
		Cursor: cursor, Sealed: sealed, Now: f.clock.Now()}, f.audit(), nil); err != nil {
		f.t.Fatal(err)
	}
	return sec
}

// space appends n storage_space events and returns their cursors.
func (f *fixture) space(n int) []string {
	f.t.Helper()
	before, err := f.st.EventCursor(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	batch := make([]tenant.EventAppend, n)
	for i := range batch {
		free := int64(i)
		e, err := tenant.NewEvent(&tenant.StorageSpaceChanged{Storage: "main", State: tenant.StorageNearlyFull, UsedBytes: 1 << 30, FreeBytes: &free}, f.clock.Now())
		if err != nil {
			f.t.Fatal(err)
		}
		f.seq++
		batch[i] = tenant.EventAppend{Key: "k" + strconv.Itoa(f.seq), Event: e}
	}
	if _, err := f.st.AppendEvents(f.ctx, batch); err != nil {
		f.t.Fatal(err)
	}
	page, err := f.st.ReadEvents(f.ctx, before, nil, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range page.Events {
		out = append(out, e.Cursor)
	}
	return out
}

// config returns a supervisor's configuration over the fixture.
func (f *fixture) config() Config {
	roots := x509.NewCertPool()
	roots.AddCert(f.ep.srv.Certificate())
	return Config{
		Tenants: oneTenant{st: f.raw}, Installation: f.inst, Keys: f.keys,
		TenantID: func(context.Context, string) (string, error) { return fixtureTenantID, nil },
		EventJSON: func(_ string, e tenant.Event) ([]byte, error) {
			return json.Marshal(map[string]string{"cursor": e.Cursor, "type": string(e.Type)})
		},
		Wake: func(string) {
			f.mu.Lock()
			f.wakes++
			f.mu.Unlock()
		},
		Interval: time.Hour, PollInterval: 20 * time.Millisecond,
		seams: seams{now: f.clock.Now, random: func() float64 { return 0.5 }, tls: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
	}
}

// start starts a supervisor with cfg, stopped when the test ends.
func (f *fixture) start(cfg Config) *Supervisor {
	f.t.Helper()
	s, err := New(cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := s.Start(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = s.Stop(context.Background()) })
	return s
}

// waitFor polls cond until it holds or the bound passes, poking the
// supervisor each time.
func (f *fixture) waitFor(s *Supervisor, what string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			f.t.Fatalf("%s did not happen in time", what)
		}
		s.Poke("lab")
		time.Sleep(10 * time.Millisecond)
	}
}

// webhook reads a webhook.
func (f *fixture) webhook(name string) tenant.Webhook {
	f.t.Helper()
	w, err := f.st.Webhook(f.ctx, name)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}
