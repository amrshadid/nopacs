// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"crypto/sha256"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// repeatRig is an Access over a store in memory with a queue of two entries
// and batches of one, and a clock in the test's hand.
type repeatRig struct {
	t     *testing.T
	m     *memStore
	a     *access.Access
	full  string
	clock atomic.Pointer[time.Time]
}

// newRepeatRig returns a repeatRig; appendFn, when not nil, is what the log
// does with a batch, and durable is audit.reads.
func newRepeatRig(t *testing.T, appendFn func(context.Context, []master.AuditEntry) error, durable bool) *repeatRig {
	t.Helper()
	m, full := newMem(t)
	m.appendFn = appendFn
	r := &repeatRig{t: t, m: m, full: full}
	now := t0
	r.clock.Store(&now)
	a, err := access.New(access.Config{Store: m, Clock: func() time.Time { return *r.clock.Load() }, NewID: ids("rep"),
		RecordQueue: 2, AuditBatch: 1, AuditInterval: time.Hour, AuditRetries: 1, AuditBackoff: time.Millisecond,
		ReadsInterval: time.Millisecond, DurableReads: func(context.Context) (bool, error) { return durable, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	waitFor(t, "a read of audit.reads", func() bool { return access.ReadsRounds(a) > 0 })
	r.a = a
	return r
}

// pass moves the clock on by d.
func (r *repeatRig) pass(d time.Duration) {
	now := r.clock.Load().Add(d)
	r.clock.Store(&now)
}

// read makes one read of method with ctx, marked repeated or not.
func (r *repeatRig) read(ctx context.Context, method string, marked bool) {
	f := facts(method)
	f.RepeatedReads = marked
	d, err := r.a.Check(ctx, access.APIKey(r.full), access.Authenticated(), f)
	if err != nil {
		r.t.Error(err)
		return
	}
	d.RepeatOf(sha256.Sum256([]byte("the request")))
	r.a.Record(d, master.OutcomeDone, "", access.Facts{})
}

// hold gives the writer an entry it is held in and fills the queue, so the
// next entry finds no room.
func (r *repeatRig) hold(entered chan struct{}) {
	r.read(context.Background(), "filler", false)
	<-entered
	r.read(context.Background(), "filler", false)
	r.read(context.Background(), "filler", false)
}

// logged flushes the log and returns how many reads the entries of method
// stand for.
func (r *repeatRig) logged(method string) int {
	r.t.Helper()
	if err := r.a.FlushAudit(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return stoodFor(r.t, r.m.kept(method))
}

// heldRig is a repeatRig whose log holds the writer until release is closed.
func heldRig(t *testing.T, durable bool) (r *repeatRig, entered, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	m := &memStore{}
	entered = heldStore(m, release)
	return newRepeatRig(t, m.appendFn, durable), entered, release
}

// TestAnEntryWithNoRoomGoesBackToItsRun guards the count of repeated reads
// when the log is too slow: an entry that finds the queue full, the first of
// a run or a later one, is not lost with the reads it stands for, nor is the
// run taken as written. The next read is written, with all of them, and no
// read is counted as dropped.
func TestAnEntryWithNoRoomGoesBackToItsRun(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run("the first entry "+strconv.FormatBool(first), func(t *testing.T) {
			r, entered, release := heldRig(t, false)
			ctx := context.Background()
			if !first {
				// Written before the log is held: it is what holds it.
				r.read(ctx, "read", true)
				<-entered
				for range 15 {
					r.pass(4 * time.Minute)
					r.read(ctx, "filler", false)
					if r.clock.Load().Sub(t0) < time.Hour {
						r.read(ctx, "read", true)
					}
				}
			} else {
				r.hold(entered)
			}
			for range 59 {
				r.read(ctx, "read", true)
			}
			dropped := r.a.AuditStats().DroppedRecords
			close(release)
			if err := r.a.FlushAudit(ctx); err != nil {
				t.Fatal(err)
			}
			r.read(ctx, "read", true)
			want := 60
			if !first {
				want += 15
			}
			if got := r.logged("read"); got != want {
				t.Errorf("the log tells of %d reads, want all %d: %+v", got, want, r.m.kept("read"))
			}
			if first && dropped != 0 {
				t.Errorf("%d reads counted as dropped that went back to their run", dropped)
			}
		})
	}
}

// TestADroppedEntryCountsTheReadsItCarried guards what is said of an entry
// whose run is over when its wait for room ends: it is dropped, and counted
// as itself and the reads folded into it.
func TestADroppedEntryCountsTheReadsItCarried(t *testing.T) {
	r, entered, release := heldRig(t, true)
	defer close(release)
	ctx := context.Background()
	r.read(ctx, "read", true)
	<-entered
	for range 14 {
		r.pass(4 * time.Minute)
		r.read(ctx, "read", true)
	}
	r.pass(4 * time.Minute)
	r.read(ctx, "filler", false)
	r.read(ctx, "filler", false)
	wait := func() (context.CancelFunc, chan struct{}) {
		c, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); r.read(c, "read", true) }()
		// Once its run has given the entry out it has no way but to wait, or
		// to find its request ended, which comes to the same.
		waitFor(t, "the read's entry to be given out", func() bool { return access.LastGivenOut(r.a).Equal(*r.clock.Load()) })
		return cancel, done
	}
	// The hour's entry waits with 14 reads; the next sitting's first read
	// takes the run's place meanwhile.
	cancel, done := wait()
	r.pass(access.RepeatGap)
	cancelNext, doneNext := wait()
	cancel()
	<-done
	if s := r.a.AuditStats(); s.DroppedRecords != 15 {
		t.Errorf("%+v, want the entry dropped as the 15 reads it stands for", s)
	}
	cancelNext()
	<-doneNext
	if s := r.a.AuditStats(); s.DroppedRecords != 15 {
		t.Errorf("%+v: an entry that went back to its run was counted as dropped", s)
	}
}

// TestRepeatedReadsAtOnceAreAllAccountedFor guards the counts against
// requests at once with a queue that keeps filling: every read is in the log,
// as an entry or in one's count, or counted as dropped, and none twice.
func TestRepeatedReadsAtOnceAreAllAccountedFor(t *testing.T) {
	r := newRepeatRig(t, func(context.Context, []master.AuditEntry) error {
		time.Sleep(200 * time.Microsecond)
		return nil
	}, false)
	const callers, each = 8, 150
	var wg sync.WaitGroup
	for c := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				if c == 0 && i%10 == 0 {
					r.pass(access.RepeatGap)
				}
				r.read(context.Background(), "read", true)
			}
		}()
	}
	wg.Wait()
	if err := r.a.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := r.a.AuditStats()
	if got := stoodFor(t, r.m.kept("read")) + int(s.Dropped()); got != callers*each { //nolint:gosec // G115: a small count.
		t.Errorf("%d reads accounted for of %d: %+v", got, callers*each, s)
	}
}

