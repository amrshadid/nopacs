// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestFailedListKeepsOneRefreshTimer guards a list whose first page never came:
// every tick asks again, and the timer is one chain, armed once by the list
// and kept going by each tick. A chain that doubled on every interval flooded
// a failing server with calls.
func TestFailedListKeepsOneRefreshTimer(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addTenants(f, 2)
		f.FailWith(nopacsv1connect.TenantServiceListTenantsProcedure, connect.CodeUnavailable, "database is down")
	})
	armed := armTimers(r)
	r.key("1")
	id := r.m.top().sid()
	if *armed != 1 || r.calls("ListTenants") != 1 {
		t.Fatalf("opening armed %d timers and called %d times, want 1 and 1", *armed, r.calls("ListTenants"))
	}
	for range 3 {
		r.send(tickMsg{to: id})
	}
	if *armed != 4 {
		t.Errorf("after three ticks %d timers were armed, want 4 (one at the start, one per tick)", *armed)
	}
	if got := r.calls("ListTenants"); got != 4 {
		t.Errorf("after three ticks the server was called %d times, want 4", got)
	}
}

// eventRig opens the quarantine list of the lab tenant, which follows the
// tenant's events, with the timers counted and the clock in the test's hand.
func eventRig(t *testing.T) (*rig, int, *int, *time.Time) {
	t.Helper()
	r := newRig(t, 100, 30, addLab)
	r.key("1", "enter", "h")
	r.expect("Quarantine of lab1")
	armed := armTimers(r)
	clock := fixedNow
	r.m.c.now = func() time.Time { return clock }
	return r, r.m.top().sid(), armed, &clock
}

// TestEventsDuringAReadAreKeptAndReadOnce guards the events that arrive faster
// than the list reads: the first reads at once, the ones within a second of it
// are not dropped but held, one timer is armed for all of them, and when it
// fires one read follows, never more than one a second.
func TestEventsDuringAReadAreKeptAndReadOnce(t *testing.T) {
	r, id, armed, clock := eventRig(t)
	before := r.calls("ListQuarantinedFiles")
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c1"}})
	if got := r.calls("ListQuarantinedFiles") - before; got != 1 {
		t.Fatalf("the first event made %d reads, want 1", got)
	}
	r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0002", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 10, QuarantineTime: timestamp(0)}, "")
	// Each event also makes the stream end and ask to be followed again, which
	// arms a timer of its own: the flush timer is the one the first held event
	// arms more than the second does.
	*armed = 0
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c2"}})
	firstHeld := *armed
	*armed = 0
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c3"}})
	secondHeld := *armed
	if got := r.calls("ListQuarantinedFiles") - before; got != 1 {
		t.Errorf("events within a second made %d reads in all, want 1", got)
	}
	r.refuse("q-0002")
	if firstHeld != secondHeld+1 {
		t.Errorf("the first held event armed %d timers and the second %d: want one flush timer in all", firstHeld, secondHeld)
	}
	// The timer fires too soon: it waits again rather than reading.
	*clock = clock.Add(300 * time.Millisecond)
	r.send(flushMsg{to: id})
	if got := r.calls("ListQuarantinedFiles") - before; got != 1 {
		t.Errorf("a flush within the second read: %d reads", got)
	}
	*clock = clock.Add(2 * time.Second)
	r.send(flushMsg{to: id})
	if got := r.calls("ListQuarantinedFiles") - before; got != 2 {
		t.Errorf("the flush made %d reads in all, want 2", got)
	}
	r.expect("q-0002")
	// Nothing is left held: a second flush reads nothing.
	*clock = clock.Add(2 * time.Second)
	r.send(flushMsg{to: id})
	if got := r.calls("ListQuarantinedFiles") - before; got != 2 {
		t.Errorf("a flush with nothing held read again: %d reads", got)
	}
}

// TestEventWhileReadingIsReadAfterIt guards an event that arrives while a read
// is in flight: it is remembered, and the read it asks for follows once the
// first has ended, not dropped.
func TestEventWhileReadingIsReadAfterIt(t *testing.T) {
	r, id, armed, clock := eventRig(t)
	*clock = clock.Add(time.Hour)
	// Someone is at the program: the hour is the gate's, not an idle one.
	r.m.c.lastInput = *clock
	l := r.m.top().(listScreen)
	l.loading = true
	r.m.stack[len(r.m.stack)-1] = l
	before := r.calls("ListQuarantinedFiles")
	*armed = 0
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c9"}})
	if got := r.calls("ListQuarantinedFiles") - before; got != 0 {
		t.Fatalf("an event during a read made %d reads, want 0", got)
	}
	if !r.m.top().(listScreen).gate.stale {
		t.Fatalf("the event during a read was dropped, not remembered")
	}
	// The read is still in flight at the flush: wait once more, arming a timer.
	*armed = 0
	r.send(flushMsg{to: id})
	if got := r.calls("ListQuarantinedFiles") - before; got != 0 || *armed != 1 {
		t.Fatalf("a flush during a read made %d reads and armed %d timers, want 0 and 1", got, *armed)
	}
	l = r.m.top().(listScreen)
	l.loading = false
	r.m.stack[len(r.m.stack)-1] = l
	*clock = clock.Add(2 * time.Second)
	r.send(flushMsg{to: id})
	if got := r.calls("ListQuarantinedFiles") - before; got != 1 {
		t.Errorf("the event was not read after the read ended: %d reads", got)
	}
}
