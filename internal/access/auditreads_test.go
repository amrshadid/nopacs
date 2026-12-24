// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// heldStore makes m's appends of anything but a drop notice wait until
// release is closed (or their context ends), and returns a channel that
// receives once the writer is held in such an append.
func heldStore(m *memStore, release chan struct{}) chan struct{} {
	entered := make(chan struct{}, 1)
	m.appendFn = func(ctx context.Context, entries []master.AuditEntry) error {
		if isNotice(entries) {
			return nil
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return entered
}

// durableAccess returns an Access over m whose audit.reads reads as
// durable while durable holds true, with a record queue of two and
// batches of one, once it has read the setting at least once.
func durableAccess(t *testing.T, m *memStore, durable *atomic.Bool) *access.Access {
	t.Helper()
	a := newMemAccessWith(t, m, access.Config{RecordQueue: 2, RefusalQueue: 2, AuditBatch: 1, AuditInterval: time.Hour,
		ReadsInterval: time.Millisecond,
		DurableReads:  func(context.Context) (bool, error) { return durable.Load(), nil }})
	waitFor(t, "a read of audit.reads", func() bool { return access.ReadsRounds(a) > 0 })
	return a
}

// TestDurableReadsWait guards audit.reads durable: with the writer held in
// an append and the record queue full, a read's entry waits for room
// instead of being dropped, the request returns once there is room, and
// every read's entry is written; refusals meanwhile are still dropped and
// counted, never waited on.
func TestDurableReadsWait(t *testing.T) {
	m, full := newMem(t)
	release := make(chan struct{})
	entered := heldStore(m, release)
	var durable atomic.Bool
	durable.Store(true)
	a := durableAccess(t, m, &durable)
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered // the writer holds the first read's entry
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	a.Record(d, master.OutcomeDone, "", access.Facts{}) // the queue of two is full
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Record(d, master.OutcomeDone, "", access.Facts{})
	}()
	select {
	case <-done:
		t.Fatal("a read's entry under audit.reads durable did not wait for room in a full queue")
	case <-time.After(100 * time.Millisecond):
	}
	refuse(t, a, 5, "refused") // two fill the refusals' queue, three are dropped
	if s := a.AuditStats(); s.DroppedRecords != 0 || s.DroppedRefusals != 3 {
		t.Fatalf("stats %+v while held; want no read dropped and 3 refusals dropped", s)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting read did not return once the writer took entries again")
	}
	if err := a.FlushAudit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(m.kept("read")); got != 4 {
		t.Fatalf("%d reads written, want all 4", got)
	}
	if s := a.AuditStats(); s.DroppedRecords != 0 {
		t.Fatalf("stats %+v; want no read dropped", s)
	}
}

// dimseEntry is the entry a receiver records for a caller it judged
// itself, with outcome.
func dimseEntry(id string, outcome master.Outcome) master.AuditEntry {
	return master.AuditEntry{ID: id, Time: t0, RemoteAddress: "192.0.2.7:4000", Method: "dimse.Associate",
		Outcome: outcome, Details: map[string]string{"calling_ae": "UNLISTED"}}
}

// TestDurableNeverWaitsForRefused guards the refusals that reach the record
// queue (a receiver's refusal of a caller it does not list, recorded with
// RecordEntryTo): under audit.reads durable, with the writer held and the
// queue full, such an entry is dropped and counted at once, so a flood of
// unlisted callers never holds a listener's goroutine; an allowed entry
// recorded the same way still waits for room.
func TestDurableNeverWaitsForRefused(t *testing.T) {
	m, full := newMem(t)
	release := make(chan struct{})
	entered := heldStore(m, release)
	var durable atomic.Bool
	durable.Store(true)
	a := durableAccess(t, m, &durable)
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	a.Record(d, master.OutcomeDone, "", access.Facts{}) // the queue of two is full
	refused := make(chan struct{})
	go func() {
		defer close(refused)
		for i := range 20 {
			a.RecordEntryTo(nil, dimseEntry("r"+strconv.Itoa(i), master.OutcomeRefused))
		}
	}()
	select {
	case <-refused:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("refused entries waited for room under audit.reads durable")
	}
	if s := a.AuditStats(); s.DroppedRecords != 20 {
		t.Errorf("stats %+v; want the 20 refused entries dropped and counted", s)
	}
	allowed := make(chan struct{})
	go func() {
		defer close(allowed)
		a.RecordEntryTo(nil, dimseEntry("ok", master.OutcomeDone))
	}()
	select {
	case <-allowed:
		t.Error("an allowed entry did not wait for room under audit.reads durable")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-allowed
}

// TestDurableWaitEndsWithRequest guards the wait of audit.reads durable
// against a caller that went away: once the context the request was
// checked with ends, its entry stops waiting and is dropped and counted.
func TestDurableWaitEndsWithRequest(t *testing.T) {
	m, full := newMem(t)
	release := make(chan struct{})
	defer close(release)
	entered := heldStore(m, release)
	var durable atomic.Bool
	durable.Store(true)
	a := durableAccess(t, m, &durable)
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	a.Record(d, master.OutcomeDone, "", access.Facts{}) // the queue of two is full
	ctx, cancel := context.WithCancel(context.Background())
	gone, err := a.Check(ctx, access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Record(gone, master.OutcomeDone, "", access.Facts{})
	}()
	select {
	case <-done:
		t.Fatal("the entry did not wait while its request was live")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the entry kept waiting after its request ended")
	}
	if s := a.AuditStats(); s.DroppedRecords != 1 {
		t.Errorf("stats %+v; want the abandoned entry dropped and counted", s)
	}
}

// TestCountedReadsDrop guards audit.reads counted, and a change from
// durable back to it: once the setting reads counted again, a read's
// entry that finds the queue full is dropped and counted at once.
func TestCountedReadsDrop(t *testing.T) {
	m, full := newMem(t)
	release := make(chan struct{})
	defer close(release)
	entered := heldStore(m, release)
	var durable atomic.Bool
	durable.Store(true)
	a := durableAccess(t, m, &durable)
	durable.Store(false)
	after := access.ReadsRounds(a)
	waitFor(t, "a read of audit.reads after the change", func() bool { return access.ReadsRounds(a) > after+1 })
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered
	start := time.Now()
	for range 5 {
		a.Record(d, master.OutcomeDone, "", access.Facts{})
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("5 reads under audit.reads counted took %v with the writer held", el)
	}
	if s := a.AuditStats(); s.DroppedRecords != 3 {
		t.Fatalf("stats %+v; want 3 reads dropped (two queued)", s)
	}
}

// TestDurableReadKeepsLastOnError guards a read of audit.reads that fails:
// the value read last holds, so a master that stops answering does not
// quietly turn durable entries droppable.
func TestDurableReadKeepsLastOnError(t *testing.T) {
	m, full := newMem(t)
	release := make(chan struct{})
	entered := heldStore(m, release)
	var fail atomic.Bool
	a := newMemAccessWith(t, m, access.Config{RecordQueue: 1, AuditBatch: 1, AuditInterval: time.Hour,
		ReadsInterval: time.Millisecond,
		DurableReads: func(context.Context) (bool, error) {
			if fail.Load() {
				return false, fault.New(fault.Unavailable, "test: the master does not answer")
			}
			return true, nil
		}})
	waitFor(t, "a read of audit.reads", func() bool { return access.ReadsRounds(a) > 0 })
	fail.Store(true)
	after := access.ReadsRounds(a)
	waitFor(t, "failed reads of audit.reads", func() bool { return access.ReadsRounds(a) > after+1 })
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Record(d, master.OutcomeDone, "", access.Facts{})
	}()
	select {
	case <-done:
		t.Fatal("a failed read of audit.reads made entries droppable")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-done
	if s := a.AuditStats(); s.DroppedRecords != 0 {
		t.Fatalf("stats %+v; want no read dropped", s)
	}
}

// TestCloseEndsDurableWait guards Close against a read waiting under
// audit.reads durable while the writer is stuck in a store that ignores
// its context: Close still returns at its deadline, the waiting read
// returns, and its entry is counted as dropped, so every entry handed in
// is counted once.
func TestCloseEndsDurableWait(t *testing.T) {
	m, full := newMem(t)
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	entered := make(chan struct{}, 1)
	m.appendFn = func(context.Context, []master.AuditEntry) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-never
		return nil
	}
	a, err := access.New(access.Config{Store: m, Clock: func() time.Time { return t0 }, NewID: ids("c"), RecordQueue: 1,
		AuditBatch: 1, AuditInterval: time.Hour, ReadsInterval: time.Millisecond,
		DurableReads: func(context.Context) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a read of audit.reads", func() bool { return access.ReadsRounds(a) > 0 })
	d, err := a.Check(context.Background(), access.APIKey(full), access.Authenticated(), facts("read"))
	if err != nil {
		t.Fatal(err)
	}
	a.Record(d, master.OutcomeDone, "", access.Facts{})
	<-entered
	a.Record(d, master.OutcomeDone, "", access.Facts{}) // fills the queue of one
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.Record(d, master.OutcomeDone, "", access.Facts{}) // waits
	}()
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := a.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("Close took %v with a deadline of 100ms: a durable wait held it", el)
	}
	wg.Wait()
	if s := a.AuditStats(); accounted(s) != 3 || s.DroppedRecords != 1 {
		t.Fatalf("stats %+v; want 3 entries counted, the waiting one dropped", s)
	}
}

// TestCloseCancelsAReadOfAuditReadsAtOnce guards the store Close leaves to
// its caller: a read of audit.reads in flight is canceled when Close
// begins, not at its deadline, and has returned when Close does, so no
// query of the worker still holds the master when the caller closes it.
func TestCloseCancelsAReadOfAuditReadsAtOnce(t *testing.T) {
	m, _ := newMem(t)
	entered := make(chan struct{}, 1)
	var ended atomic.Bool
	a := newMemAccessWith(t, m, access.Config{ReadsInterval: time.Hour,
		DurableReads: func(ctx context.Context) (bool, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			ended.Store(true)
			return false, ctx.Err()
		}})
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	began := time.Now()
	err := a.Close(ctx)
	if took := time.Since(began); err != nil || took > 2*time.Second {
		t.Fatalf("Close answered %v after %v; want nil at once", err, took)
	}
	if !ended.Load() {
		t.Fatal("Close returned with the read of audit.reads still in flight")
	}
}

// TestCloseSaysAReadOfAuditReadsOutlivedIt guards the other side: a read of
// audit.reads in a store that ignores its context, still in flight at
// Close's deadline, makes Close answer the deadline, not nil.
func TestCloseSaysAReadOfAuditReadsOutlivedIt(t *testing.T) {
	m, _ := newMem(t)
	entered, never := make(chan struct{}, 1), make(chan struct{})
	a := newMemAccessWith(t, m, access.Config{ReadsInterval: time.Hour,
		DurableReads: func(context.Context) (bool, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-never
			return false, nil
		}})
	// Registered after the Access, so it runs before the Access's own
	// cleanup, which waits for the read.
	t.Cleanup(func() { close(never) })
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := a.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close answered %v with a read of audit.reads still in flight; want the deadline", err)
	}
}
