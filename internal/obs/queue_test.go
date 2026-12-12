// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recordSink is a sink whose writes a test steers: it can fail, block until
// released, and it records every line it took.
type recordSink struct {
	mu      sync.Mutex
	lines   []string
	fail    atomic.Bool
	block   chan struct{} // when not nil, write waits for it to close
	started chan struct{} // closed on the first write, when not nil
	once    sync.Once
}

func (s *recordSink) write(it item) error {
	if s.started != nil {
		s.once.Do(func() { close(s.started) })
	}
	if s.block != nil {
		<-s.block
	}
	if s.fail.Load() {
		return errors.New("disk full")
	}
	s.mu.Lock()
	s.lines = append(s.lines, string(it.line))
	s.mu.Unlock()
	return nil
}

func (s *recordSink) close() error { return nil }

func (s *recordSink) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

// testNotice builds the dropped-lines announcement for a queue test.
func testNotice(n uint64) item {
	return droppedNotice(LogOptions{Format: JSON}, "test", n)
}

// TestBlockedDestinationNeverBlocksTheCaller guards the rule that logging
// never slows the server: a sink whose write never returns fills the queue,
// and every further line is counted as dropped while the caller returns at
// once.
func TestBlockedDestinationNeverBlocksTheCaller(t *testing.T) {
	s := &recordSink{block: make(chan struct{}), started: make(chan struct{})}
	q := newQueue("test", s, 4, QueueBytes, testNotice)
	defer func() { close(s.block); _, _ = q.close(time.Second) }()

	q.put(lineOf(0, 20))
	<-s.started // the worker holds line 0 inside its stuck write
	start := time.Now()
	const sent = 1000
	for i := 1; i <= sent; i++ {
		q.put(lineOf(i, 20))
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("%d calls took %v with the destination stuck; they must not wait", sent, d)
	}
	// Four fit the queue; the rest are dropped.
	if got := q.Dropped(); got != sent-4 {
		t.Errorf("dropped = %d, want %d", got, sent-4)
	}
}

// TestQueueBoundsBytes guards the byte bound: a few large lines fill the
// queue though it has room for many lines.
func TestQueueBoundsBytes(t *testing.T) {
	s := &recordSink{block: make(chan struct{}), started: make(chan struct{})}
	q := newQueue("test", s, 100, 100, testNotice)
	defer func() { close(s.block); _, _ = q.close(time.Second) }()
	q.put(lineOf(0, 20))
	<-s.started
	for i := 1; i <= 20; i++ {
		q.put(lineOf(i, 30)) // three fit in 100 bytes
	}
	if got := q.Dropped(); got != 17 {
		t.Errorf("dropped = %d, want 17", got)
	}
}

// TestDroppedLinesAreAnnounced guards the notice: after a destination fails
// and recovers, the first line that gets through is preceded by one line that
// says how many were dropped, and the count is not repeated.
func TestDroppedLinesAreAnnounced(t *testing.T) {
	s := &recordSink{}
	s.fail.Store(true)
	q := newQueue("test", s, 16, QueueBytes, testNotice)
	for i := range 3 {
		q.put(lineOf(i, 20))
	}
	// Wait for the three failing writes to count.
	deadline := time.Now().Add(5 * time.Second)
	for q.Dropped() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if q.Dropped() != 3 {
		t.Fatalf("dropped = %d, want 3 write errors counted", q.Dropped())
	}
	s.fail.Store(false)
	q.put(lineOf(10, 20))
	q.put(lineOf(11, 20))
	if unwritten, err := q.close(time.Second); err != nil || unwritten != 0 {
		t.Fatalf("close = %d, %v", unwritten, err)
	}
	got := s.got()
	if len(got) != 3 {
		t.Fatalf("lines = %q, want the notice and two lines", got)
	}
	if !strings.Contains(got[0], DroppedMessage) || !strings.Contains(got[0], `"dropped":3`) || !strings.Contains(got[0], `"destination":"test"`) {
		t.Errorf("first line = %q, want the notice with count 3", got[0])
	}
	if !strings.HasPrefix(got[1], "line 0010") || !strings.HasPrefix(got[2], "line 0011") {
		t.Errorf("lines after the notice = %q", got[1:])
	}
}

// TestCloseFlushesWithinTheBound guards the stop: queued lines are written,
// and a destination that never answers delays the stop by the bound at most,
// with the lines it could not write reported.
func TestCloseFlushesWithinTheBound(t *testing.T) {
	ok := &recordSink{}
	q := newQueue("ok", ok, 16, QueueBytes, testNotice)
	for i := range 5 {
		q.put(lineOf(i, 20))
	}
	if unwritten, err := q.close(time.Second); err != nil || unwritten != 0 {
		t.Fatalf("close = %d, %v", unwritten, err)
	}
	if n := len(ok.got()); n != 5 {
		t.Errorf("%d lines written at the stop, want 5", n)
	}

	stuck := &recordSink{block: make(chan struct{}), started: make(chan struct{})}
	q = newQueue("stuck", stuck, 16, QueueBytes, testNotice)
	defer close(stuck.block)
	q.put(lineOf(0, 20))
	<-stuck.started
	for i := 1; i <= 5; i++ {
		q.put(lineOf(i, 20))
	}
	start := time.Now()
	unwritten, _ := q.close(100 * time.Millisecond)
	if d := time.Since(start); d > time.Second {
		t.Errorf("close took %v with a stuck destination, want about 100ms", d)
	}
	if unwritten != 6 {
		t.Errorf("unwritten = %d, want the 5 lines still queued and the one the sink is stuck on", unwritten)
	}
}

// TestPutAfterCloseIsCounted guards a late line: a caller that logs after the
// stop does not panic and the line is counted.
func TestPutAfterCloseIsCounted(t *testing.T) {
	q := newQueue("test", &recordSink{}, 4, QueueBytes, testNotice)
	_, _ = q.close(time.Second)
	q.put(lineOf(1, 20))
	if q.Dropped() != 1 {
		t.Errorf("dropped = %d, want 1", q.Dropped())
	}
}

// TestQueuedHandlerKeepsAttributesAndGuard guards the destination's handler:
// attributes added with With and groups come out in the queued line, and the
// authorization value is hidden there as everywhere.
func TestQueuedHandlerKeepsAttributesAndGuard(t *testing.T) {
	s := &recordSink{}
	q := newQueue("test", s, 16, QueueBytes, testNotice)
	log := slog.New(newQueuedHandler(LogOptions{Format: JSON}, q)).With("component", "x").WithGroup("g")
	log.Info("server: up", "authorization", plantedBearer, "n", 1)
	_, _ = q.close(time.Second)
	got := s.got()
	if len(got) != 1 {
		t.Fatalf("lines = %q", got)
	}
	for _, want := range []string{`"msg":"server: up"`, `"component":"x"`, `"g":{`, `"authorization":"[hidden]"`, `"n":1`} {
		if !strings.Contains(got[0], want) {
			t.Errorf("line %q lacks %s", got[0], want)
		}
	}
	if strings.Contains(got[0], "HEADERKEY") {
		t.Errorf("the planted header leaked into the queued line: %q", got[0])
	}
}
