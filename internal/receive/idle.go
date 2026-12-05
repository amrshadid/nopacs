// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"sync"
	"time"
)

// DefaultMaxPollInterval bounds the wait of a worker that keeps finding no
// work: longer than a tenant database's idle connection time (a minute), so
// a tenant nothing is sent to stops touching its database between looks and
// its connections, each holding the database file and its write-ahead log
// open, are closed. A server with hundreds of quiet tenants then holds a few
// files for each, not ten.
const DefaultMaxPollInterval = 90 * time.Second

// dueTimes keeps the earliest due time of a unit this pipeline queued for
// later (a quiet period's end, a retry after a failed attempt): an idle
// worker waits no longer than until then, so backing off never makes a unit
// the pipeline knows of late. A unit queued by another process, or before
// this one started, is found at the worker's next look, at most
// MaxPollInterval after it is due.
type dueTimes struct {
	mu   sync.Mutex
	next time.Time
}

// note records that a unit is due at t.
func (d *dueTimes) note(t time.Time) {
	if t.IsZero() {
		return
	}
	d.mu.Lock()
	if d.next.IsZero() || t.Before(d.next) {
		d.next = t
	}
	d.mu.Unlock()
}

// reached forgets the due time once now has reached it: the claims a
// worker makes next ask for every unit due by now.
func (d *dueTimes) reached(now time.Time) {
	d.mu.Lock()
	if !d.next.IsZero() && !d.next.After(now) {
		d.next = time.Time{}
	}
	d.mu.Unlock()
}

// until returns how long from now the earliest due time is, and whether
// there is one.
func (d *dueTimes) until(now time.Time) (time.Duration, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.next.IsZero() {
		return 0, false
	}
	return d.next.Sub(now), true
}

// idleWait returns how long a worker that found no work waits before it
// looks again: wait, but no later than the earliest due time the pipeline
// knows of, and at least a millisecond, so a unit due already is not looked
// for in a tight loop while another worker claims it.
func (p *Pipeline) idleWait(wait time.Duration) time.Duration {
	if d, ok := p.due.until(p.now()); ok && d < wait {
		return max(d, time.Millisecond)
	}
	return wait
}
