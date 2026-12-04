// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// eventGap is the least time between two reads that a tenant's events cause. A
// busy tenant commits many events a second; one read each would hammer the
// server for rows that change faster than a person reads them.
const eventGap = time.Second

// flushMsg is the timer of an event-driven read held back: the screen reads
// again once, for every event that came while it could not.
type flushMsg struct{ to int }

// eventGate decides when an event of the tenant may make a screen read again.
// An event that comes while a read is in flight, or less than eventGap after
// the last event-driven read, is not dropped: it is remembered and one read
// follows it when the wait is over.
type eventGate struct {
	// last is when an event last started a read.
	last time.Time
	// stale says an event came that no read has covered.
	stale bool
	// waiting says a flush timer is armed.
	waiting bool
}

// flushAfter is the command that sends the screen its flush message after d.
// It goes through ctx.after when a test has set it, so no test waits.
func flushAfter(c *ctx, to int, d time.Duration) tea.Cmd {
	if c.after != nil {
		return c.after(to)
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return flushMsg{to: to} })
}

// arrive handles an event for a screen that could read: it says whether to read
// now, and otherwise returns the timer that will. busy says a read is in
// flight.
func (g eventGate) arrive(c *ctx, to int, busy bool) (eventGate, bool, tea.Cmd) {
	now := c.now()
	wait := eventGap - now.Sub(g.last)
	if !busy && wait <= 0 {
		g.last, g.stale = now, false
		return g, true, nil
	}
	g.stale = true
	if g.waiting {
		return g, false, nil
	}
	g.waiting = true
	return g, false, flushAfter(c, to, max(wait, eventGap/4))
}

// flush handles the timer: it says whether to read now. ready says the screen
// is in front and not paused; a screen that is not leaves the event
// remembered, and what it shows is made good by its own timer or when it is
// resumed. busy says a read is still in flight, which waits once more.
func (g eventGate) flush(c *ctx, to int, ready, busy bool) (eventGate, bool, tea.Cmd) {
	g.waiting = false
	if !g.stale || !ready {
		return g, false, nil
	}
	if busy || c.now().Sub(g.last) < eventGap {
		g.waiting = true
		return g, false, flushAfter(c, to, eventGap/4)
	}
	g.last, g.stale = c.now(), false
	return g, true, nil
}
