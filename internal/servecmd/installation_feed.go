// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The installation's event feed (tenant.InstallationFeed) is written by the
// master's changes themselves; what the server adds to it lives here: the
// keys expiring, expired, blocked and asked for, told from the access
// check's events;
// the copy of each tenant's changes of configuration; and its retention.

// noticeTimeout bounds one append of a key's notice.
const noticeTimeout = 10 * time.Second

// maxNoticesInFlight bounds the appends of keys' notices running at once.
const maxNoticesInFlight = 8

// maxNoticesWaiting bounds the notices held for an append: the access check
// hands a notice over on the request's path and never waits, so a burst of
// refusals is queued past the appends running (a blocked key's notice is told
// once whatever the burst), and only a master that stops answering fills the
// queue, after which a notice is dropped, counted and logged; the log line of
// the event stays.
const maxNoticesWaiting = 4096

// noticeKey returns the key of a key's notice, the same for the same notice
// however often it is told, so the feed keeps it once.
func noticeKey(kind, keyID, when string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + keyID + "\x00" + when))
	return kind + "-" + hex.EncodeToString(sum[:20])
}

// utcDay returns the start of t's day in UTC: an expiring key's notice
// carries it as its time, so the notice told again the same day, after a
// restart included, is the same event under the same key, kept once.
func utcDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// keyNotices tells the installation's feed of the access check's key
// events: a key expiring, once a UTC day, a key blocked, or a key asked for
// by a person who holds none, so an installation's admin following the feed
// or a webhook on it learns a request waits. Each append runs
// apart from the request that raised it, at most maxNoticesInFlight at
// once; Stop waits for those queued while its context lasts, so none is cut
// by the master closing, and no longer: a master that stops answering would
// otherwise hold the stop for the whole queue, noticeTimeout each.
type keyNotices struct {
	log     *slog.Logger
	feed    tenant.InstallationFeed
	slots   chan struct{}
	waiting atomic.Int64
	dropped atomic.Int64
	wg      sync.WaitGroup

	// mu guards closed, which Stop sets before it waits on wg: tell checks
	// it and adds to wg under mu, so no Add from zero can race the Wait,
	// which the sync package forbids ("WaitGroup is reused before previous
	// Wait has returned").
	mu     sync.Mutex
	closed bool

	// stopping is closed when Stop's context ends: a notice still waiting
	// for a slot is dropped and counted, and cut cancels ctx, under which
	// every append runs, so those in flight end too.
	stopping chan struct{}
	halt     sync.Once
	ctx      context.Context
	cut      context.CancelFunc
}

// Dropped returns how many notices were dropped: the queue of notices
// waiting for an append was full, or Stop's context ended before their turn.
func (k *keyNotices) Dropped() int64 { return k.dropped.Load() }

// newKeyNotices returns the notices of the master m's feed, none when it
// keeps no feed.
func newKeyNotices(log *slog.Logger, m master.Store) *keyNotices {
	feed, _ := m.(tenant.InstallationFeed)
	ctx, cut := context.WithCancel(context.Background())
	return &keyNotices{log: log, feed: feed, slots: make(chan struct{}, maxNoticesInFlight),
		stopping: make(chan struct{}), ctx: ctx, cut: cut}
}

// drop counts a notice not told and logs why.
func (k *keyNotices) drop(keyID, why string) {
	n := k.dropped.Add(1)
	k.log.Warn("events: a key's notice was not told to the installation's feed", "key_id", keyID, "reason", why, "dropped", n)
}

// Events returns the access check's events sink: each event logged
// (access.LogEvents), and a key's expiring, block or request told to the
// feed.
func (k *keyNotices) Events() access.Events {
	logged := access.LogEvents(k.log)
	return func(e access.Event) {
		logged(e)
		k.tell(e)
	}
}

