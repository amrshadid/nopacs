// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// wakes drives a running Sealer's loop: each wait the loop asks for is
// sent on asked, and the loop goes on only when the test fires.
type wakes struct {
	asked chan time.Duration
	fire  chan time.Time
}

// newWakes sets s's timer seam to w and returns w.
func newWakes(s *Sealer) *wakes {
	w := &wakes{asked: make(chan time.Duration), fire: make(chan time.Time)}
	s.seams.after = func(d time.Duration) <-chan time.Time {
		w.asked <- d
		return w.fire
	}
	return w
}

// next waits for the loop to ask for its next wait, which it does once any
// pass of the wake before has ended, and returns the wait.
func (w *wakes) next(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-w.asked:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("the sealer's loop did not wait on its wake timer")
		return 0
	}
}

// interval is a setting a test changes while the sealer runs.
type interval struct {
	mu sync.Mutex
	d  time.Duration
}

// get returns the interval now.
func (i *interval) get(context.Context) (time.Duration, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.d, nil
}

// set changes the interval.
func (i *interval) set(d time.Duration) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.d = d
}

// TestShorterSealIntervalTakesEffectWithinAWake guards a shortened
// audit.seal-interval on a running server: the loop wakes at most every
// settings.MinSealInterval and reads the interval again, so 10m changed to
// 1m seals at the next wake. A timer set for the old 10m would seal nothing
// for up to ten minutes while Verify judged a stall by the new minute.
func TestShorterSealIntervalTakesEffectWithinAWake(t *testing.T) {
	b := sqliteBackend(t)
	ctx := context.Background()
	c := &clock{t: t0}
	s := b.sealer(t, signerOf(t, keyFile(t, 1), 1), c, 0)
	iv := &interval{d: 10 * time.Minute}
	s.cfg.Interval = iv.get
	w := newWakes(s)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(ctx) }()
	if d := w.next(t); d != settings.MinSealInterval {
		t.Fatalf("first wait %v, want the wake of %v", d, settings.MinSealInterval)
	}
	write(t, b.master, 3, time.Second)
	iv.set(time.Minute)
	c.set(t0.Add(time.Minute))
	w.fire <- c.now()
	w.next(t)
	if n, _ := b.master.CountUnsealedAudit(ctx); n != 0 {
		t.Errorf("%d entries unsealed a minute after the interval was shortened to a minute, want 0", n)
	}
}

// TestLongerSealIntervalWaitsItsLength guards the other way: 1m changed to
// 10m wakes every minute but runs no pass until ten minutes have passed
// since the last.
func TestLongerSealIntervalWaitsItsLength(t *testing.T) {
	b := sqliteBackend(t)
	ctx := context.Background()
	c := &clock{t: t0}
	s := b.sealer(t, signerOf(t, keyFile(t, 1), 1), c, 0)
	iv := &interval{d: time.Minute}
	s.cfg.Interval = iv.get
	w := newWakes(s)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(ctx) }()
	w.next(t)
	write(t, b.master, 3, time.Second)
	iv.set(10 * time.Minute)
	for m := 1; m < 10; m++ {
		c.set(t0.Add(time.Duration(m) * time.Minute))
		w.fire <- c.now()
		d := w.next(t)
		if n, _ := b.master.CountUnsealedAudit(ctx); n != 3 {
			t.Fatalf("%d entries unsealed %d minutes after the last pass with a 10m interval, want 3", n, m)
		}
		if want := min(settings.MinSealInterval, time.Duration(10-m)*time.Minute); d != want {
			t.Errorf("wait at minute %d is %v, want %v", m, d, want)
		}
	}
	c.set(t0.Add(10 * time.Minute))
	w.fire <- c.now()
	w.next(t)
	if n, _ := b.master.CountUnsealedAudit(ctx); n != 0 {
		t.Errorf("%d entries unsealed ten minutes after the last pass, want 0", n)
	}
}
