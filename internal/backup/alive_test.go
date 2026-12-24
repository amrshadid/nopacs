// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testClock is a clock a test moves by hand.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

// Now answers the clock's time.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// add moves the clock on by d.
func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// liveRig is an installation whose storage's owner record a running
// server's check advanced and whose liveness record it renewed, with a
// backup made after: a restore of it on this machine reaches the live
// storage, whose records agree with the backup.
func liveRig(t *testing.T) (r *rig, live OwnerCheck, clock *testClock, path string) {
	t.Helper()
	r = newRig(t, false)
	r.archive(studyFiles[:1]...)
	clock = &testClock{t: time.Now().UTC()}
	live = r.ownerCheck()
	live.Alive = NewAlive(clock.Now, nil)
	if _, err := live.Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	path, _ = r.backup()
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the live server's check: %q, %v", reason, err)
	}
	return r, live, clock, path
}

// aliveBytes reads the storage's liveness record, nil for none.
func (r *rig) aliveBytes() []byte {
	r.t.Helper()
	rc, err := r.storage.Read(r.ctx, layout.OwnerAliveKey, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	var b bytes.Buffer
	if _, err := b.ReadFrom(rc); err != nil {
		r.t.Fatal(err)
	}
	return b.Bytes()
}

// TestARestoreLeavesAStorageARunningServerWrites guards a restore on a machine
// that reaches the storages a running server of the same installation still
// writes, their owner records agreeing with the backup: the restore watches
// the storage's recent liveness record, sees the running server renew it,
// and refuses as a conflict naming the storage, the time seen and
// --take-over, with the owner record unchanged and the live tenant still
// writable (its check fences nothing). Told to take over, the restore takes
// the storage as it always did.
func TestARestoreLeavesAStorageARunningServerWrites(t *testing.T) {
	r, live, clock, path := liveRig(t)
	before := r.ownerRecord()
	cfg := r.restoreConfig(path, "restored")
	waits := 0
	cfg.seams.aliveWait = func(_ context.Context, d time.Duration) error {
		waits++
		if d != aliveWatch {
			t.Errorf("the restore waits %v, want %v", d, aliveWatch)
		}
		// The running server's checks go on while the restore waits.
		clock.add(d)
		if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Errorf("the live server's check during the wait: %q, %v", reason, err)
		}
		return nil
	}
	_, err := Restore(r.ctx, cfg)
	msg := fault.Message(err)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(msg, "the storage main is written by a running server") ||
		!strings.Contains(msg, "renewed at") || !strings.Contains(msg, "--take-over") {
		t.Fatalf("the restore answered %v, want a conflict naming the storage, the time seen and --take-over", err)
	}
	if waits != 1 {
		t.Errorf("the restore waited %d times, want once", waits)
	}
	if after := r.ownerRecord(); after != before {
		t.Errorf("the refused restore changed the owner record: it was %+v and is %+v", before, after)
	}
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Errorf("after the refused restore the live tenant is fenced: %q, %v", reason, err)
	}
	cfg = r.restoreConfig(path, "taken")
	cfg.TakeOver = true
	cfg.seams.aliveWait = func(context.Context, time.Duration) error {
		t.Error("a restore told to take over watched the liveness record")
		return nil
	}
	rep, err := Restore(r.ctx, cfg)
	if err != nil || len(rep.Tenants) != 1 || len(rep.Tenants[0].Owners) != 1 || rep.Tenants[0].Owners[0].Generation != before.Generation+1 {
		t.Fatalf("the restore told to take over: %+v, %v, want the storage taken one generation further", rep.Tenants, err)
	}
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason == "" {
		t.Errorf("after the restore told to take over the live tenant's check fences nothing: %q, %v", reason, err)
	}
}

// TestARestoreLeavesAStorageAServerBehindInTimeWrites guards a running
// server whose clock runs an hour behind the restore's: its liveness record
// reads as an hour old, yet it is watched, renewed while the restore waits,
// and the restore refuses, since only the record's bytes are compared,
// never its time.
func TestARestoreLeavesAStorageAServerBehindInTimeWrites(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	clock := &testClock{t: time.Now().UTC().Add(-time.Hour)}
	live := r.ownerCheck()
	live.Alive = NewAlive(clock.Now, nil)
	if _, err := live.Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the live server's check: %q, %v", reason, err)
	}
	cfg := r.restoreConfig(path, "restored")
	cfg.seams.aliveWait = func(_ context.Context, d time.Duration) error {
		clock.add(d)
		_, err := live.Fence(r.ctx, tenantID, "lab", r.st)
		return err
	}
	if _, err := Restore(r.ctx, cfg); fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "is written by a running server") {
		t.Fatalf("the restore answered %v, want a conflict naming the running server an hour behind", err)
	}
}

