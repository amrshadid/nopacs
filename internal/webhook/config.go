// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"crypto/tls"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/dialer"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fhir"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Tenants is where the supervisor learns which tenants exist and reaches
// each one's database.
type Tenants interface {
	// Names returns the names of every tenant of the installation.
	Names(ctx context.Context) ([]string, error)
	// Store returns the open database of the tenant named name. A tenant
	// that is not ready is an error.
	Store(name string) (tenant.Store, error)
}

// Store is what delivery needs of a tenant's database: its webhooks and its
// event feed. A driver's tenant store is one.
type Store interface {
	// Webhook is tenant.Webhooks.Webhook.
	Webhook(ctx context.Context, name string) (tenant.Webhook, error)
	// ListWebhooks is tenant.Webhooks.ListWebhooks.
	ListWebhooks(ctx context.Context, page master.Page) ([]tenant.Webhook, string, error)
	tenant.WebhookDeliveries
	// ReadEvents reads the feed (tenant.Events.ReadEvents).
	ReadEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error)
}

// Installation is what the installation's settings say of webhooks, read
// live at each delivery: package settingvalue's Reader is one.
type Installation interface {
	// WebhookDestinations returns webhook.destinations.
	WebhookDestinations(ctx context.Context) (settings.Destinations, error)
	// WebhookAllowPlainHTTP returns webhook.allow-plain-http.
	WebhookAllowPlainHTTP(ctx context.Context) (bool, error)
}

// Keys opens a sealed webhook secret (secret.Keys).
type Keys interface {
	// Open returns what sealed holds, or an error unless it was sealed
	// bound to context.
	Open(context string, sealed []byte) ([]byte, error)
}

// The defaults and fixed bounds of delivery.
const (
	// DefaultInterval is how often each tenant's webhooks are listed again,
	// and the list of tenants: a backstop, since the API pokes the
	// supervisor after every change of a tenant's webhooks.
	DefaultInterval = 30 * time.Second
	// MaxQuietInterval bounds the wait of a tenant that has no webhook, and
	// of a webhook that is not active (paused, disabled, expired): each look
	// that finds nothing to do doubles the wait from Interval up to this,
	// which is longer than a tenant database's idle connection time (a
	// minute), so a tenant with nothing to deliver stops touching its
	// database between looks and its connections close. A change of the
	// tenant's webhooks, which the API pokes, ends the wait at once.
	MaxQuietInterval = 90 * time.Second
	// DefaultPollInterval is how often an active webhook with nothing to
	// deliver reads its feed again, which bounds how late an event is
	// delivered after its commit.
	DefaultPollInterval = 2 * time.Second
	// ConnectTimeout bounds one connection, TLS handshake included.
	ConnectTimeout = 10 * time.Second
	// RequestTimeout bounds one delivery, from the connection to the end
	// of the answer read, within the 15 to 30 seconds the Standard
	// Webhooks asks an endpoint to answer in.
	RequestTimeout = 15 * time.Second
	// MaxAnswer is the most of an answer's body read; the rest is left.
	MaxAnswer = 64 << 10
	// PassedSaveInterval is how often an idle webhook's place is moved past
	// the events its types leave out: often enough that a webhook of a type
	// that is rare never falls past the feed's retention (at least a day),
	// rarely enough that an idle webhook writes almost nothing.
	PassedSaveInterval = 10 * time.Minute
	// opTimeout bounds one read or write of a tenant's database.
	opTimeout = 10 * time.Second
)