// tell hands e's notice to an append of its own, when e is one.
func (k *keyNotices) tell(e access.Event) {
	if k.feed == nil || e.KeyID == "" {
		return
	}
	var rec tenant.EventRecord
	var key string
	var err error
	switch {
	case e.Kind == access.EventKeyExpiring:
		at := utcDay(e.Time)
		key = noticeKey("kexp", e.KeyID, at.Format("20060102"))
		rec, err = tenant.KeyNoticeEvent(e.KeyID, tenant.KeyExpiring, e.Until, e.AuditEntry, at)
	case e.Kind == access.EventBlocked && e.Rule == access.RuleKeyBlocked:
		key = noticeKey("kblk", e.KeyID, e.Until.UTC().Format(time.RFC3339Nano))
		rec, err = tenant.KeyNoticeEvent(e.KeyID, tenant.KeyBlocked, e.Until, e.AuditEntry, e.Time)
	case e.Kind == access.EventKeyRequested:
		// A request's id is made once, so it alone keeps the notice once.
		// Only the fields of what was asked are passed on: the access event
		// carries no holder or justification, and KeyRequestEvent takes none.
		key = noticeKey("kreq", e.KeyID, "")
		rec, err = tenant.KeyRequestEvent(e.KeyID, e.Tenant, e.Role, e.Masked, e.AuditEntry, e.Time)
	default:
		return
	}
	if err != nil {
		k.log.Warn("events: a key's notice could not be made", "key_id", e.KeyID, "reason", fault.Message(err))
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		k.dropped.Add(1)
		return
	}
	if k.waiting.Add(1) > maxNoticesWaiting {
		k.waiting.Add(-1)
		k.drop(e.KeyID, "the queue of notices is full")
		return
	}
	k.wg.Go(func() {
		defer k.waiting.Add(-1)
		// Dropped at the stop's end are only counted: Stop logs them once,
		// not a line for each of up to maxNoticesWaiting.
		select {
		case k.slots <- struct{}{}:
		case <-k.stopping:
			k.dropped.Add(1)
			return
		}
		defer func() { <-k.slots }()
		// A free slot and the stop's end may come together, and select
		// picks either: the stop wins.
		select {
		case <-k.stopping:
			k.dropped.Add(1)
			return
		default:
		}
		ctx, cancel := context.WithTimeout(k.ctx, noticeTimeout)
		defer cancel()
		if _, err := k.feed.AppendEvents(ctx, []tenant.EventAppend{{Key: key, Event: rec}}); err != nil {
			k.log.Warn("events: a key's notice was not told to the installation's feed", "key_id", e.KeyID, "reason", fault.Message(err))
		}
	})
}

// Start implements Runner: the notices start with the access check.
func (*keyNotices) Start(context.Context) error { return nil }