// TestARestoreTakesAStorageNoServerWrites guards the restores that go on as
// they always did: a liveness record that stays the same while the restore
// watches it (its server stopped a moment ago), one written long ago, one
// another key file made, and none at all (a storage of a version that wrote
// none), each over an owner record that agrees with the backup. Every one
// of this installation and tenant is watched, whatever its time; each
// restore takes the storage.
func TestARestoreTakesAStorageNoServerWrites(t *testing.T) {
	for _, c := range []struct {
		name  string
		alive func(r *rig) []byte
		waits int
	}{
		{"stopped a moment ago, with no clean stop (a crash)", nil, 1},
		{"written long ago", func(r *rig) []byte {
			return r.aliveRecord(time.Now().UTC().Add(-time.Hour), r.keys)
		}, 1},
		{"made with another key file", func(r *rig) []byte {
			return r.aliveRecord(time.Now().UTC(), newRig(t, false).keys)
		}, 0},
		{"none", func(*rig) []byte { return nil }, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _, _, path := liveRig(t)
			if c.alive != nil {
				if b := c.alive(r); b != nil {
					if _, err := r.storage.Put(r.ctx, layout.OwnerAliveKey, bytes.NewReader(b)); err != nil {
						t.Fatal(err)
					}
				} else if err := r.storage.Delete(r.ctx, layout.OwnerAliveKey); err != nil {
					t.Fatal(err)
				}
			}
			before := r.ownerRecord()
			cfg := r.restoreConfig(path, "restored")
			waits := 0
			cfg.seams.aliveWait = func(context.Context, time.Duration) error { waits++; return nil }
			rep, err := Restore(r.ctx, cfg)
			if err != nil || len(rep.Tenants) != 1 || len(rep.Tenants[0].Owners) != 1 || rep.Tenants[0].Owners[0].Generation != before.Generation+1 {
				t.Fatalf("the restore: %+v, %v, want the storage taken one generation further", rep.Tenants, err)
			}
			if waits != c.waits {
				t.Errorf("the restore waited %d times, want %d", waits, c.waits)
			}
		})
	}
}

// aliveRecord returns a liveness record of the rig's installation and tenant
// written at written, under keys.
func (r *rig) aliveRecord(written time.Time, keys record.OwnerKeyring) []byte {
	r.t.Helper()
	b, err := record.EncodeOwnerAlive(record.OwnerAlive{Format: record.Format, Installation: r.id, Tenant: tenantID, Run: "stopped",
		Counter: 1, Written: written.Truncate(time.Microsecond)}, keys)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// TestARunningServerRenewsItsLivenessRecord guards the renewal: a check that
// finds every owner record the tenant's writes its storage's liveness record
// (this installation, the tenant, a run and a counter); a check within the
// interval leaves it; one at the interval renews it with a higher counter;
// and once the tenant's owner record names another installation, the check
// fences the tenant and gives its storages back, so neither it nor the
// renewal's timer renews them.
func TestARunningServerRenewsItsLivenessRecord(t *testing.T) {
	r := newRig(t, false)
	clock := &testClock{t: time.Now().UTC()}
	c := r.ownerCheck()
	c.Alive = NewAlive(clock.Now, nil)
	read := func() record.OwnerAlive {
		t.Helper()
		b := r.aliveBytes()
		a, err := record.DecodeOwnerAlive(bytes.NewReader(b))
		if err != nil || record.VerifyOwnerAlive(a, r.keys) != nil {
			t.Fatalf("the liveness record %q: %v", b, err)
		}
		return a
	}
	check := func(wantFenced bool) {
		t.Helper()
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || (reason != "") != wantFenced {
			t.Fatalf("the check: %q, %v", reason, err)
		}
	}
	check(false)
	first := read()
	if first.Installation != r.id || first.Tenant != tenantID || first.Run == "" || first.Counter < 1 || !first.Written.Equal(clock.Now().Truncate(time.Microsecond)) {
		t.Fatalf("the first record is %+v", first)
	}
	clock.add(AliveInterval / 2)
	check(false)
	if got := read(); got != first {
		t.Errorf("a check within the interval rewrote the record: %+v, then %+v", first, got)
	}
	clock.add(AliveInterval / 2)
	check(false)
	second := read()
	if second.Run != first.Run || second.Counter <= first.Counter || !second.Written.After(first.Written) {
		t.Errorf("a check past the interval wrote %+v after %+v, want the same run, a higher counter, a later time", second, first)
	}
	other, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "someone-else", Tenant: tenantID, Generation: 9,
		Written: time.Now()}, r.keys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.storage.Put(r.ctx, layout.OwnerKey, bytes.NewReader(other)); err != nil {
		t.Fatal(err)
	}
	clock.add(AliveInterval)
	check(true)
	if got := read(); got != second {
		t.Errorf("a fenced tenant's check renewed its record: %+v, then %+v", second, got)
	}
	c.Alive.Renewer(func(string) (bool, string, bool) { return true, tenantID, true }).round(r.ctx)
	if got := read(); got != second {
		t.Errorf("the timer renewed a fenced tenant's record: %+v, then %+v", second, got)
	}
}

