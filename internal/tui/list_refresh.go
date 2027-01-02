// SPDX-License-Identifier: Apache-2.0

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
	l.loadErr = nil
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
	return l, followEvents(c, l.id, l.watch, l.evCursor, l.watchTypes...)
}

// tick is the command that sends a screen its timer message after the refresh
// interval. It goes through ctx.after so a test can count the timers it arms
// without waiting for one.
func tick(c *ctx, to int) tea.Cmd { return tickAfter(c, to, c.refresh) }

// tickAfter is tick after d.
func tickAfter(c *ctx, to int, d time.Duration) tea.Cmd {
	if c.after != nil {
		return c.after(to)
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{to: to} })
}

// filteredRefresh is how often a list whose event stream brings only some
// event types reads its rows again while the stream is open.
const filteredRefresh = 30 * time.Second

// slowRefresh is that interval, never shorter than the program's own.
func slowRefresh(c *ctx) time.Duration { return max(c.refresh, filteredRefresh) }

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
	case failMsg:
		l.loading, l.refreshing = false, false
		if !l.loaded {
			l.loadErr = msg.err
		}
	case canceledMsg:
		l.loading, l.refreshing = false, false
	case reloadMsg:
		l.seek = msg.seek
		return l.reload(c)
	case actionDoneMsg:
		// A change made from a key of this list itself, with no form: the
		// rows are read again and the change is said at the bottom.
		l.seek = msg.seek
		nl, cmd := l.reload(c)
		return nl, tea.Batch(cmd, say(msg.note))
	case tickMsg:
		every := c.refresh
		if l.watch != "" && l.following {
			if len(l.watchTypes) == 0 {
				// The event stream is open and brings every change of the
				// tenant: the timer stops, and comes back if the stream ends.
				l.ticking = false
				return l, nil
			}
			// A stream of some event types only misses what the others
			// change (counts, a next attempt, a row someone added), so a
			// slower timer keeps them from going stale.
			every = slowRefresh(c)
		}
		cmd := tickAfter(c, l.id, every)
		if c.topID != l.id || l.loading || c.paused {
			return l, cmd
		}
		nl, fetch := l.pinned().reload(c)
		return nl, tea.Batch(cmd, fetch)
	case eventSeenMsg:
		// An event of the tenant: follow on from it, and fetch the rows again
		// when this list is the one in front and not paused or busy.
		l.evCursor = msg.cursor
		if c.paused {
			// Paused, the list asks nothing of the server, the stream
			// included: it follows on from this event's cursor when it
			// reads again, its timer brought back for that (a timer reads
			// nothing while paused).
			l.following = false
			if l.live && !l.ticking {
				l.ticking = true
				return l, tick(c, l.id)
			}
			return l, nil
		}
		follow := followEvents(c, l.id, l.watch, l.evCursor, l.watchTypes...)
		if c.topID != l.id {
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
		var fallback tea.Cmd
		if l.live && !l.ticking {
			// The timer is the fallback while the stream is down.
			l.ticking = true
			fallback = tick(c, id)
		}
		if c.after != nil {
			// A test counts the waits it is given and never sleeps.
			return l, tea.Batch(fallback, c.after(id))
		}
		return l, tea.Batch(fallback, tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return followMsg{to: id} }))
	case followMsg:
		return l.followEventsFrom(c)
	case filterMsg:
		// The bar's text, as it is typed over the list.
		if msg.text != l.filter {
			l.filter, l.cursor, l.top = msg.text, 0, 0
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
	if len(p.cols) > 0 {
		l.cols = p.cols
	}
	l.remark = p.remark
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
		// the rows after it, and the token to the page after them, are kept.
		l.rows = mergeFirstPage(p.rows, l.rows)
	case l.refreshing:
		l.rows, l.next = p.rows, p.next
	default:
		l.rows = append(append([]row{}, l.rows...), p.rows...)
		l.next = p.next
	}
	l.capped = p.capped
	l.loaded, l.loading, l.refreshing = true, false, false
	l.loadErr = nil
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
	c.rememberRows(l.id, l.rows)
	found := false
	openRow := l.seekOpen
	l.seekOpen = false
	if l.seek != "" {
		l, found = l.seekRow()
	}
	l.cursor = max(min(l.cursor, len(l.visible())-1), 0)
	l.top = l.window(c)
	next, cmd := l.followEventsFrom(c)
	if r, ok := l.selected(); found && openRow && ok && l.open != nil {
		// A jump to one thing by its name: the row is opened as enter on it
		// would, once the list has found it.
		return next, tea.Batch(cmd, l.open(c, l, r))
	}
	return next, cmd
}

// seekRow puts the cursor on the first row a cell of which is the name sought,
// or whose thing has it as its id (an audit entry, which no cell shows), and
// forgets the name either way: a row made on another screen is selected once,
// when the list comes back to it. It says whether the row was found.
func (l listScreen) seekRow() (listScreen, bool) {
	want := clean(l.seek)
	l.seek = ""
	for i, idx := range l.visible() {
		for _, cell := range l.rows[idx].cells {
			if cell == want {
				l.cursor = i
				return l, true
			}
		}
		if id, ok := l.rows[idx].ref.(interface{ GetId() string }); ok && clean(id.GetId()) == want {
			l.cursor = i
			return l, true
		}
	}
	return l, false
}

// mergeFirstPage puts a fresh first page over the rows loaded: the loaded rows
// go on from the one after the fresh page's last row, so a row that came in
// above pushes none out of sight and a row that went away leaves no row twice.
// When the page's last row is not among those loaded, they go on from the
// second page as they were.
func mergeFirstPage(page, old []row) []row {
	from := min(pageSize, len(old))
	if len(page) > 0 {
		last := rowKey(page[len(page)-1])
		for i, r := range old {
			if rowKey(r) == last {
				from = i + 1
				break
			}
		}
	}
	return append(append(make([]row, 0, len(page)+len(old)-from), page...), old[from:]...)
}

// rowKey identifies a row across refreshes: its first two cells, which name it
// on every list.
func rowKey(r row) string {
	return strings.Join(r.cells[:min(len(r.cells), 2)], "\x00")
}
