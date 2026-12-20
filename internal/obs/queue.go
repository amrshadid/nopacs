// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Bounds of one destination's queue. A server that logs faster than a disk or
// a network takes the lines loses the newest ones, and counts them, instead
// of growing without limit or slowing the request that logged.
const (
	// QueueLines is the most lines a queue holds.
	QueueLines = 8192
	// QueueBytes is the most bytes a queue holds.
	QueueBytes = 8 << 20
	// FlushTimeout is how long Close waits for the queues to empty.
	FlushTimeout = 2 * time.Second
)

// DroppedMessage is the line that announces dropped lines; its dropped
// field is the number dropped since the last announcement, its destination
// field the destination that lost them.
const DroppedMessage = "log: lines were dropped"

// OwnEvent is a line the log writes of itself rather than through a log
// call, so no scan of the source finds it: it is listed here, with its
// keys, for the published schema to hold it too.
type OwnEvent struct {
	// Message is the line's constant message.
	Message string
	// Level is DEBUG, INFO, WARN or ERROR, or varies when the line takes
	// the level of what it reports.
	Level string
	// Keys are the fields the line carries, each in the registry of log
	// fields.
	Keys []string
}

// OwnEvents returns the lines the log writes of itself.
func OwnEvents() []OwnEvent {
	return []OwnEvent{
		{Message: DroppedMessage, Level: "WARN", Keys: []string{"destination", "dropped"}},
		{Message: LibraryMessage, Level: "varies", Keys: []string{LibraryTextKey}},
	}
}

// item is one log line on its way to a destination.
type item struct {
	level slog.Level
	time  time.Time
	line  []byte
}

// sink writes the lines of one destination. Its write may block or fail; a
// queue keeps that away from the caller that logged.
type sink interface {
	// write stores one line; an error means the line is lost.
	write(it item) error
	// close releases what the sink holds, after the last write.
	close() error
}

// queue takes lines from callers without ever blocking them and hands them
// one at a time to a sink on its own goroutine.
type queue struct {
	name string
	sink sink
	// notice builds the line that announces n dropped lines, in the
	// destination's own format.
	notice func(n uint64) item

	ch       chan item
	maxBytes int64
	bytes    atomic.Int64
	dropped  atomic.Uint64
	reported atomic.Uint64
	abandon  atomic.Bool

	mu     sync.RWMutex // guards closed against a put racing close(ch)
	closed bool
	done   chan struct{}
}

// newQueue starts a queue in front of s, holding at most lines lines and
// maxBytes bytes.
func newQueue(name string, s sink, lines int, maxBytes int64, notice func(n uint64) item) *queue {
	q := &queue{name: name, sink: s, notice: notice, ch: make(chan item, lines), maxBytes: maxBytes, done: make(chan struct{})}
	go q.run()
	return q
}

// put offers a line. It never blocks: a line that does not fit is counted as
// dropped.
func (q *queue) put(it item) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.closed {
		q.dropped.Add(1)
		return
	}
	size := int64(len(it.line))
	if q.bytes.Add(size) > q.maxBytes {
		q.bytes.Add(-size)
		q.dropped.Add(1)
		return
	}
	select {
	case q.ch <- it:
	default:
		q.bytes.Add(-size)
		q.dropped.Add(1)
	}
}

// run writes the queued lines in order until the queue is closed and empty.
// Before a line, it writes the announcement of any lines dropped since the
// last one, so a reader of the destination sees the gap where it is.
func (q *queue) run() {
	defer close(q.done)
	for it := range q.ch {
		q.bytes.Add(-int64(len(it.line)))
		if q.abandon.Load() {
			q.dropped.Add(1)
			continue
		}
		if n := q.dropped.Load() - q.reported.Load(); n > 0 {
			if err := q.sink.write(q.notice(n)); err != nil {
				// The destination still does not take lines; this one is lost
				// too, and the announcement waits for one that gets through.
				q.dropped.Add(1)
				continue
			}
			q.reported.Add(n)
		}
		if err := q.sink.write(it); err != nil {
			q.dropped.Add(1)
		}
	}
}

// Dropped returns how many lines have been dropped so far.
func (q *queue) Dropped() uint64 { return q.dropped.Load() }

// close stops taking lines and waits up to timeout for the queued ones to be
// written, then closes the sink. It returns how many lines were not written:
// those still queued when the time ran out and those dropped since the last
// announcement. After a timeout the sink is left open, because its writer is
// stuck in a write that may never return.
func (q *queue) close(timeout time.Duration) (unwritten uint64, err error) {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.ch)
	}
	q.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-q.done:
		unwritten = q.dropped.Load() - q.reported.Load()
		return unwritten, q.sink.close()
	case <-t.C:
		q.abandon.Store(true)
		// The line the sink is stuck on counts too: it has not been written.
		unwritten = uint64(len(q.ch)) + 1 + q.dropped.Load() - q.reported.Load()
		return unwritten, nil
	}
}
