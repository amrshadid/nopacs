// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/driver/sqlite"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// feedT0 is the time the installation feed's tests start at.
var feedT0 = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

// installationFeedOf opens a migrated SQLite master in a test directory and
// returns it with its feed.
func installationFeedOf(t *testing.T) (*sqlite.Master, tenant.InstallationFeed) {
	t.Helper()
	m, err := sqlite.OpenMaster(context.Background(), filepath.Join(t.TempDir(), "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, m
}

// feedEvents reads every event of the installation's feed.
func feedEvents(t *testing.T, f tenant.InstallationFeed) []tenant.Event {
	t.Helper()
	page, err := f.ReadEvents(context.Background(), "", nil, tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

// lockedLog is a logger's output, safe for the goroutines that write it.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write implements io.Writer.
func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// String returns what was written.
func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestKeyNoticesOnceADay guards the access check's key notices: a key
// expiring told twice in one UTC day, as after a restart, is one event under
// one key with no refusal logged; a key blocked is told; Stop returns once
// the appends in flight are done, so none is cut by the master closing.
func TestKeyNoticesOnceADay(t *testing.T) {
	m, feed := installationFeedOf(t)
	out := &lockedLog{}
	n := newKeyNotices(slog.New(slog.NewTextHandler(out, nil)), m)
	sink := n.Events()
	until := feedT0.Add(48 * time.Hour)
	sink(access.Event{Kind: access.EventKeyExpiring, Time: feedT0, KeyID: "k1", Until: until})
	n.wg.Wait() // the first append is done before the same key is told again
	sink(access.Event{Kind: access.EventKeyExpiring, Time: feedT0.Add(5 * time.Hour), KeyID: "k1", Until: until})
	sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleKeyBlocked, Time: feedT0, KeyID: "k2", Until: feedT0.Add(time.Minute)})
	sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleAddressBlocked, Time: feedT0, Address: "192.0.2.1"})
	if err := n.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := feedEvents(t, feed)
	if len(got) != 2 {
		t.Fatalf("the feed holds %d notices, want the expiring key once and the blocked key once", len(got))
	}
	exp, blk := got[0].Payload.(*tenant.KeyChanged), got[1].Payload.(*tenant.KeyChanged)
	if exp.Key != "k1" || exp.Change != tenant.KeyExpiring || !got[0].Time.Equal(utcDay(feedT0)) {
		t.Errorf("the expiring notice is %+v at %v, want k1 at the start of its UTC day", exp, got[0].Time)
	}
	if blk.Key != "k2" || blk.Change != tenant.KeyBlocked {
		t.Errorf("the block's notice is %+v, want k2 blocked", blk)
	}
	if bytes.Contains([]byte(out.String()), []byte("was not told")) {
		t.Errorf("a notice told again was refused: %s", out.String())
	}
}

// TestKeyExpiriesToldOnce guards the expiries: the first round marks the
// time and tells none of the keys expired before it; a key expiring after
// the mark is told once, however many rounds follow, even once the feed's
// retention would have let an append made again stay.
func TestKeyExpiriesToldOnce(t *testing.T) {
	m, feed := installationFeedOf(t)
	ctx := context.Background()
	mk := func(id string, expires time.Time) {
		t.Helper()
		hash := make([]byte, master.KeyHashLength)
		copy(hash, id)
		if err := m.CreateKey(ctx, master.Key{ID: id, Hash: hash, Holder: "h", Created: feedT0.Add(-48 * time.Hour), Expires: expires},
			master.AuditEntry{ID: "a" + id, Time: feedT0, LocalUser: "1", Method: "Test", Outcome: master.OutcomeDone}, master.LocalOperator()); err != nil {
			t.Fatal(err)
		}
	}
	mk("old", feedT0.Add(-time.Hour))
	mk("soon", feedT0.Add(time.Hour))
	now := feedT0
	k := &keyExpiries{feed: feed, master: m, log: slog.New(slog.DiscardHandler), now: func() time.Time { return now }}
	k.round(ctx)
	expired := func() []string {
		var ids []string
		for _, ev := range feedEvents(t, feed) {
			if p, ok := ev.Payload.(*tenant.KeyChanged); ok && p.Change == tenant.KeyExpired {
				ids = append(ids, p.Key)
			}
		}
		return ids
	}
	if got := expired(); len(got) != 0 {
		t.Fatalf("the first round told %v, want none: it marks the time", got)
	}
	for i := range 3 {
		now = feedT0.Add(2*time.Hour + time.Duration(i)*time.Minute)
		k.round(ctx)
	}
	if got := expired(); len(got) != 1 || got[0] != "soon" {
		t.Errorf("the rounds told %v, want soon once", got)
	}
}