// TestAnOwnerWriteTriedTwiceThatLandsLateFencesNobody guards an advance
// tried twice, neither answered, whose first try lands after the second was
// tried, as two S3 requests whose answers were lost can, on each database
// type: the record holds the first try's time and the row the second's, and
// the record is still this installation's, so the check fences nothing and
// the next advance goes on, one generation further.
func TestAnOwnerWriteTriedTwiceThatLandsLateFencesNobody(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		c := r.ownerCheck()
		rs := r.st.(tenant.Restoring)
		start := time.Now().UTC().Truncate(time.Microsecond)
		previous := r.putOwn(1, start).Written
		if err := rs.SetStorageOwner(r.ctx, "main", 1, start); err != nil {
			t.Fatal(err)
		}
		first, second := start.Add(time.Second), start.Add(2*time.Second)
		for _, at := range []time.Time{first, second} {
			if err := rs.SetStorageOwnerPending(r.ctx, "main", 2, at, previous); err != nil {
				t.Fatal(err)
			}
		}
		r.putOwn(2, first)
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("the check after the first try landed: fence %q, %v", reason, err)
		}
		if owners, err := c.Advance(r.ctx, tenantID, "lab", r.st); err != nil || len(owners) != 1 || owners[0].Generation != 3 {
			t.Fatalf("the next advance: %+v, %v, want generation 3", owners, err)
		}
	})
}