// TestAnEntryTheLogRefusesCountsItsReads guards an entry queued and then not
// taken by the log, because the log refuses it or does not answer: no later
// entry carries its count, so what the server says it lost is every read the
// entry stood for.
func TestAnEntryTheLogRefusesCountsItsReads(t *testing.T) {
	for _, kind := range []fault.Kind{fault.Invalid, fault.Unavailable} {
		t.Run(kind.String(), func(t *testing.T) {
			r := newRepeatRig(t, func(_ context.Context, entries []master.AuditEntry) error {
				for _, e := range entries {
					if _, ok := e.Details[access.DetailRepeated]; ok {
						return fault.New(kind, "test: not taken")
					}
				}
				return nil
			}, false)
			for range 10 {
				r.read(context.Background(), "read", true)
			}
			r.pass(access.RepeatGap)
			if got := r.logged("read"); got != 1 {
				t.Fatalf("the log tells of %d reads, want the first only", got)
			}
			s := r.a.AuditStats()
			lost, other := s.Failed, s.Dropped()
			if kind == fault.Unavailable {
				lost, other = s.DroppedWrites, s.Failed
				if got := r.m.noticed(t); got != 9 {
					t.Errorf("the log's notice says %d were lost, want 9", got)
				}
			}
			if lost != 9 || other != 0 {
				t.Errorf("%+v, want 9 reads lost", s)
			}
		})
	}
}
