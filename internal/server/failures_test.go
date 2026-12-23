// SPDX-License-Identifier: Apache-2.0

package server

import (
	"math"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestFailureTable guards the limits on failed calls: past the limit a
// refusal is slowed, at twice it a block starts once and lasts its time, a
// window that passed starts the count again, and the table never holds more
// callers than its bound nor forgets a block to make room.
func TestFailureTable(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	tab := newFailureTable(3)
	var got []verdict
	for range 4 {
		got = append(got, tab.fail("a", now, 2, time.Minute, time.Hour))
	}
	if got[0].slow || got[1].slow || !got[2].slow || got[2].blocked || !got[3].blocked || !got[3].until.Equal(now.Add(time.Hour)) {
		t.Errorf("verdicts %+v", got)
	}
	if b, until := tab.blocked("a", now.Add(59*time.Minute)); !b || !until.Equal(now.Add(time.Hour)) {
		t.Error("not blocked within the block")
	}
	if b, _ := tab.blocked("a", now.Add(time.Hour)); b {
		t.Error("still blocked when the block ended")
	}
	tab.fail("b", now, 2, time.Minute, time.Hour)
	tab.fail("b", now, 2, time.Minute, time.Hour)
	if v := tab.fail("b", now.Add(2*time.Minute), 2, time.Minute, time.Hour); v.slow {
		t.Error("a failure after the window counted the old ones")
	}
	tab.fail("c", now, 2, time.Minute, time.Hour)
	// Full: a, b, c. A new caller makes room by forgetting one that is not
	// blocked, never a.
	if v := tab.fail("d", now, 2, time.Minute, time.Hour); v.slow || v.blocked {
		t.Errorf("d: %+v", v)
	}
	if n, _ := tab.size(); n != 3 {
		t.Errorf("%d callers held, bound 3", n)
	}
	if b, _ := tab.blocked("a", now.Add(time.Minute)); !b {
		t.Error("a block was forgotten to make room")
	}
	// A flood of new callers forgets the oldest counts, and never a block.
	for i := range 100 {
		tab.fail(floodAddress(9, i), now, 2, time.Minute, time.Hour)
	}
	if n, _ := tab.size(); n != 3 {
		t.Errorf("%d callers held after a flood, bound 3", n)
	}
	if b, _ := tab.blocked("a", now.Add(time.Minute)); !b {
		t.Error("a flood of new callers lifted a block")
	}

	// Blocks are bounded too: a table full of running blocks starts no
	// other (the refusal is still slowed, and counted as untracked); one
	// whose block has ended makes room.
	full := newFailureTable(1)
	full.fail("x", now, 1, time.Minute, time.Hour)
	if v := full.fail("x", now, 1, time.Minute, time.Hour); !v.blocked {
		t.Fatalf("x: %+v", v)
	}
	full.fail("y", now, 1, time.Minute, time.Hour)
	if v := full.fail("y", now, 1, time.Minute, time.Hour); v.blocked || !v.slow {
		t.Errorf("y in a table full of blocks: %+v, want slowed and not blocked", v)
	}
	if b, _ := full.blocked("x", now); !b {
		t.Error("x's block was forgotten for y's")
	}
	if _, untracked := full.size(); untracked != 1 {
		t.Errorf("%d blocks not started, want 1", untracked)
	}
	later := now.Add(2 * time.Hour)
	full.fail("y", later, 1, time.Minute, time.Hour)
	if v := full.fail("y", later, 1, time.Minute, time.Hour); !v.blocked {
		t.Errorf("y after x's block ended: %+v, want blocked", v)
	}
}

// TestAnUnreadTokenIsSlowedAsAForgedOneAndNeverBlocks guards a token that could
// not be looked up: up to the call that would block a forger, its refusals are
// slowed from the same call on, so a watcher cannot tell the two by their
// pace; it never blocks; and it takes nothing from the count of the failures
// that do, in either order.
func TestAnUnreadTokenIsSlowedAsAForgedOneAndNeverBlocks(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	const limit = 3
	tab := newFailureTable(8)
	for i := range 2 * limit {
		forged, unread := tab.fail("forger", now, limit, time.Minute, time.Hour), tab.failUnread("viewer", now, limit, time.Minute)
		if forged.slow != unread {
			t.Errorf("call %d: a forged token is slowed %v, one not looked up %v", i+1, forged.slow, unread)
		}
	}
	for range 100 {
		tab.failUnread("viewer", now, limit, time.Minute)
	}
	if b, _ := tab.blocked("viewer", now); b {
		t.Error("an address is blocked for tokens that could not be looked up")
	}
	for i := range 2 * limit {
		if v := tab.fail("viewer", now, limit, time.Minute, time.Hour); v.blocked != (i == 2*limit-1) {
			t.Errorf("forged token %d after them: %+v", i+1, v)
		}
	}
}

// TestBlockedNeverWaitsOnAFlood guards that the check every request makes,
// whether its caller is blocked, does not wait on the failures of a flood:
// with the counts' lock held, as a flood holds it, blocked still answers.
// Making room by a scan of the whole table under one lock that blocked
// shared held each request for milliseconds while a flood ran.
func TestBlockedNeverWaitsOnAFlood(t *testing.T) {
	now := time.Unix(1000, 0)
	tab := newFailureTable(4)
	tab.fail("a", now, 1, time.Minute, time.Hour)
	tab.fail("a", now, 1, time.Minute, time.Hour)
	tab.mu.Lock()
	defer tab.mu.Unlock()
	done := make(chan bool, 1)
	go func() {
		b, _ := tab.blocked("a", now)
		done <- b
	}()
	select {
	case b := <-done:
		if !b {
			t.Error("a is not blocked")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked waited on the counts' lock")
	}
}

// floodAddress returns the address of the i-th caller of flood number f, a
// distinct IPv6 /64 for each, so each counts as a new caller.
func floodAddress(f, i int) string {
	return addressKey(netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, byte(f), byte(i >> 16), byte(i >> 8), byte(i), 15: 1})) //nolint:gosec // G115: each byte is the low eight bits on purpose.
}