// TestALivenessRecordIsRenewedWithoutTheChecks guards the renewal's own
// timer: a tenant whose check passed once, and that the registry then checks
// rarely (a quiet tenant of a driver that closes idle connections), still
// has its storage's record renewed every period with no further check; a
// tenant not served now (its database not answering) is not renewed and is
// kept, and one the server no longer knows is dropped.
func TestALivenessRecordIsRenewedWithoutTheChecks(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	c.Alive = NewAlive(nil, nil)
	if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the check: %q, %v", reason, err)
	}
	counter := func() int64 {
		t.Helper()
		a, err := record.DecodeOwnerAlive(bytes.NewReader(r.aliveBytes()))
		if err != nil {
			t.Fatal(err)
		}
		return a.Counter
	}
	var mu sync.Mutex
	serve, known := true, true
	rn := c.Alive.Renewer(func(string) (bool, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return serve, tenantID, known
	})
	rn.seams.every = 5 * time.Millisecond
	first := counter()
	if err := rn.Start(r.ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for counter() < first+2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := rn.Stop(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := counter(); got < first+2 {
		t.Fatalf("with no check after the first, the record's counter is %d, want at least %d: the timer renewed nothing", got, first+2)
	}
	set := func(s, k bool) { mu.Lock(); serve, known = s, k; mu.Unlock() }
	set(false, true)
	before := counter()
	rn.round(r.ctx)
	if got := counter(); got != before {
		t.Errorf("a tenant not served was renewed: counter %d, then %d", before, got)
	}
	set(true, true)
	rn.round(r.ctx)
	if got := counter(); got <= before {
		t.Errorf("a tenant served again was not renewed: counter %d, then %d", before, got)
	}
	set(true, false)
	rn.round(r.ctx)
	set(true, true)
	before = counter()
	rn.round(r.ctx)
	if got := counter(); got != before {
		t.Errorf("a tenant the server no longer knows was kept and renewed: counter %d, then %d", before, got)
	}
}

// logged keeps the messages a logger was given, by level.
type logged struct {
	mu   sync.Mutex
	msgs []string
}

// Enabled implements slog.Handler.
func (l *logged) Enabled(context.Context, slog.Level) bool { return true }

// Handle implements slog.Handler.
func (l *logged) Handle(_ context.Context, rec slog.Record) error {
	l.mu.Lock()
	l.msgs = append(l.msgs, rec.Level.String()+" "+rec.Message)
	l.mu.Unlock()
	return nil
}

// WithAttrs implements slog.Handler.
func (l *logged) WithAttrs([]slog.Attr) slog.Handler { return l }

// WithGroup implements slog.Handler.
func (l *logged) WithGroup(string) slog.Handler { return l }

// TestARenewalThatKeepsFailingIsLoggedOnce guards the log of a storage whose
// liveness record cannot be written: three rounds that fail log one warning,
// and the round that writes it again logs one line saying so.
func TestARenewalThatKeepsFailingIsLoggedOnce(t *testing.T) {
	r := newRig(t, false)
	log := &logged{}
	c := r.ownerCheck()
	c.Alive = NewAlive(nil, slog.New(log))
	if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the check: %q, %v", reason, err)
	}
	good := c.Alive.leases[tenantID]
	bad := good
	bad.check.Opener.Values = failingValues{}
	for range 3 {
		c.Alive.write(r.ctx, bad, bad.rows[0], true)
	}
	c.Alive.write(r.ctx, good, good.rows[0], true)
	c.Alive.write(r.ctx, good, good.rows[0], true)
	want := []string{"WARN a storage's liveness record could not be renewed; it is tried again each minute",
		"INFO a storage's liveness record is renewed again"}
	if strings.Join(log.msgs, "\n") != strings.Join(want, "\n") {
		t.Errorf("the log holds %q, want %q", log.msgs, want)
	}
}

// failingValues answers no setting: a storage cannot be opened by it.
type failingValues struct{}

// DirectoryRoots implements place.Values.
func (failingValues) DirectoryRoots(context.Context) (settings.DirectoryRoots, error) {
	return nil, fault.New(fault.Unavailable, "the settings do not answer")
}

// S3Endpoints implements place.Values.
func (failingValues) S3Endpoints(context.Context) (settings.S3Endpoints, error) {
	return nil, fault.New(fault.Unavailable, "the settings do not answer")
}

// TestALeaseOfARemovedTenantIsNotRenewed guards a tenant removed and another
// made with its name: the server knows the name under another id, so the
// round drops the old tenant's lease and writes nothing in its places; and a
// tenant the server lets go (registry.Config.Unregistered) is dropped at
// once, before any round.
func TestALeaseOfARemovedTenantIsNotRenewed(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	c.Alive = NewAlive(nil, nil)
	check := func() {
		t.Helper()
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("the check: %q, %v", reason, err)
		}
	}
	check()
	before := r.aliveBytes()
	c.Alive.Renewer(func(string) (bool, string, bool) { return true, "another-lab", true }).round(r.ctx)
	if got := r.aliveBytes(); !bytes.Equal(got, before) {
		t.Errorf("the removed tenant's record was renewed under its name's new tenant: %q, then %q", before, got)
	}
	if _, ok := c.Alive.leases[tenantID]; ok {
		t.Error("the removed tenant's lease was kept")
	}
	check()
	c.Alive.ReleaseName("lab")
	if _, ok := c.Alive.leases[tenantID]; ok {
		t.Error("the tenant let go kept its lease")
	}
}

// hangingValues answers no setting until the caller gives up: a storage
// opened by it hangs as one that does not answer does.
type hangingValues struct{}

