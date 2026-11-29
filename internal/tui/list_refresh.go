package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// start asks for the first page afresh. A page that was still on its way is
// ignored, because its generation is old.
func (l listScreen) start(c *ctx) (listScreen, tea.Cmd) {
	l, cmd := l.fetchFirst(c)
	if l.isLive() && c.refresh > 0 && !l.ticking {
		l.ticking = true
		cmd = tea.Batch(cmd, tick(c, l.id))
	}
	return l, cmd
}

// fetchFirst asks for the first page afresh without arming the timer: a list
// whose first page has not come, or failed, is asked again by the timer it
// already has.
func (l listScreen) fetchFirst(c *ctx) (listScreen, tea.Cmd) {
	l.gen++
	l.rows, l.next = nil, ""
	l.loaded, l.loading, l.refreshing = false, true, false
	l.cursor, l.top = 0, 0
	return l, l.fetch(c, l, "")
}

// pinned marks the next page as a refresh the list made by itself, which keeps
// the selection on the same row; a reload after a change the person made keeps
// the cursor's place instead, so a row just made is found where rows are added.
func (l listScreen) pinned() listScreen {
	l.pin = true
	return l
}

// followEventsFrom opens the tenant's event stream once the first rows are in.
func (l listScreen) followEventsFrom(c *ctx) (listScreen, tea.Cmd) {
	if l.watch == "" || l.following || c.refresh <= 0 {
		return l, nil
	}
	l.following = true
	return l, followEvents(c, l.id, l.watch, l.evCursor)
}

// tick is the command that sends a screen its timer message after the refresh
// interval. It goes through ctx.after so a test can count the timers it arms
// without waiting for one.
func tick(c *ctx, to int) tea.Cmd {
	if c.after != nil {
		return c.after(to)
	}
	return tea.Tick(c.refresh, func(time.Time) tea.Msg { return tickMsg{to: to} })
}

// reload fetches the first page again and puts it over the rows already shown,
// keeping the cursor, so a change made on another screen appears without the
// list jumping to its top.
func (l listScreen) reload(c *ctx) (listScreen, tea.Cmd) {
	if !l.loaded {
		return l.fetchFirst(c)
	}
	l.gen++
	l.loading, l.refreshing = true, true
	return l, l.fetch(c, l, "")
}

// update applies a message.
func (l listScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if l.onMsg != nil {
		if nl, cmd, ok := l.onMsg(c, l, msg); ok {
			return nl, cmd
		}
	}
	switch msg := msg.(type) {
	case pageMsg:
		return l.page(c, msg)
	case failMsg, canceledMsg:
		l.loading, l.refreshing = false, false
	case reloadMsg:
		return l.reload(c)
	case tickMsg:
		cmd := tick(c, l.id)
		if c.topID != l.id || l.loading || c.paused {
			return l, cmd
		}
		nl, fetch := l.pinned().reload(c)
		return nl, tea.Batch(cmd, fetch)
	case eventSeenMsg:
		// An event of the tenant: follow on from it, and fetch the rows again
		// when this list is the one in front and not paused or busy.
		l.evCursor = msg.cursor
		follow := followEvents(c, l.id, l.watch, l.evCursor)
		if c.topID != l.id || c.paused {
			return l, follow
		}
		var now bool
		var wait tea.Cmd
		l.gate, now, wait = l.gate.arrive(c, l.id, l.loading)
		if !now {
			return l, tea.Batch(follow, wait)
		}
		nl, fetch := l.pinned().reload(c)
		return nl, tea.Batch(fetch, follow)
	case flushMsg:
		var now bool
		var wait tea.Cmd
		l.gate, now, wait = l.gate.flush(c, l.id, c.topID == l.id && !c.paused, l.loading)
		if !now {
			return l, wait
		}
		return l.pinned().reload(c)
	case streamEndedMsg:
		l.following = false
		if c.refresh <= 0 {
			return l, nil
		}
		id := l.id
		if c.after != nil {
			// A test counts the waits it is given and never sleeps.
			return l, c.after(id)
		}
		return l, tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return followMsg{to: id} })
	case followMsg:
		return l.followEventsFrom(c)
	case tea.PasteMsg:
		if l.filtering {
			l.input, _ = l.input.update(msg)
			l.filter, l.cursor, l.top = l.input.value(), 0, 0
		}
	case tea.KeyPressMsg:
		return l.key(c, msg)
	}
	return l, nil
}

// page takes a page of rows, cleaning each cell: text from the server never
// reaches a view, nor the filter, with a control character in it.
func (l listScreen) page(c *ctx, p pageMsg) (screen, tea.Cmd) {
	if p.gen != l.gen {
		return l, nil
	}
	for _, r := range p.rows {
		for i := range r.cells {
			r.cells[i] = clean(r.cells[i])
			// A state has its dot before its word, the same on every list.
			if i < len(l.cols) && toned(l.cols[i].name) {
				r.cells[i] = withDot(r.cells[i])
			}
		}
	}
	// The row under the cursor and where it sits on screen, so a refresh that
	// adds or moves rows leaves the selection on the same row, in the same place.
	selKey, hadSel := "", false
	if r, ok := l.selected(); ok && l.refreshing && l.pin {
		selKey, hadSel = rowKey(r), true
	}
	l.pin = false
	offset := l.cursor - l.top
	switch {
	case p.whole:
		l.rows, l.next = p.rows, ""
	case l.refreshing && len(l.rows) > pageSize:
		// More than the first page is loaded: the first page is replaced and
		// the pages after it, and the token to the one after them, are kept.
		l.rows = append(append([]row{}, p.rows...), l.rows[pageSize:]...)
	case l.refreshing:
		l.rows, l.next = p.rows, p.next
	default:
		l.rows = append(append([]row{}, l.rows...), p.rows...)
		l.next = p.next
	}
	l.capped = p.capped
	l.loaded, l.loading, l.refreshing = true, false, false
	l.updated = c.now()
	if hadSel {
		for i, idx := range l.visible() {
			if rowKey(l.rows[idx]) == selKey {
				l.cursor = i
				l.top = max(i-offset, 0)
				break
			}
		}
	}
	l.cursor = max(min(l.cursor, len(l.visible())-1), 0)
	l.top = l.window(c)
	return l.followEventsFrom(c)
}

// rowKey identifies a row across refreshes: its first two cells, which name it
// on every list.
func rowKey(r row) string {
	return strings.Join(r.cells[:min(len(r.cells), 2)], "\x00")
}