// fullTable returns a table of maxTrackedAddresses callers, each counting a
// failure at now.
func fullTable(now time.Time) *failureTable {
	tab := newFailureTable(maxTrackedAddresses)
	for i := range maxTrackedAddresses {
		tab.fail(floodAddress(0, i), now, 10, time.Minute, 15*time.Minute)
	}
	return tab
}

// BenchmarkFailNewCallerFullTable measures a failure of a caller not yet
// counted when the table is full of callers still counting, as in a flood
// of bad keys from many addresses: the cost of making room for it. Run with
//
//	go test -run '^$' -bench 'BenchmarkFailNewCallerFullTable|BenchmarkBlockedDuringFlood' ./internal/server
func BenchmarkFailNewCallerFullTable(b *testing.B) {
	now := time.Unix(1000, 0)
	tab := fullTable(now)
	b.ResetTimer()
	for i := range b.N {
		tab.fail(floodAddress(1, i), now.Add(time.Second), 10, time.Minute, 15*time.Minute)
	}
}

// BenchmarkBlockedDuringFlood measures the check every request off the
// local socket makes, whether its address is blocked, while four floods of
// new addresses fail into a full table at once.
func BenchmarkBlockedDuringFlood(b *testing.B) {
	now := time.Unix(1000, 0)
	tab := fullTable(now)
	var stop atomic.Bool
	var wg sync.WaitGroup
	for f := range 4 {
		wg.Go(func() {
			for i := 0; !stop.Load(); i++ {
				tab.fail(floodAddress(2+f, i), now.Add(time.Second), 10, time.Minute, 15*time.Minute)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	b.ResetTimer()
	for range b.N {
		tab.blocked("198.51.100.1", now)
	}
	b.StopTimer()
	stop.Store(true)
	wg.Wait()
}

// TestFailureTableHugeLimit guards the block at twice the limit against an
// int overflow: on a 32-bit build 2 * (1 << 30) is negative, which blocked
// a caller at its first refusal.
func TestFailureTableHugeLimit(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	tab := newFailureTable(3)
	for _, limit := range []int{1 << 30, math.MaxInt} {
		v := tab.fail("huge", now, limit, time.Minute, time.Hour)
		if v.slow || v.blocked {
			t.Errorf("limit %d: the first refusal gave %+v, want neither slowed nor blocked", limit, v)
		}
	}
}

// TestFailureTableListAndLift guards list and lift: list answers only the
// blocks running, with when each started and ends; lift ends one block and
// forgets its caller's count, so the caller's next failures count from
// none, leaves every other block as it was, and reports false for a block
// that ended or never ran; and a table full of blocks, then lifted and
// blocked again many times, never holds more names in its queues than it
// may, so a later block of a new caller still starts.
func TestFailureTableListAndLift(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	tab := newFailureTable(3)
	blockOf := func(who string, at time.Time) {
		t.Helper()
		for range 4 {
			tab.fail(who, at, 2, time.Minute, time.Hour)
		}
		if b, _ := tab.blocked(who, at); !b {
			t.Fatalf("%s is not blocked", who)
		}
	}
	blockOf("a", now)
	blockOf("b", now.Add(time.Minute))
	got := tab.list(now.Add(2 * time.Minute))
	if len(got) != 2 {
		t.Fatalf("listed %+v, want a and b", got)
	}
	for _, l := range got {
		want := now
		if l.who == "b" {
			want = now.Add(time.Minute)
		}
		if !l.since.Equal(want) || !l.until.Equal(want.Add(time.Hour)) {
			t.Errorf("block %+v: want started %v, ending an hour later", l, want)
		}
	}
	if got := tab.list(now.Add(time.Hour + 30*time.Second)); len(got) != 1 || got[0].who != "b" {
		t.Errorf("after a's block ended, listed %+v, want only b", got)
	}

	b, ok := tab.lift("a", now.Add(2*time.Minute))
	if !ok || !b.since.Equal(now) {
		t.Fatalf("lift of a: %+v %v", b, ok)
	}
	if blocked, _ := tab.blocked("a", now.Add(2*time.Minute)); blocked {
		t.Error("a is still blocked after its lift")
	}
	if blocked, _ := tab.blocked("b", now.Add(2*time.Minute)); !blocked {
		t.Error("the lift of a lifted b")
	}
	// The count was forgotten: the failures counted while the block ran (a
	// blocked address still has values of a key's form judged) do not
	// carry over, so a failure after the lift is neither slowed nor a block.
	at := now.Add(2 * time.Minute)
	blockOf("c", at)
	tab.fail("c", at, 2, time.Minute, time.Hour)
	tab.fail("c", at, 2, time.Minute, time.Hour)
	if _, ok := tab.lift("c", at); !ok {
		t.Fatal("c not lifted")
	}
	if v := tab.fail("c", at, 2, time.Minute, time.Hour); v.slow || v.blocked {
		t.Errorf("c's first failure after its lift: %+v, want its count started afresh", v)
	}
	if _, ok := tab.lift("a", now.Add(2*time.Minute)); ok {
		t.Error("a second lift of a reported a block")
	}
	if _, ok := tab.lift("never", now); ok {
		t.Error("a lift of a caller never blocked reported a block")
	}
	if _, ok := tab.lift("b", now.Add(2*time.Hour)); ok {
		t.Error("a lift of a block that ended reported a block")
	}

	// Block and lift again and again: the queues never overflow.
	for i := range 50 {
		at := now.Add(time.Duration(3+i) * time.Minute)
		who := floodAddress(7, i%4)
		blockOf(who, at)
		if _, ok := tab.lift(who, at); !ok {
			t.Fatalf("round %d: %s not lifted", i, who)
		}
		if tab.blockOrder.size > 3 || tab.countOrder.size > 3 {
			t.Fatalf("round %d: queues of %d and %d names, bound 3", i, tab.blockOrder.size, tab.countOrder.size)
		}
	}
	end := now.Add(3 * time.Hour)
	for _, who := range []string{"x", "y", "z"} {
		blockOf(who, end)
	}
	if got := tab.list(end); len(got) != 3 {
		t.Errorf("after the rounds, a full table lists %+v, want x, y and z", got)
	}
}

// TestFIFORemove guards the removal of a name from a queue that has wrapped
// around its ring: every copy goes, the others keep their order, and the
// queue takes pushes up to its capacity again.
func TestFIFORemove(t *testing.T) {
	q := newFIFO(4)
	for _, n := range []string{"a", "b", "c"} {
		q.push(n)
	}
	q.pop()
	q.push("b")
	q.push("d") // the ring wrapped: b c b d
	q.remove("b")
	if q.size != 2 {
		t.Fatalf("size %d after removing b, want 2", q.size)
	}
	q.push("e")
	q.push("f")
	var got []string
	for q.size > 0 {
		got = append(got, q.pop())
	}
	if strings.Join(got, " ") != "c d e f" {
		t.Errorf("order %v, want c d e f", got)
	}
}
