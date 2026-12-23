// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// AliveInterval is how often a running server renews each storage's
// liveness record (AliveRenewer).
const AliveInterval = time.Minute

// aliveRoundTimeout bounds one tenant's renewals in a round, so a storage
// that hangs holds a slot of the round for no longer than it.
const aliveRoundTimeout = AliveInterval / 2

// Alive is a running server's renewal of its storages' liveness records:
// one per process, shared by every check (OwnerCheck.Alive). A check that
// finds every owner record of a tenant letting this installation write
// (Fence) leaves the tenant's storages here; the renewal's own timer
// (AliveRenewer) rewrites their records every AliveInterval, whatever the
// registry's checks do: a check of a quiet tenant is skipped for longer
// than that on a driver that closes idle connections, and one whose tenant
// is busy is skipped at its turn.
type Alive struct {
	run string
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	counter int64
	// ended is set once the server marked its records stopped (Stop): no
	// record is renewed after.
	ended bool
	// leases are the tenants the last check let this installation write,
	// by tenant id.
	leases map[string]aliveLease
	// last is when each storage's record was last renewed, and failing the
	// storages whose last renewal failed, by tenant id and storage name.
	last    map[aliveKey]time.Time
	failing map[aliveKey]bool
	// wrote is the counter of the record this process last saw written on
	// each storage: the stopped mark is written over a record of this run
	// no older than it (stillOurs).
	wrote map[aliveKey]int64
}

// aliveLease is what a renewal needs of one tenant: the check that passed,
// which opens its storages, and the storages it found.
type aliveLease struct {
	check OwnerCheck
	pt    place.Tenant
	rows  []tenant.Storage
}

// aliveKey names one storage of one tenant.
type aliveKey struct{ tenant, storage string }

// NewAlive returns the renewal of a server that starts now: its run id is
// drawn here. now is its clock (nil is time.Now); log takes a storage whose
// renewal starts failing and its recovery, which never fence a tenant nor
// stop a check (nil discards them).
func NewAlive(now func() time.Time, log *slog.Logger) *Alive {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Alive{run: randid.ID(), log: log, now: now, leases: map[string]aliveLease{}, last: map[aliveKey]time.Time{},
		failing: map[aliveKey]bool{}, wrote: map[aliveKey]int64{}}
}

// hold is what a check that let this installation write every storage of
// the tenant found (inspect's findings) leaves for the renewal; a storage
// not renewed within the last AliveInterval is renewed at once, so a tenant
// just opened shows a running server before the renewal's next round.
func (c OwnerCheck) hold(ctx context.Context, id, name string, st tenant.Store, found []ownerFinding) {
	a := c.Alive
	if a == nil {
		return
	}
	l := aliveLease{check: c, pt: place.TenantOf(id, name, st)}
	for _, f := range found {
		l.rows = append(l.rows, f.row)
	}
	a.mu.Lock()
	a.leases[id] = l
	a.mu.Unlock()
	for _, s := range l.rows {
		a.write(ctx, l, s, false)
	}
}

// release drops the tenant's lease: a check found an owner record that does
// not let this installation write, so the tenant renews nothing, and a
// restore may take its storages once they go quiet.
func (a *Alive) release(id string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	delete(a.leases, id)
	a.mu.Unlock()
}

// next takes the counter of a renewal of k at now, unless force is false
// and k was renewed less than AliveInterval before now, or the records are
// marked stopped and this is not that last write (final).
func (a *Alive) next(k aliveKey, now time.Time, force, final bool) (int64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ended && !final {
		return 0, false
	}
	if last, ok := a.last[k]; !force && ok && now.Sub(last) >= 0 && now.Sub(last) < AliveInterval {
		return 0, false
	}
	a.counter++
	return a.counter, true
}

// write renews the liveness record of the storage s of the lease's tenant
// (next). A storage whose renewal fails is logged when it starts failing
// and when it is renewed again, not at every try: the record is advice, and
// a storage another check finds wrong is fenced by its owner record.
func (a *Alive) write(ctx context.Context, l aliveLease, s tenant.Storage, force bool) {
	a.put(ctx, l, s, force, false)
}