// relayTenant is one tenant's feed as the copy's tests give it: its events
// in order, each cursor "c" and its place.
type relayTenant struct {
	mu     sync.Mutex
	events []tenant.Event
	broken bool // every read refused as expired
}

// ReadEvents implements events.Reader.
func (r *relayTenant) ReadEvents(_ context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken && after != "" {
		return tenant.EventPage{}, tenant.CursorExpired()
	}
	from := 0
	if after != "" {
		from, _ = strconv.Atoi(after[1:])
	}
	page := tenant.EventPage{Cursor: "c" + strconv.Itoa(len(r.events)), History: "h"}
	for i := from; i < len(r.events) && len(page.Events) < limit; i++ {
		page.Events = append(page.Events, r.events[i])
	}
	return page, nil
}

// EventCursor implements events.Reader.
func (r *relayTenant) EventCursor(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return "c" + strconv.Itoa(len(r.events)), nil
}

// EventCursorHistory implements events.Reader.
func (*relayTenant) EventCursorHistory(string) (string, error) { return "h", nil }

// add appends a storage's creation to the tenant's feed.
func (r *relayTenant) add(t *testing.T, name string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	a := master.AuditEntry{ID: "e" + strconv.Itoa(len(r.events)), Time: feedT0, Method: "/nopacs.v1.StorageService/CreateStorage", Object: name,
		Outcome: master.OutcomeDone}
	rec, _, err := tenant.ConfigEvent(a)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := tenant.DecodeEvent(rec.Type(), rec.Payload())
	r.events = append(r.events, tenant.Event{Cursor: "c" + strconv.Itoa(len(r.events)+1), Type: rec.Type(), Time: rec.Time(), Payload: p})
}

// relayTenants is the copy's tests' installation.
type relayFixture map[string]*relayTenant

// TenantNames implements events.Tenants.
func (f relayFixture) TenantNames(context.Context) ([]string, error) {
	var out []string
	for n := range f {
		out = append(out, n)
	}
	return out, nil
}

// Reader implements events.Tenants.
func (f relayFixture) Reader(_ context.Context, name string) (events.Reader, error) {
	return f[name], nil
}

// failingFeed is an installation feed whose copies of one tenant fail.
type failingFeed struct {
	tenant.InstallationFeed
	tenant string
}

// RelayEvents implements tenant.InstallationFeed.
func (f failingFeed) RelayEvents(ctx context.Context, name, after string, copies []tenant.EventAppend) (int, error) {
	if name == f.tenant {
		return 0, fault.New(fault.Unavailable, "a copy that fails (a test)")
	}
	return f.InstallationFeed.RelayEvents(ctx, name, after, copies)
}

// copiesOf returns the names of the configurations copied from the tenant
// named name.
func copiesOf(t *testing.T, feed tenant.InstallationFeed, name string) []string {
	var out []string
	for _, ev := range feedEvents(t, feed) {
		if c, ok := ev.Payload.(*tenant.ConfigChanged); ok && c.Tenant == name {
			out = append(out, c.Name)
		}
	}
	return out
}

