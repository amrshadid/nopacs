// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
)

// The limits on failed calls. Only failures are counted, never a request
// that succeeded, so a busy key or a busy proxy is never slowed however many
// requests it makes; and only refusals are slowed, never a request that
// will succeed.
//
// The counts are held in memory, per process: a restart forgets them, and
// two servers on one master count apart. For a limit on guessing that is
// acceptable: a restart costs an attacker one more window's worth of
// guesses against a secret of 256 bits, and keeping the counts in the
// master would cost a write per failure, which a flood would turn against
// the master itself.
const (
	// failureDelay is how long a refusal is held before it is answered once
	// its caller has failed more than the limit within the window.
	failureDelay = time.Second
	// maxTrackedAddresses and maxTrackedKeys bound the callers counted at
	// once, and the blocks held at once, so a flood from many addresses
	// cannot make the server hold unbounded memory: each entry is a few
	// dozen bytes.
	maxTrackedAddresses = 1 << 16
	maxTrackedKeys      = 1 << 16
)

// failureCount is one caller's failed calls in its current window: those that
// count toward a block, and, apart, every one a refusal is slowed by, which a
// token that could not be judged is too (failUnread).
type failureCount struct {
	blocks, slows failureWindow
}

// failureWindow counts calls from start.
type failureWindow struct {
	start time.Time
	count int
}

// add counts one call at now and reports whether it is past limit within
// window, and whether it reached twice limit, which starts the count again.
func (w *failureWindow) add(now time.Time, limit int, window time.Duration) (past, twice bool) {
	if now.Sub(w.start) > window {
		w.start, w.count = now, 0
	}
	w.count++
	// Twice the limit, written so it cannot overflow an int on a 32-bit
	// build whatever limit a caller passes (the setting is bounded far
	// below, but a limit near the int's top would make 2*limit negative and
	// block at the first refusal).
	if w.count > limit && w.count-limit >= limit {
		w.start, w.count = now, 0
		return true, true
	}
	return w.count > limit, false
}

// verdict is what a failure leads to.
type verdict struct {
	// slow holds the refusal for failureDelay before it is answered.
	slow bool
	// blocked is set on the failure that starts a block, which ends at
	// until; that failure is audited and raised as an event.
	blocked bool
	until   time.Time
}

// failureTable counts the failed calls of one kind of caller (addresses, or
// keys), bounded in size. Its methods are safe for concurrent use.
//
// The counts and the blocks are held apart, each under its own lock. A
// flood of failures from new callers takes only the counts' lock, and
// makes room by forgetting the caller counted longest ago, in constant
// time; the blocks are read under a read lock that only the start of a
// block writes, so the check of every request (blocked) never waits on a
// flood. A block is never forgotten to make room, so a flood of new
// callers cannot lift one.
type failureTable struct {
	max int

	mu     sync.Mutex
	counts map[string]*failureCount
	// countOrder holds the counted callers in the order they were first
	// counted; its oldest is forgotten to make room.
	countOrder fifo

	bmu    sync.RWMutex
	blocks map[string]blockSpan
	// blockOrder holds the blocked callers in the order their blocks
	// started, which is nearly the order they end.
	blockOrder fifo

	// untracked counts blocks that found the table full of blocks still
	// running, and were not started: the refusal is slowed, not blocked.
	untracked atomic.Uint64
}

// blockSpan is when one block started and when it ends.
type blockSpan struct {
	since, until time.Time
}

// newFailureTable returns a table that counts at most max callers and
// holds at most max blocks.
func newFailureTable(max int) *failureTable {
	return &failureTable{
		max:    max,
		counts: make(map[string]*failureCount), countOrder: newFIFO(max),
		blocks: make(map[string]blockSpan), blockOrder: newFIFO(max),
	}
}

// blocked reports whether who is blocked at now, and until when. It takes
// only the blocks' read lock.
func (t *failureTable) blocked(who string, now time.Time) (bool, time.Time) {
	t.bmu.RLock()
	b, ok := t.blocks[who]
	t.bmu.RUnlock()
	if !ok || !now.Before(b.until) {
		return false, time.Time{}
	}
	return true, b.until
}

// listedBlock is one block running, as list answers it.
type listedBlock struct {
	who string
	blockSpan
}

// list returns the blocks running at now, in no order. The table holds at
// most max blocks, so the answer is bounded; it is read under the blocks'
// read lock, which the check of a request shares.
func (t *failureTable) list(now time.Time) []listedBlock {
	t.bmu.RLock()
	defer t.bmu.RUnlock()
	out := make([]listedBlock, 0, len(t.blocks))
	for who, b := range t.blocks {
		if now.Before(b.until) {
			out = append(out, listedBlock{who: who, blockSpan: b})
		}
	}
	return out
}

// find returns the block of who running at now, if one is.
func (t *failureTable) find(who string, now time.Time) (blockSpan, bool) {
	t.bmu.RLock()
	b, ok := t.blocks[who]
	t.bmu.RUnlock()
	if !ok || !now.Before(b.until) {
		return blockSpan{}, false
	}
	return b, true
}