// put is write, the record marked stopped when final is set (Stop).
func (a *Alive) put(ctx context.Context, l aliveLease, s tenant.Storage, force, final bool) {
	now := a.now().UTC().Truncate(time.Microsecond)
	k := aliveKey{tenant: l.pt.ID, storage: s.Name}
	counter, ok := a.next(k, now, force, final)
	if !ok {
		return
	}
	c := l.check
	if final && !a.stillOurs(ctx, l, s, k) {
		return
	}
	b, err := record.EncodeOwnerAlive(record.OwnerAlive{Format: record.Format, Installation: c.Installation, Tenant: l.pt.ID, Run: a.run,
		Counter: counter, Written: now, Stopped: final}, c.Keys)
	if err == nil {
		err = c.putAlive(ctx, l.pt, s, b)
	}
	a.mu.Lock()
	was := a.failing[k]
	if err != nil {
		delete(a.last, k)
		a.failing[k] = true
	} else {
		a.last[k] = now
		a.wrote[k] = counter
		delete(a.failing, k)
	}
	a.mu.Unlock()
	switch {
	case err != nil && !was:
		a.log.Warn("a storage's liveness record could not be renewed; it is tried again each minute", "tenant", l.pt.Name,
			"storage", s.Name, "kind", fault.KindOf(err).String(), "message", fault.Message(err))
	case err == nil && was:
		a.log.Info("a storage's liveness record is renewed again", "tenant", l.pt.Name, "storage", s.Name)
	}
}

// stillOurs reports whether the storage s still holds a record this process
// wrote there: its run (a random id each process draws), verified, with a
// counter this process gave out, at least the last it saw written. Another
// server of the installation, started by mistake on the same storages, may
// have renewed it since: its records carry its own run, and marking one
// stopped would let a restore take a storage a server still writes, so it is
// left as it is. A renewal this process saw fail may still have been stored
// (a write cut by the renewer's stop, or an answer lost after the storage
// kept it); its record is this run's all the same, and is marked. A record
// that cannot be read is left too: the restore then watches it.
func (a *Alive) stillOurs(ctx context.Context, l aliveLease, s tenant.Storage, k aliveKey) bool {
	a.mu.Lock()
	floor, issued := a.wrote[k], a.counter
	a.mu.Unlock()
	bs, err := l.check.Opener.OpenForReading(ctx, l.pt, s)
	if err != nil {
		return false
	}
	defer func() { _ = bs.Close() }()
	seen, err := readAlive(ctx, bs, l.check.Installation, l.pt.ID, l.check.Keys)
	return err == nil && seen.ok && !seen.record.Stopped && seen.record.Run == a.run &&
		seen.record.Counter >= floor && seen.record.Counter <= issued
}

// putAlive writes b as the liveness record of the storage s, opened as an
// advance opens it (OwnerCheck.advance).
func (c OwnerCheck) putAlive(ctx context.Context, pt place.Tenant, s tenant.Storage, b []byte) error {
	open := c.Opener.OpenBeside
	if c.Opener.Cleanups != nil {
		open = c.Opener.Open
	}
	bs, err := open(ctx, pt, s)
	if err != nil {
		return err
	}
	defer func() { _ = bs.Close() }()
	// A plain put: the record is advice, written by one server per storage,
	// and two copies writing it at once is just what a restore looks for.
	_, err = bs.Put(ctx, layout.OwnerAliveKey, bytes.NewReader(b))
	return err
}

// AliveServed answers, for a tenant's name, whether its storages are to be
// renewed now (the tenant is open and served), the id of the tenant the
// server knows by that name, and whether it knows one at all. It reads no
// database and waits on no lock.
type AliveServed func(name string) (serve bool, id string, known bool)

// AliveRenewer is the renewal's own timer: every AliveInterval it rewrites
// the liveness record of every storage of every tenant a check left in
// Alive and served says is served. A tenant the server no longer knows, or
// knows by that name under another id, is dropped; one not served (its database not answering, or fenced) is kept
// and renewed again once it is.
type AliveRenewer struct {
	alive  *Alive
	served AliveServed
	seams  aliveRenewerSeams
	// turn is how many rounds have begun; a round starts its tenants that
	// far along the list (only the rounds' one goroutine reads it).
	turn int

	stop context.CancelFunc
	// cut ends the round still running when Stop's grace runs out.
	cut  context.CancelFunc
	done sync.WaitGroup
}

// aliveRenewerSeams are the renewer's test seams.
type aliveRenewerSeams struct {
	// every, when set, is the period in place of AliveInterval.
	every time.Duration
}

// Renewer returns the timer that renews a's leases while served says so.
func (a *Alive) Renewer(served AliveServed) *AliveRenewer {
	return &AliveRenewer{alive: a, served: served}
}

// Start starts the rounds; it returns at once.
func (r *AliveRenewer) Start(ctx context.Context) error {
	every := AliveInterval
	if r.seams.every > 0 {
		every = r.seams.every
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	// A round runs under its own context, which Stop ends only when its
	// grace runs out, so a renewal being written when the server stops is
	// finished, not cut: a cut write may still be stored after the clean
	// stop's mark and leave the storage's record running.
	roundCtx, cut := context.WithCancel(context.WithoutCancel(ctx))
	r.stop, r.cut = cancel, cut
	r.done.Add(1)
	go func() {
		defer r.done.Done()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				// A tick and the stop may be ready together: the stop wins.
				if ctx.Err() != nil {
					return
				}
				r.round(roundCtx)
			}
		}
	}()
	return nil
}