// runRelay runs r's stream until done reports true or ten seconds pass.
func runRelay(t *testing.T, r *configRelay, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for ctx.Err() == nil {
			r.follow(ctx)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !done() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-finished
}

// TestRelayCopiesOnceAndIsolatesFailures guards the copy of the tenants'
// changes: each is copied once, a run started again from an older place
// (as after a crash) copies nothing twice, and one tenant whose copies fail
// is skipped while the others' flow.
func TestRelayCopiesOnceAndIsolatesFailures(t *testing.T) {
	_, feed := installationFeedOf(t)
	lab, bad := &relayTenant{}, &relayTenant{}
	lab.add(t, "disk1")
	lab.add(t, "disk2")
	bad.add(t, "never")
	b, err := events.New(events.Config{Tick: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	fx := relayFixture{"lab": lab, "bad": bad}
	r := &configRelay{feed: failingFeed{InstallationFeed: feed, tenant: "bad"}, feeds: b, tenants: fx, log: slog.New(slog.DiscardHandler)}
	runRelay(t, r, func() bool { return len(copiesOf(t, feed, "lab")) == 2 })
	if got := copiesOf(t, feed, "lab"); len(got) != 2 || got[0] != "disk1" || got[1] != "disk2" {
		t.Fatalf("lab's copies are %v, want disk1 and disk2 beside the failing tenant", got)
	}
	if _, skipped := r.skipped["bad"]; !skipped {
		t.Error("the failing tenant is not skipped")
	}
	// The same changes copied again from an older place keep one copy each.
	again := &configRelay{feed: feed, feeds: b, tenants: relayFixture{"lab": lab}, log: slog.New(slog.DiscardHandler)}
	if _, err := feed.RelayEvents(context.Background(), "lab", "", nil); err != nil {
		t.Fatal(err)
	}
	lab.add(t, "disk3")
	runRelay(t, again, func() bool { return len(copiesOf(t, feed, "lab")) >= 3 })
	if got := copiesOf(t, feed, "lab"); len(got) != 3 {
		t.Errorf("after a run from an older place lab's copies are %v, want each of three once", got)
	}
}

// TestRelayRestartsTheLostTenantAlone guards restartLost: the tenant the
// error names, whose feed refuses its place as expired, starts again from
// its first event; another tenant's place stays.
func TestRelayRestartsTheLostTenantAlone(t *testing.T) {
	_, feed := installationFeedOf(t)
	ctx := context.Background()
	lost, kept := &relayTenant{broken: true}, &relayTenant{}
	for _, n := range []string{"lost", "kept"} {
		if _, err := feed.RelayEvents(ctx, n, "c7", nil); err != nil {
			t.Fatal(err)
		}
	}
	r := &configRelay{feed: feed, tenants: relayFixture{"lost": lost, "kept": kept}, log: slog.New(slog.DiscardHandler)}
	r.restartLost(ctx, "lost")
	places, err := feed.RelayCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if places["lost"] != "" || places["kept"] != "c7" {
		t.Errorf("the places are %v, want lost from its first event and kept where it stood", places)
	}
	var te *events.TenantError
	if !errors.As(error(&events.TenantError{Tenant: "lost", Err: tenant.CursorExpired()}), &te) || !errors.Is(te, tenant.ErrCursorExpired) {
		t.Error("a tenant's error does not read as the expiry it holds")
	}
}

// TestCopyConfigChangesBeforeRemoval guards the copy a tenant's removal
// makes first: every change its copy had not taken is copied, from where
// the copy stood, and copying again adds nothing.
func TestCopyConfigChangesBeforeRemoval(t *testing.T) {
	_, feed := installationFeedOf(t)
	ctx := context.Background()
	lab := &relayTenant{}
	lab.add(t, "disk1")
	if _, err := feed.RelayEvents(ctx, "lab", "c1", nil); err != nil {
		t.Fatal(err)
	}
	lab.add(t, "disk2")
	lab.add(t, "disk3")
	n, err := events.CopyConfigChanges(ctx, feed, "lab", lab)
	if err != nil || n != 2 {
		t.Fatalf("CopyConfigChanges copied %d (%v), want the two after where the copy stood", n, err)
	}
	if got := copiesOf(t, feed, "lab"); len(got) != 2 || got[0] != "disk2" || got[1] != "disk3" {
		t.Errorf("lab's copies are %v, want disk2 and disk3", got)
	}
	if n, err := events.CopyConfigChanges(ctx, feed, "lab", lab); err != nil || n != 0 {
		t.Errorf("copying again added %d (%v), want none", n, err)
	}
}

// gatedMaster is a master whose feed holds every append until the gate opens,
// as a master that is slow to answer does.
type gatedMaster struct {
	*sqlite.Master
	gate chan struct{}
}

// AppendEvents implements tenant.Feed: it waits for the gate, then appends.
func (g gatedMaster) AppendEvents(ctx context.Context, e []tenant.EventAppend) (int, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return g.Master.AppendEvents(ctx, e)
}

// TestKeyNoticesQueuePastTheAppendsInFlight guards the notices of a burst of
// blocked keys while the master is slow: more than maxNoticesInFlight are
// accepted and all are told once it answers, none dropped, so a platform
// misses no block that the access check raised.
func TestKeyNoticesQueuePastTheAppendsInFlight(t *testing.T) {
	m, feed := installationFeedOf(t)
	g := gatedMaster{Master: m, gate: make(chan struct{})}
	n := newKeyNotices(slog.New(slog.NewTextHandler(&lockedLog{}, nil)), g)
	sink := n.Events()
	const burst = 5 * maxNoticesInFlight
	for i := range burst {
		sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleKeyBlocked, Time: feedT0, KeyID: "k" + strconv.Itoa(i), Until: feedT0.Add(time.Minute)})
	}
	close(g.gate)
	if err := n.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(feedEvents(t, feed)); got != burst || n.Dropped() != 0 {
		t.Errorf("the feed holds %d notices of %d, %d dropped", got, burst, n.Dropped())
	}
}

// TestKeyNoticesTellDuringStop guards notices told while Stop begins: a
// tell racing the stop's wait neither panics (an Add from zero during a
// WaitGroup's Wait is forbidden) nor is lost uncounted: every notice told
// is either in the feed or counted as dropped, round after round. Run it
// with -race.
func TestKeyNoticesTellDuringStop(t *testing.T) {
	for round := range 10 {
		m, feed := installationFeedOf(t)
		n := newKeyNotices(slog.New(slog.NewTextHandler(&lockedLog{}, nil)), m)
		sink := n.Events()
		const tellers, each = 8, 20
		var wg sync.WaitGroup
		start := make(chan struct{})
		for g := range tellers {
			wg.Go(func() {
				<-start
				for i := range each {
					sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleKeyBlocked, Time: feedT0,
						KeyID: "k" + strconv.Itoa(g) + "x" + strconv.Itoa(i), Until: feedT0.Add(time.Minute)})
				}
			})
		}
		close(start)
		if err := n.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		n.wg.Wait()
		if told, dropped := len(feedEvents(t, feed)), n.Dropped(); int64(told)+dropped != tellers*each {
			t.Fatalf("round %d: %d told and %d dropped of %d", round, told, dropped, tellers*each)
		}
	}
}

