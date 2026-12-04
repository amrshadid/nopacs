// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// waitClock is the fake clock with every wait it is asked for recorded; a
// wait of longWait or more never ends, so only a poke or a due time the
// pipeline knows of can wake a worker that has backed off that far.
type waitClock struct {
	*fakeClock
	mu    sync.Mutex
	waits []time.Duration
}

// longWait is the wait from which waitClock's waits never end.
const longWait = 30 * time.Second

func (c *waitClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.waits = append(c.waits, d)
	c.mu.Unlock()
	if d >= longWait {
		return nil
	}
	return c.fakeClock.After(d)
}

// pollWaits returns the waits asked for that are the poll interval doubled
// some number of times: the workers' idle waits, told from the batcher's
// and the heartbeats' by their lengths.
func (c *waitClock) pollWaits(poll time.Duration) []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Duration
	for _, d := range c.waits {
		for w := poll; w <= 64*poll; w *= 2 {
			if d == w {
				out = append(out, d)
			}
		}
	}
	return out
}

// TestIdleWorkerBacksOffAndWakesOnALandedFile guards the files a quiet
// tenant holds open: a worker that finds no work waits twice as long at
// each look (so the tenant's database is left alone long enough for its
// idle connections to close), and a file that lands while it waits, longer
// than any test would, still wakes it and is archived, the reception's later
// steps looked for when they are due.
func TestIdleWorkerBacksOffAndWakesOnALandedFile(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, workers: 1})
	if err := e.p.area.Close(); err != nil {
		t.Fatal(err)
	}
	clock := &waitClock{fakeClock: e.clock}
	e.cfg.Clock = clock
	// Lengths no idle wait has, so pollWaits does not count them.
	e.cfg.RetryInterval, e.cfg.BatchInterval = 7*time.Second, 3*time.Second
	e.manual = false
	e.start()

	poll := e.cfg.PollInterval
	want := []time.Duration{poll, 2 * poll, 4 * poll, 8 * poll, 16 * poll}
	deadline := time.Now().Add(10 * time.Second)
	for len(clock.pollWaits(poll)) < len(want) {
		if time.Now().After(deadline) {
			t.Fatalf("idle waits %v, want them to begin %v", clock.pollWaits(poll), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := clock.pollWaits(poll)[:len(want)]; !slices.Equal(got, want) {
		t.Fatalf("idle waits %v, want %v: an idle worker's wait doubles at each look", got, want)
	}

	// The worker now waits for ever but for a poke: the landed file must
	// wake it, and every later step must be looked for when it is due.
	e.send(studyFiles[0])
	rs := e.settle(1)
	if !done(rs[0]) {
		t.Fatalf("reception %s, want done", rs[0].State)
	}
}