// lift ends the block of who running at now, and forgets the failures
// counted against who, so its next refusal starts a count of its own and
// is not one step from a new block. It reports the block lifted, and false
// when none ran. The block is removed under the blocks' lock and the count
// under the counts' lock, one after the other, never both held, as
// elsewhere. Each name is also taken out of its queue of order, so the
// queue never holds more names than its capacity once who is counted or
// blocked again; that walks the queue once, a cost only a person's lift
// pays.
func (t *failureTable) lift(who string, now time.Time) (blockSpan, bool) {
	t.bmu.Lock()
	b, ok := t.blocks[who]
	if ok {
		delete(t.blocks, who)
		t.blockOrder.remove(who)
	}
	t.bmu.Unlock()
	if !ok || !now.Before(b.until) {
		return blockSpan{}, false
	}
	t.mu.Lock()
	if _, counted := t.counts[who]; counted {
		delete(t.counts, who)
		t.countOrder.remove(who)
	}
	t.mu.Unlock()
	return b, true
}

// fail counts one failed call of who at now under the limits, and says what
// it leads to: past limit failures within window, a refusal is slowed; at
// twice limit, who is blocked for block and its count starts again.
func (t *failureTable) fail(who string, now time.Time, limit int, window, block time.Duration) verdict {
	slow, blocks := t.count(who, now, limit, window, true)
	if !blocks {
		return verdict{slow: slow}
	}
	until := now.Add(block)
	if !t.block(who, now, until) {
		t.untracked.Add(1)
		return verdict{slow: true}
	}
	return verdict{slow: true, blocked: true, until: until}
}

// failUnread counts one call of who whose token could not be judged, and
// reports whether its refusal is slowed: at the same call as if it had been
// forged, so the pace of the answers tells the two apart no more than the
// answers do, and never with a block, since the caller may hold a good link
// of a database that is away.
func (t *failureTable) failUnread(who string, now time.Time, limit int, window time.Duration) bool {
	slow, _ := t.count(who, now, limit, window, false)
	return slow
}

// count counts one failure of who and reports whether it is past limit
// within window (slow), and, when it counts toward a block (judged), whether
// it reached twice limit (blocks), which starts its count again.
func (t *failureTable) count(who string, now time.Time, limit int, window time.Duration, judged bool) (slow, blocks bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.counts[who]
	if !ok {
		if len(t.counts) >= t.max {
			delete(t.counts, t.countOrder.pop())
		}
		c = &failureCount{blocks: failureWindow{start: now}, slows: failureWindow{start: now}}
		t.counts[who] = c
		t.countOrder.push(who)
	}
	slow, _ = c.slows.add(now, limit, window)
	if judged {
		_, blocks = c.blocks.add(now, limit, window)
	}
	return slow || blocks, blocks
}

// block starts a block of who that ends at until, and reports whether it
// could: when the table holds max blocks, the block started longest ago is
// forgotten only if it has ended, and a few are looked at, in constant
// time, before a table full of running blocks refuses the new one.
func (t *failureTable) block(who string, now, until time.Time) bool {
	t.bmu.Lock()
	defer t.bmu.Unlock()
	if _, ok := t.blocks[who]; ok {
		t.blocks[who] = blockSpan{since: now, until: until}
		return true
	}
	for tries := 0; len(t.blocks) >= t.max && tries < blockLookahead; tries++ {
		oldest := t.blockOrder.pop()
		if !now.Before(t.blocks[oldest].until) {
			delete(t.blocks, oldest)
			break
		}
		// Still running (a block started again, or a longer block time):
		// it goes to the back, and the next is looked at.
		t.blockOrder.push(oldest)
	}
	if len(t.blocks) >= t.max {
		return false
	}
	t.blocks[who] = blockSpan{since: now, until: until}
	t.blockOrder.push(who)
	return true
}

// blockLookahead bounds how many blocks a new block looks at for one that
// has ended when the table is full.
const blockLookahead = 8

// size returns how many callers are counted, and how many blocks were not
// started for want of room.
func (t *failureTable) size() (int, uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.counts), t.untracked.Load()
}

// fifo is a bounded first-in, first-out queue of names, a ring: push and
// pop take constant time. Its user never pushes more than its capacity.
type fifo struct {
	names      []string
	head, size int
}

// newFIFO returns an empty queue of capacity n.
func newFIFO(n int) fifo { return fifo{names: make([]string, n)} }

// push adds name at the back.
func (q *fifo) push(name string) {
	q.names[(q.head+q.size)%len(q.names)] = name
	q.size++
}

// pop removes and returns the name at the front.
func (q *fifo) pop() string {
	name := q.names[q.head]
	q.names[q.head] = ""
	q.head = (q.head + 1) % len(q.names)
	q.size--
	return name
}

// remove takes every copy of name out of the queue, keeping the order of
// the others. It walks the whole queue once.
func (q *fifo) remove(name string) {
	kept := 0
	for i := range q.size {
		n := q.names[(q.head+i)%len(q.names)]
		if n == name {
			continue
		}
		q.names[(q.head+kept)%len(q.names)] = n
		kept++
	}
	for i := kept; i < q.size; i++ {
		q.names[(q.head+i)%len(q.names)] = ""
	}
	q.size = kept
}

// addressKey returns the key an address is counted under
// (access.AddressKey): an IPv6 address by its /64, as the access package
// counts key requests, so both count one caller the same way.
func addressKey(a netip.Addr) string { return access.AddressKey(a) }