// TestKeyNoticesStopWithinItsContext guards the stop when the master never
// answers: Stop returns when its context ends, not after the whole queue's
// appends have each run out their own timeout, and the notices still waiting
// are dropped and counted, as is one told after the stop.
func TestKeyNoticesStopWithinItsContext(t *testing.T) {
	m, feed := installationFeedOf(t)
	g := gatedMaster{Master: m, gate: make(chan struct{})}
	defer close(g.gate)
	n := newKeyNotices(slog.New(slog.NewTextHandler(&lockedLog{}, nil)), g)
	sink := n.Events()
	const burst = 50 * maxNoticesInFlight
	for i := range burst {
		sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleKeyBlocked, Time: feedT0, KeyID: "k" + strconv.Itoa(i), Until: feedT0.Add(time.Minute)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	began := time.Now()
	if err := n.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("Stop took %v with a context of 1s", took)
	}
	sink(access.Event{Kind: access.EventBlocked, Rule: access.RuleKeyBlocked, Time: feedT0, KeyID: "late", Until: feedT0.Add(time.Minute)})
	n.wg.Wait()
	// The appends in flight were cut, not dropped; every other notice was.
	if want := int64(burst - maxNoticesInFlight + 1); n.Dropped() != want {
		t.Errorf("%d notices dropped, want %d", n.Dropped(), want)
	}
	if got := len(feedEvents(t, feed)); got != 0 {
		t.Errorf("the feed holds %d notices, want none from a master that never answered", got)
	}
}
