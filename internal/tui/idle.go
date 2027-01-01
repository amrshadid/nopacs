// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// The times by which a program nobody touches asks the server for less.
const (
	// idleSlow is how long the program goes with no key before its live
	// screens read once every slowEvery instead of every few seconds, and
	// idlePause how long before they stop reading (idleCheck).
	idleSlow  = 5 * time.Minute
	slowEvery = time.Minute
	// feedBurst is how long after a screen's turn the events of a feed it
	// shows one by one still come through: each event is a stream of its
	// own, so with one event a turn a slow screen would fall behind.
	feedBurst = 5 * time.Second
)

// slow reports whether nobody has pressed a key for idleSlow, so a screen that
// refreshes itself does it once every slowEvery. A paused program is not slow:
// it reads nothing.
func (c *ctx) slow() bool {
	return c.refresh > 0 && !c.paused && c.now().Sub(c.lastInput) >= idleSlow
}

// holds reports whether the screen with this id must not read by itself now:
// the program is paused, or it is slow and the screen had its turn less than
// slowEvery ago. An answer of false while the program is slow is that turn, so
// it is asked last, when the screen would read. The screens' timers go on
// at their own pace and only ask here, so the first key finds them running.
func (c *ctx) holds(id int) bool { return c.holdsFeed(id, 0) }

// holdsFeed is holds for a screen that shows a feed event by event, which
// takes what comes within burst of the start of its turn.
func (c *ctx) holdsFeed(id int, burst time.Duration) bool {
	if c.paused {
		return true
	}
	if !c.slow() {
		return false
	}
	now := c.now()
	if last, ok := c.turns[id]; ok && now.Sub(last) < slowEvery {
		return now.Sub(last) >= burst
	}
	if c.turns == nil {
		c.turns = map[int]time.Time{}
	}
	c.turns[id] = now
	return false
}

// woken notes a key or a paste, and brings the live screens back to their
// pace; what the screen on top shows is stale then, and it is read after the
// key has done its work (freshen). It reports whether the program had paused
// itself, which the status line then says, as on ctrl+p; that it was only
// slow is not worth a line.
func (c *ctx) woken() (resumed bool) {
	c.stale, resumed = c.slow() || c.idlePaused, c.idlePaused
	c.lastInput, c.turns = c.now(), nil
	if resumed {
		c.paused, c.idlePaused = false, false
	}
	return resumed
}

// freshen reads the screen on top at once, when it is live and a key has just
// ended a slow or paused time. It comes after the key, never before: a read on
// its way changes what a key does, esc stopping it instead of going back. A
// screen already waiting for a read is left alone, and so is one whose read
// the key just stopped.
func (m model) freshen() (model, tea.Cmd) {
	c, top := m.c, m.top()
	if !c.stale {
		return m, nil
	}
	c.stale = false
	lv, ok := top.(liver)
	if !ok || !lv.isLive() || c.paused {
		return m, nil
	}
	for _, p := range c.pending {
		if p.owner == top.sid() && !p.background {
			return m, nil
		}
	}
	return m.deliver(top.sid(), reloadMsg{})
}