// DirectoryRoots implements place.Values.
func (hangingValues) DirectoryRoots(ctx context.Context) (settings.DirectoryRoots, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// S3Endpoints implements place.Values.
func (hangingValues) S3Endpoints(ctx context.Context) (settings.S3Endpoints, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestAHangingStorageDelaysNoOtherTenantsRenewal guards a round over a
// tenant whose storage hangs and one whose storage answers: the second is
// renewed at once, not after the first gives up.
func TestAHangingStorageDelaysNoOtherTenantsRenewal(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	c.Alive = NewAlive(nil, nil)
	if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the check: %q, %v", reason, err)
	}
	hung := c.Alive.leases[tenantID]
	hung.check.Opener.Values = hangingValues{}
	hung.pt.ID, hung.pt.Name = "0-hung", "hung"
	c.Alive.leases[hung.pt.ID] = hung
	ids := map[string]string{"lab": tenantID, "hung": hung.pt.ID}
	rn := c.Alive.Renewer(func(name string) (bool, string, bool) { return true, ids[name], true })
	before := r.aliveBytes()
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	go func() { defer close(done); rn.round(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for bytes.Equal(r.aliveBytes(), before) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	renewed := !bytes.Equal(r.aliveBytes(), before)
	cancel()
	<-done
	if !renewed {
		t.Fatal("the answering tenant was not renewed while another tenant's storage hung")
	}
}

// TestARestoreAfterACleanStopDoesNotWait guards a server that stopped
// cleanly: its last liveness record, marked stopped, lets a restore take the
// storage at once, with no watch; the stopped server's check renews nothing
// after; and once its run's records are marked stopped, a record changed to
// running again is watched as before.
func TestARestoreAfterACleanStopDoesNotWait(t *testing.T) {
	r, live, _, path := liveRig(t)
	if err := live.Alive.Stop(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	stopped := r.aliveBytes()
	a, err := record.DecodeOwnerAlive(bytes.NewReader(stopped))
	if err != nil || !a.Stopped || record.VerifyOwnerAlive(a, r.keys) != nil {
		t.Fatalf("after the clean stop the record is %q (%v), want one marked stopped", stopped, err)
	}
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the stopped server's check: %q, %v", reason, err)
	}
	if got := r.aliveBytes(); !bytes.Equal(got, stopped) {
		t.Errorf("a check after the stop rewrote the record: %q", got)
	}
	live.Alive.Renewer(func(string) (bool, string, bool) { return true, tenantID, true }).round(r.ctx)
	if got := r.aliveBytes(); !bytes.Equal(got, stopped) {
		t.Errorf("a round after the stop rewrote the record: %q", got)
	}
	before := r.ownerRecord()
	cfg := r.restoreConfig(path, "restored")
	waits := 0
	cfg.seams.aliveWait = func(context.Context, time.Duration) error { waits++; return nil }
	rep, err := Restore(r.ctx, cfg)
	if err != nil || len(rep.Tenants) != 1 || len(rep.Tenants[0].Owners) != 1 || rep.Tenants[0].Owners[0].Generation != before.Generation+1 {
		t.Fatalf("the restore after a clean stop: %+v, %v, want the storage taken one generation further", rep.Tenants, err)
	}
	if waits != 0 {
		t.Errorf("the restore after a clean stop waited %d times, want none", waits)
	}
}

// TestAStopLeavesARecordItDidNotWriteLast guards the stopped mark against a
// second server of the installation on the same storages, started by
// mistake: it renewed the record after this server's last write, so this
// server's clean stop leaves that record running, and a restore still
// watches it.
func TestAStopLeavesARecordItDidNotWriteLast(t *testing.T) {
	r, live, _, _ := liveRig(t)
	other := r.aliveRecord(time.Now().UTC(), r.keys)
	if _, err := r.storage.Put(r.ctx, layout.OwnerAliveKey, bytes.NewReader(other)); err != nil {
		t.Fatal(err)
	}
	if err := live.Alive.Stop(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := r.aliveBytes(); !bytes.Equal(got, other) {
		t.Errorf("the stop wrote over another server's renewal: %q, want %q", got, other)
	}
}

// TestAStopAfterAFailedStepMarksNothingStopped guards a stop whose earlier
// step did not end within its bound (its work may still write): no record
// is marked stopped, the running one stays for a restore to watch, and
// nothing is renewed after.
func TestAStopAfterAFailedStepMarksNothingStopped(t *testing.T) {
	r, live, _, _ := liveRig(t)
	before := r.aliveBytes()
	if err := live.Alive.Stop(r.ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := r.aliveBytes(); !bytes.Equal(got, before) {
		t.Errorf("a stop after a failed step rewrote the record: %q, want the running %q", got, before)
	}
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the check after the stop: %q, %v", reason, err)
	}
	if got := r.aliveBytes(); !bytes.Equal(got, before) {
		t.Errorf("a check after the stop renewed the record: %q", got)
	}
}

// TestAStopMarksARenewalThatLandedAfterItFailed guards the stopped mark
// against a renewal the server saw fail that the storage kept anyway (a
// write cut by the renewer's stop, or one whose answer was lost after the
// storage stored it): the record there is this run's, with a counter this
// process gave out but never saw written, so the clean stop still marks it
// stopped and a restore does not wait on a server that has gone.
func TestAStopMarksARenewalThatLandedAfterItFailed(t *testing.T) {
	r, live, _, _ := liveRig(t)
	a := live.Alive
	a.mu.Lock()
	a.counter++
	landed := a.counter
	a.mu.Unlock()
	b, err := record.EncodeOwnerAlive(record.OwnerAlive{Format: record.Format, Installation: r.id, Tenant: tenantID, Run: a.run,
		Counter: landed, Written: time.Now().UTC().Truncate(time.Microsecond)}, r.keys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.storage.Put(r.ctx, layout.OwnerAliveKey, bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	got, err := record.DecodeOwnerAlive(bytes.NewReader(r.aliveBytes()))
	if err != nil || !got.Stopped || got.Run != a.run || record.VerifyOwnerAlive(got, r.keys) != nil {
		t.Fatalf("after the clean stop the record is %+v (%v), want this run's marked stopped", got, err)
	}
}

// gatedValues answers as inner, but its first answer after it is armed
// waits until the gate opens or the caller gives up: a storage opened by it
// is slow, not dead.
type gatedValues struct {
	inner   place.Values
	entered chan struct{}
	open    chan struct{}
	once    *sync.Once
}

// wait holds the first call until the gate opens.
func (g gatedValues) wait(ctx context.Context) error {
	var err error
	g.once.Do(func() {
		close(g.entered)
		select {
		case <-g.open:
		case <-ctx.Done():
			err = ctx.Err()
		}
	})
	return err
}

// DirectoryRoots implements place.Values.
func (g gatedValues) DirectoryRoots(ctx context.Context) (settings.DirectoryRoots, error) {
	if err := g.wait(ctx); err != nil {
		return nil, err
	}
	return g.inner.DirectoryRoots(ctx)
}

// S3Endpoints implements place.Values.
func (g gatedValues) S3Endpoints(ctx context.Context) (settings.S3Endpoints, error) {
	if err := g.wait(ctx); err != nil {
		return nil, err
	}
	return g.inner.S3Endpoints(ctx)
}

// TestARenewerStopFinishesTheRenewalBeingWritten guards the server's stop
// against cutting a renewal in flight: the renewer's Stop lets the round
// running finish its write to a slow storage, so the renewal is stored and
// known to be, and the clean stop's mark that follows is not overwritten
// later by a cut write the storage still kept.
func TestARenewerStopFinishesTheRenewalBeingWritten(t *testing.T) {
	r, live, _, _ := liveRig(t)
	a := live.Alive
	g := gatedValues{entered: make(chan struct{}), open: make(chan struct{}), once: &sync.Once{}}
	a.mu.Lock()
	l := a.leases[tenantID]
	g.inner = l.check.Opener.Values
	l.check.Opener.Values = g
	a.leases[tenantID] = l
	a.mu.Unlock()
	before := r.aliveBytes()

	rn := a.Renewer(func(string) (bool, string, bool) { return true, tenantID, true })
	rn.seams.every = 10 * time.Millisecond
	if err := rn.Start(r.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no round began to write")
	}
	stopped := make(chan struct{})
	go func() { _ = rn.Stop(r.ctx); close(stopped) }()
	time.Sleep(100 * time.Millisecond)
	close(g.open)
	<-stopped

	a.mu.Lock()
	failing := len(a.failing)
	a.mu.Unlock()
	if failing != 0 || bytes.Equal(r.aliveBytes(), before) {
		t.Fatalf("the renewal being written at the stop failed (%d failing) or was not stored", failing)
	}
}
