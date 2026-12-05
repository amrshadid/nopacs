// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// maxJobPoll bounds the wait of a tenant's job loop that finds no job to
// work (idleLoop): longer than a tenant database's idle connection time (a
// minute), so a tenant with no job stops touching its database between
// looks and its store can close whole. A job a request made or resumed rings
// the tenant's bell (tenantWork.WakeJobs) and starts at once; only a job
// made by another process waits for the loop's next look.
const maxJobPoll = 90 * time.Second

// bell wakes every loop that waits on it at once: the loops of one tenant's
// jobs share one, rung when a job is made or resumed. Its zero value is
// ready.
type bell struct {
	mu sync.Mutex
	ch chan struct{}
}

// wait returns the channel the next ring closes. A loop takes it before its
// pass, so a ring during the pass is not missed.
func (b *bell) wait() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

// ring wakes every loop waiting.
func (b *bell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

// idleLoop runs a tenant's job loop: pass at once, then again after a wait
// that starts at first and doubles after each pass that found no job to
// work, up to maxJobPoll, and is set back to first by a pass that found one
// or by a ring of wake; a pass that failed waits first too. The first wait
// that finds nothing is drawn at random between half of first and first, so
// the loops of a tenant, started together, do not read its database at the
// same moments: reads at once open a connection each, and a database left
// with several open holds two files for each. failed is told of a pass's
// error.
type idleLoop struct {
	first time.Duration
	max   time.Duration
	wake  *bell
	// after is the loop's timer, time.After unless a test sets it.
	after func(d time.Duration) <-chan time.Time
}

// run runs pass until ctx ends. pass reports whether it found a job to
// work.
func (l idleLoop) run(ctx context.Context, pass func(ctx context.Context) (bool, error), failed func(err error)) {
	after := l.after
	if after == nil {
		after = time.After
	}
	maxWait := max(l.max, l.first)
	wake := l.wake
	if wake == nil {
		wake = &bell{}
	}
	var wait time.Duration
	for {
		rung := wake.wait()
		busy, err := pass(ctx)
		if err != nil && ctx.Err() == nil {
			failed(err)
		}
		switch {
		case busy || err != nil:
			wait = l.first
		case wait == 0:
			wait = spread(l.first)
		default:
			wait = min(2*wait, maxWait)
		}
		select {
		case <-ctx.Done():
			return
		case <-rung:
			wait = 0
		case <-after(wait):
		}
	}
}

// spread returns a wait drawn at random between half of d and d.
func spread(d time.Duration) time.Duration {
	half := max(d/2, time.Millisecond)
	return half + time.Duration(rand.Int64N(int64(half))) //nolint:gosec // G404: the spread of a timer, not a secret.
}