// aliveStopGrace is how long Stop lets the round running finish its writes
// before it cuts them: a renewal takes milliseconds, so a second lets one
// finish without holding up the server's stop behind a storage that hangs.
// A write slower than that is cut and may still be stored after the clean
// stop's mark; the record then reads as running, and a restore watches it.
const aliveStopGrace = time.Second

// Stop ends the rounds: none starts once it is called, and the one running
// is waited for, cut after aliveStopGrace; none runs once it returns.
func (r *AliveRenewer) Stop(context.Context) error {
	if r.stop == nil {
		return nil
	}
	r.stop()
	finished := make(chan struct{})
	go func() { r.done.Wait(); close(finished) }()
	t := time.NewTimer(aliveStopGrace)
	defer t.Stop()
	select {
	case <-finished:
	case <-t.C:
		r.cut()
		<-finished
	}
	r.cut()
	return nil
}

// aliveRoundDeadline bounds a whole round, below one interval, so a round
// whose storages hang ends before the next is due; aliveRoundWidth is how
// many tenants a round renews at once, so one tenant whose storages hang
// delays the others' renewals by nothing.
const (
	aliveRoundDeadline = AliveInterval * 3 / 4
	aliveRoundWidth    = 4
)

// round renews every served tenant's storages once, up to aliveRoundWidth
// tenants at a time, within aliveRoundDeadline. A lease whose tenant the
// server no longer knows, or knows under that name with another id (the
// tenant removed and another made with its name), is dropped: renewing it
// would keep a record alive in the old tenant's places for ever.
func (r *AliveRenewer) round(ctx context.Context) {
	a := r.alive
	a.mu.Lock()
	leases := maps.Clone(a.leases)
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, aliveRoundDeadline)
	defer cancel()
	slots := make(chan struct{}, aliveRoundWidth)
	var wg sync.WaitGroup
	ids := slices.Sorted(maps.Keys(leases))
	if len(ids) > 0 {
		// Each round starts one tenant further along, so tenants whose
		// storages hang and fill every slot until the deadline cannot keep
		// the same tenants after them unrenewed round after round.
		k := r.turn % len(ids)
		ids = append(ids[k:], ids[:k]...)
	}
	r.turn++
	for _, id := range ids {
		l := leases[id]
		serve, servedID, known := r.served(l.pt.Name)
		if !known || servedID != id {
			a.mu.Lock()
			if cur, ok := a.leases[id]; ok && cur.pt.Name == l.pt.Name {
				delete(a.leases, id)
			}
			a.mu.Unlock()
			continue
		}
		if !serve {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			tctx, cancel := context.WithTimeout(ctx, aliveRoundTimeout)
			defer cancel()
			for _, s := range l.rows {
				a.write(tctx, l, s, true)
			}
		}()
	}
	wg.Wait()
}

// ReleaseName drops the lease of the tenant named name: the server let it
// go (registry.Config.Unregistered), so nothing is renewed in its places,
// even before the next round sees it gone.
func (a *Alive) ReleaseName(name string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, l := range a.leases {
		if l.pt.Name == name {
			delete(a.leases, id)
		}
	}
}

// aliveStopDeadline bounds the last writes of a server that stops (Stop),
// so a storage that does not answer never holds up its stop.
const aliveStopDeadline = 5 * time.Second

// Stop is the server's clean stop of its renewals, once it has drained its
// requests: it writes, for each storage of each tenant leased, the liveness
// record marked stopped (record.OwnerAlive.Stopped), up to aliveRoundWidth
// tenants at a time within aliveStopDeadline, and renews nothing after. A
// restore that reads such a record takes the storage at once, without the
// watch; a storage it could not write keeps its last running record, which
// a restore watches as it would a crashed server's. A server that starts
// again writes a running record at its first check of the tenant.
//
// clean says whether every step of the server's stop before this one ended
// within its bound. When one did not (a receiver, a pipeline or a
// corrections engine may still be writing), no record is marked stopped:
// each keeps its running record, which a restore watches. A record another
// server of the installation renewed since this one's last write is left
// as it is (stillOurs).
func (a *Alive) Stop(ctx context.Context, clean bool) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	a.ended = true
	leases := maps.Clone(a.leases)
	a.mu.Unlock()
	if !clean {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), aliveStopDeadline)
	defer cancel()
	slots := make(chan struct{}, aliveRoundWidth)
	var wg sync.WaitGroup
	for _, id := range slices.Sorted(maps.Keys(leases)) {
		l := leases[id]
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			for _, s := range l.rows {
				a.put(ctx, l, s, true, true)
			}
		}()
	}
	wg.Wait()
	return nil
}