// Stop implements Runner: it waits for the appends queued, each bounded by
// noticeTimeout, until ctx ends; then the notices still waiting are dropped
// and counted, the appends in flight are cut, and it returns, so a master
// that stops answering holds the server's stop no longer than the time it
// gives. A notice told once Stop has begun is dropped and counted.
func (k *keyNotices) Stop(ctx context.Context) error {
	k.mu.Lock()
	k.closed = true
	k.mu.Unlock()
	done := make(chan struct{})
	go func() {
		k.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	k.halt.Do(func() { close(k.stopping); k.cut() })
	k.log.Warn("events: the server stopped before the master took every key's notice; those not yet told are dropped",
		"not_told", k.waiting.Load(), "dropped_before", k.dropped.Load())
	return nil
}

// expiryInterval is how often the keys are read for those whose expiry
// passed.
const expiryInterval = time.Minute

// maxExpiryPages bounds the pages of keys one round reads.
const maxExpiryPages = 1000

// keyExpiries tells the installation's feed of each key whose expiry
// passed: a key expires by the clock, with no change of the master to write
// its event. A round, every expiryInterval, tells the keys that expired
// after the feed's mark (tenant.InstallationFeed.ExpiredThrough) and moves
// the mark with them in one transaction, so each expiry is told once,
// whatever events.retention becomes and however long the server was
// stopped. The first round on a master marks the time and tells none of the
// keys expired before it. A revoked key is told by its revocation, not here.
type keyExpiries struct {
	feed   tenant.InstallationFeed
	master master.Store
	log    *slog.Logger
	now    func() time.Time

	stop context.CancelFunc
	done sync.WaitGroup
}

// Start implements Runner.
func (k *keyExpiries) Start(context.Context) error {
	ctx, cancel := context.WithCancel(context.Background())
	k.stop = cancel
	k.done.Go(func() {
		t := time.NewTicker(expiryInterval)
		defer t.Stop()
		for {
			k.round(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
	return nil
}

// Stop implements Runner.
func (k *keyExpiries) Stop(context.Context) error {
	if k.stop != nil {
		k.stop()
	}
	k.done.Wait()
	return nil
}

// round tells the keys expired since the mark, in batches of at most
// tenant.MaxEventBatch in the order of their expiry, each batch moving the
// mark to its last expiry and the last to now.
func (k *keyExpiries) round(ctx context.Context) {
	now := k.now().UTC().Truncate(time.Microsecond)
	mark, err := k.feed.ExpiredThrough(ctx)
	if err != nil {
		return
	}
	if mark.IsZero() {
		k.warn(ctx, k.feed.TellExpired(ctx, now, nil))
		return
	}
	var due []master.Key
	page := master.Page{Limit: master.MaxPageLimit}
	for range maxExpiryPages {
		keys, next, err := k.master.ListKeys(ctx, page)
		if err != nil {
			return
		}
		for _, key := range keys {
			if !key.Expires.IsZero() && key.Expires.After(mark) && !key.Expires.After(now) && key.Revoked.IsZero() {
				due = append(due, key)
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	sort.Slice(due, func(i, j int) bool { return due[i].Expires.Before(due[j].Expires) })
	for len(due) > 0 {
		n := min(len(due), tenant.MaxEventBatch)
		through := now
		if n < len(due) {
			through = due[n-1].Expires
		}
		notices := make([]tenant.EventAppend, 0, n)
		for _, key := range due[:n] {
			rec, err := tenant.KeyNoticeEvent(key.ID, tenant.KeyExpired, key.Expires, "", key.Expires)
			if err != nil {
				continue
			}
			notices = append(notices, tenant.EventAppend{Key: noticeKey("kexd", key.ID, key.Expires.UTC().Format(time.RFC3339Nano)), Event: rec})
		}
		if err := k.feed.TellExpired(ctx, through, notices); err != nil {
			k.warn(ctx, err)
			return
		}
		due = due[n:]
	}
	k.warn(ctx, k.feed.TellExpired(ctx, now, nil))
}

// warn logs a round that could not tell the keys expired.
func (k *keyExpiries) warn(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil {
		k.log.Warn("events: keys expired were not told to the installation's feed", "reason", fault.Message(err))
	}
}

// relayOwner is who the copy's stream is held by, for the bound of streams
// per caller.
const relayOwner = "server/relay"

// relayRetry is how long the copy waits after its stream ended before it
// opens another.
const relayRetry = 2 * time.Second

// The bounds of the wait before a tenant whose copy failed is tried again.
const (
	relayBackoffMin = time.Second
	relayBackoffMax = time.Minute
)

// errRelayRetry ends the copy's stream so a tenant skipped after a failure
// is read again from where its copy stands.
var errRelayRetry = errors.New("a tenant skipped by the copy is due again")

// configRelay copies every tenant's config_changed events into the
// installation's feed, so the installation's stream and its webhooks read
// every change of the installation from one cursor. It follows the tenants
// as a stream of every tenant does (events.Broadcaster.WatchAll, woken by
// each tenant's commits), and each copy is written with where its tenant's
// copy stands, in one transaction (tenant.InstallationFeed.RelayEvents): a
// restart resumes from there, and a copy made again is kept once.
//
// One tenant never holds the others back: a copy that fails skips that
// tenant, with a warning, for a wait that doubles from relayBackoffMin to
// relayBackoffMax, while the others flow; when the wait is over the stream
// starts again, and the tenant is read again from where its copy stands. A
// tenant whose place its feed no longer answers (a restore began a new
// history, or the copy stood still past the retention) starts again from
// its first event kept, alone.
type configRelay struct {
	feed    tenant.InstallationFeed
	feeds   *events.Broadcaster
	tenants events.Tenants
	log     *slog.Logger
	now     func() time.Time

	// skipped holds, by tenant, when a tenant whose copy failed is tried
	// again, and backoff the wait it was given; both live in the relay's
	// one goroutine.
	skipped map[string]time.Time
	backoff map[string]time.Duration

	stop context.CancelFunc
	done sync.WaitGroup
}

// Start implements Runner.
func (r *configRelay) Start(context.Context) error {
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	r.done.Go(func() {
		for ctx.Err() == nil {
			r.follow(ctx)
			t := time.NewTimer(relayRetry)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	})
	return nil
}

// Stop implements Runner.
func (r *configRelay) Stop(context.Context) error {
	if r.stop != nil {
		r.stop()
	}
	r.done.Wait()
	return nil
}

// clock returns the time now.
func (r *configRelay) clock() time.Time {
	if r.now == nil {
		return time.Now()
	}
	return r.now()
}

// follow runs one stream of every tenant's config_changed events from where
// each copy stands, until it ends.
func (r *configRelay) follow(ctx context.Context) {
	if r.skipped == nil {
		r.skipped, r.backoff = map[string]time.Time{}, map[string]time.Duration{}
	}
	// A tenant whose wait is over is read again from where its copy
	// stands, which this stream starts from.
	for n, at := range r.skipped {
		if !r.clock().Before(at) {
			delete(r.skipped, n)
		}
	}
	places, err := r.feed.RelayCursors(ctx)
	if err != nil {
		return
	}
	due := func() bool {
		for _, at := range r.skipped {
			if !r.clock().Before(at) {
				return true
			}
		}
		return false
	}
	send := func(ctx context.Context, m events.Message) error {
		if due() {
			return errRelayRetry
		}
		if m.Event == nil {
			return nil
		}
		if _, skip := r.skipped[m.Tenant]; skip {
			return nil
		}
		c, err := tenant.RelayCopy(m.Tenant, *m.Event)
		if err != nil {
			// A row this version cannot read carries no payload: passed, as
			// every reader of a feed passes it.
			return nil
		}
		if _, err := r.feed.RelayEvents(ctx, m.Tenant, m.Event.Cursor, []tenant.EventAppend{c}); err != nil {
			if ctx.Err() != nil {
				return err
			}
			r.skip(m.Tenant, err)
			return nil
		}
		delete(r.backoff, m.Tenant)
		r.feeds.Wake(events.InstallationFeed)
		return nil
	}
	err = r.feeds.WatchAll(ctx, events.WatchAll{Owner: relayOwner, Tenants: r.tenants, Cursors: places, Resume: true,
		Types: []tenant.EventType{tenant.EventConfigChanged}}, send)
	var lost *events.TenantError
	switch {
	case ctx.Err() != nil, errors.Is(err, errRelayRetry):
	case errors.As(err, &lost):
		r.restartLost(ctx, lost.Tenant)
	case err != nil:
		r.log.Warn("events: the copy of the tenants' changes stopped; it starts again", "reason", fault.Message(err))
	}
}

// skip leaves the tenant named name out of the copy for a wait that doubles
// with each failure in a row, and says so.
func (r *configRelay) skip(name string, err error) {
	wait := min(max(2*r.backoff[name], relayBackoffMin), relayBackoffMax)
	r.backoff[name] = wait
	r.skipped[name] = r.clock().Add(wait)
	r.log.Warn("events: a tenant's change of configuration could not be copied; the tenant is tried again after a wait",
		"tenant", name, "wait", wait.String(), "reason", fault.Message(err))
}

// restartLost moves the tenant named name, whose feed no longer answers
// from where its copy stands as the copy reads it now, to its first event
// kept; a place that answers again is left as it is.
func (r *configRelay) restartLost(ctx context.Context, name string) {
	places, err := r.feed.RelayCursors(ctx)
	if err != nil {
		return
	}
	rd, err := r.tenants.Reader(ctx, name)
	if err != nil {
		return
	}
	if _, err := rd.ReadEvents(ctx, places[name], []tenant.EventType{tenant.EventConfigChanged}, 1); !errors.Is(err, tenant.ErrCursorExpired) {
		return
	}
	r.log.Warn("events: a tenant's feed no longer answers from where its copy stood; it is copied again from its first event kept", "tenant", name)
	if _, err := r.feed.RelayEvents(ctx, name, "", nil); err != nil {
		r.log.Warn("events: a tenant's copy could not start again", "tenant", name, "reason", fault.Message(err))
	}
}

// relayTenants is the copy's view of the installation: the tenants' names
// from the master, each one's feed from the registry, read only, so a moved
// tenant's is copied too.
type relayTenants struct {
	tenants  registryTenants
	registry *registry.Registry
}

// TenantNames implements events.Tenants.
func (r relayTenants) TenantNames(ctx context.Context) ([]string, error) {
	names, err := r.tenants.Names(ctx)
	sort.Strings(names)
	return names, err
}

// Reader implements events.Tenants.
func (r relayTenants) Reader(_ context.Context, name string) (events.Reader, error) {
	st, err := r.registry.DataReader(name)
	if err != nil {
		return nil, err
	}
	feed, ok := st.(tenant.Events)
	if !ok {
		return nil, errNoFeed
	}
	return feed, nil
}

// installationRunners returns what the server runs for the installation's
// own feed: the copy of the tenants' changes, the keys expired, and the
// feed's retention; none for a master that keeps no feed.
func installationRunners(d Deps, reg *registry.Registry, feeds *events.Broadcaster) Runner {
	feed, ok := d.Master.(tenant.InstallationFeed)
	if !ok {
		return runners{}
	}
	values := settingvalue.Reader{Master: d.Master}
	return runners{
		&configRelay{feed: feed, feeds: feeds, log: d.Log,
			tenants: relayTenants{tenants: registryTenants{master: d.Master, registry: reg}, registry: reg}},
		&keyExpiries{feed: feed, master: d.Master, log: d.Log, now: time.Now},
		events.NewKeeper(events.KeeperConfig{Tenants: keptInstallation{feed: feed, values: values}, Logger: d.Log}),
	}
}

// keptInstallation is the events Keeper's view of the installation's own
// feed: one feed, under events.InstallationFeed, kept for the
// installation's events.retention.
type keptInstallation struct {
	feed   tenant.InstallationFeed
	values settingvalue.Reader
}

var _ events.KeptTenants = keptInstallation{}

// TenantNames implements events.KeptTenants.
func (keptInstallation) TenantNames(context.Context) ([]string, error) {
	return []string{events.InstallationFeed}, nil
}

// Feed implements events.KeptTenants.
func (k keptInstallation) Feed(context.Context, string) (events.Feed, error) { return k.feed, nil }

// Retention implements events.KeptTenants.
func (k keptInstallation) Retention(ctx context.Context, _ string) (time.Duration, error) {
	v, err := k.values.Installation(ctx, settings.EventsRetention)
	if err != nil {
		return 0, err
	}
	return settings.ParseRetention(v)
}