// Config is what a Supervisor is handed.
type Config struct {
	// Tenants lists the tenants and opens their databases.
	Tenants Tenants
	// Installation is the installation's webhooks and feed, kept by the
	// master (tenant.InstallationFeed), run as one more tenant under the
	// empty name; nil delivers none.
	InstallationFeed Store
	// Installation reads the installation's settings.
	Installation Installation
	// TenantID returns the id of the tenant named name, which its webhooks'
	// secrets are sealed under.
	TenantID func(ctx context.Context, name string) (string, error)
	// Keys opens the webhooks' sealed secrets.
	Keys Keys
	// EventJSON returns an event as the API's JSON answers it, the body's
	// data.event.
	EventJSON func(tenantName string, e tenant.Event) ([]byte, error)
	// Study reads the study of the tenant named tenantName with these
	// labels from its catalog, for a webhook of the FHIR format, with the
	// values of rows archived as received only when identified (fhir.Load:
	// fhir.ErrNoStudy for none, fhir.ErrAsReceived for nothing
	// de-identified); nil fails each such delivery with its phrase. For a
	// study a published delete took out, it answers fhir.ErrAsReceived when
	// every series was archived as received and identified is false, so its
	// removal is not sent to a webhook that was never sent the study.
	Study func(ctx context.Context, tenantName, patientLabel, studyLabel string, identified bool) (fhir.Study, error)
	// PatientStudies names the studies of the patient with this label, for
	// an event that corrects a whole patient (fhir.RefOf, Patient): those
	// the catalog holds, or, when hidden is set (a published delete), those
	// the delete hides (fhir.PatientStudies, fhir.HiddenStudies; more says
	// some were left out, fhir.ErrNoHiddenRead a store that cannot read
	// hidden rows). Nil passes every such event.
	PatientStudies func(ctx context.Context, tenantName, patientLabel string, hidden bool) (names []fhir.StudyName, more bool, err error)
	// Wake is called with a tenant's name after a write that wrote an
	// event of it (a webhook stopped); nil does nothing.
	Wake func(tenantName string)
	// UserAgent is the User-Agent of every delivery.
	UserAgent string
	// Interval is how often each tenant is read again; 0 is
	// DefaultInterval.
	Interval time.Duration
	// PollInterval is how often an idle webhook reads its feed; 0 is
	// DefaultPollInterval.
	PollInterval time.Duration
	// Logger receives the supervisor's lines: tenants', webhooks' names,
	// states, HTTP statuses and fixed phrases, never a URL's query, a
	// secret or a body. Nil discards them.
	Logger *slog.Logger

	// seams are what a test changes.
	seams seams
}

// seams are the parts of a Config only a test sets (export_test.go).
type seams struct {
	// now is the clock; nil is time.Now.
	now func() time.Time
	// random draws the jitter of a wait, in [0, 1); nil draws from a
	// source seeded by the system.
	random func() float64
	// lookup resolves a host name; nil is dialer.SystemLookup.
	lookup dialer.Lookup
	// tls is the TLS configuration deliveries start from, a test's roots;
	// nil verifies against the system's roots.
	tls *tls.Config
}

// check fills the defaults of c and refuses one that lacks a part.
func (c Config) check() (Config, error) {
	switch {
	case c.Tenants == nil:
		return c, fault.New(fault.Internal, "webhook: the supervisor is given no tenants")
	case c.Installation == nil:
		return c, fault.New(fault.Internal, "webhook: the supervisor is given no installation settings")
	case c.TenantID == nil:
		return c, fault.New(fault.Internal, "webhook: the supervisor is given no way to name a tenant's id")
	case c.Keys == nil:
		return c, fault.New(fault.Internal, "webhook: the supervisor is given no installation key")
	case c.EventJSON == nil:
		return c, fault.New(fault.Internal, "webhook: the supervisor is given no way to write an event")
	}
	if c.Wake == nil {
		c.Wake = func(string) {}
	}
	if c.UserAgent == "" {
		c.UserAgent = "nopacs-webhook"
	}
	if c.Interval <= 0 {
		c.Interval = DefaultInterval
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	if c.seams.now == nil {
		c.seams.now = time.Now
	}
	if c.seams.random == nil {
		var mu sync.Mutex
		r := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())) //nolint:gosec // G404: the jitter of a wait, not a secret.
		c.seams.random = func() float64 {
			mu.Lock()
			defer mu.Unlock()
			return r.Float64()
		}
	}
	if c.seams.lookup == nil {
		c.seams.lookup = dialer.SystemLookup
	}
	return c, nil
}
