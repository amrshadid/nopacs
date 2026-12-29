// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/version"
)

// The size a screen is drawn at before the terminal has said its own, and the
// least size at which the screens can be drawn at all.
const (
	defaultWidth  = 80
	defaultHeight = 24
	minWidth      = 40
	minHeight     = 10
)

// chrome is the number of lines the root draws around a screen's body: the
// header, the screen's title, the status line and the key hints. A screen that
// has a command to show gets one line more, for the hint, taken from its body.
const chrome = 4

// keyHelp is one key of a screen and what it does, for the hint line and the
// help screen.
type keyHelp struct{ key, what string }

// screen is one screen of the program: a value, with an update function from
// the screen and a message to the new screen and a command, and a view function
// from the screen to the lines of its body. It never calls the API itself.
type screen interface {
	// sid is the screen's id, which its calls carry so that their answers go
	// to it and to nothing else.
	sid() int
	// title is the line under the header: what the screen is, and its count.
	title(c *ctx) string
	// update applies a message.
	update(c *ctx, msg tea.Msg) (screen, tea.Cmd)
	// view draws the body: at most c.bodyHeight() lines, each at most c.w
	// cells wide.
	view(c *ctx) []string
	// keys lists the screen's own keys for the hint line and for help.
	keys() []keyHelp
	// editing says that a text field has the keyboard, so letters are text and
	// not commands.
	editing() bool
	// helpTopic is the help page of the screen's feature; empty means the
	// screen explains the feature of the screen it was opened from.
	helpTopic() topic
}

// liver is a screen that refreshes itself, from the server's event stream or on
// a timer, while it is open: the header says it is live and when it last
// changed, and ctrl+p pauses it.
type liver interface {
	// isLive says whether this screen refreshes itself now.
	isLive() bool
	// refreshedAt is when the screen last took fresh data; zero before the
	// first answer.
	refreshedAt() time.Time
}

// cursorer is a screen that wants the terminal's cursor shown at a position in
// its body, which a screen with a text field does.
type cursorer interface {
	cursorAt(c *ctx) (x, y int, ok bool)
}

// guard is a screen that asks before it may be left, and so handles the quit
// keys itself: the one that shows a new key.
type guard interface {
	guarded() bool
}

// base is what every screen holds: its id.
type base struct{ id int }

// sid returns the id.
func (b base) sid() int { return b.id }

// push is the command that opens a screen and runs its first command.
func push(s screen, cmd tea.Cmd) tea.Cmd {
	return func() tea.Msg { return pushMsg{s: s, cmd: cmd} }
}

// back is the command that leaves the current screen.
func back(reload bool, note string) tea.Cmd {
	return func() tea.Msg { return backMsg{reload: reload, note: note} }
}

// backThen leaves n screens, tells the one it returns to that what it shows
// may have changed, and opens the screen then makes.
func backThen(n int, note string, then tea.Cmd) tea.Cmd {
	return func() tea.Msg { return backMsg{n: n, reload: true, note: note, then: then} }
}

// say is the command that shows a sentence on the bottom line.
func say(note string) tea.Cmd { return func() tea.Msg { return noteMsg{note: note} } }

// model is the root: the stack of screens, who is connected, and the line at
// the bottom. It is the one value Bubble Tea holds.
type model struct {
	c         *ctx
	stack     []screen
	who       *v1.Principal
	whoFailed bool
	err       error
	note      string
	// bar is the line "/" opens at the bottom, while it is open.
	bar barState
	// start is what the first screen asks for when no server is known: the
	// contexts screen reads the file; nothing reaches a server.
	start tea.Cmd
}

// top is the screen being shown.
func (m model) top() screen { return m.stack[len(m.stack)-1] }

// Init opens the menu and asks who is connected.
func (m model) Init() tea.Cmd {
	if m.c.client == nil {
		// No server is known yet: the first screen connects to one.
		return m.start
	}
	return m.c.call(rootID, func(ctx context.Context) tea.Msg {
		return whoami(ctx, m.c.client)
	})
}

// setTop records which screen is on top, so a screen's timer knows whether to
// fetch.
func (m model) setTop() model {
	m.c.topID = m.top().sid()
	m.syncChrome()
	return m
}

// deliver gives a message to the screen with an id, wherever it is in the
// stack, and returns what the screen asked for.
func (m model) deliver(to int, msg tea.Msg) (model, tea.Cmd) {
	for i, s := range m.stack {
		if s.sid() == to {
			var cmd tea.Cmd
			m.stack[i], cmd = s.update(m.c, msg)
			return m, cmd
		}
	}
	return m, nil
}

// Update is the root's update function: navigation, calls finishing and the
// keys every screen shares, then the rest to the top screen.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg:
	default:
		// A screen that reads on a timer, or after each event of the
		// tenant, goes on doing so with nobody there; any message may be
		// the one past idlePause.
		m = m.idleCheck()
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.c.w, m.c.h = msg.Width, msg.Height
		// The command's lines and the purpose's depend on the size.
		m.syncChrome()
		return m, nil
	case tea.KeyPressMsg:
		m, woke, wake := m.woken()
		if woke && msg.String() == "ctrl+p" {
			// The key that resumes a paused screen resumes this one too,
			// and must not pause it again.
			m.note = "live refresh resumed"
			return m, wake
		}
		next, cmd := m.key(msg)
		if nm, ok := next.(model); ok && woke && nm.note == "" && nm.err == nil {
			nm.note = "live refresh resumed"
			next = nm
		}
		return next, tea.Batch(wake, cmd)
	case tea.PasteMsg:
		m, woke, wake := m.woken()
		m, cmd := m.deliver(m.top().sid(), msg)
		if woke && m.note == "" {
			m.note = "live refresh resumed"
		}
		return m, tea.Batch(wake, cmd)
	case doneMsg:
		return m.done(msg)
	case pushMsg:
		if next := m.c.nextPlace; next != nil {
			// The screen a flow opened as a place, or the thing a jump
			// opened from its list.
			if _, tagged := m.c.placeOf(msg.s.sid()); !tagged {
				m.c.tag(msg.s.sid(), *next)
				m.c.nextPlace = nil
			}
		}
		s, cmd := msg.s, msg.cmd
		if m.c.opening != 0 && s.sid() == m.c.opening {
			// The letters typed while this picker was on its way are its
			// filter's, after the one that opened it.
			if t, ok := s.(interface {
				takeAhead(c *ctx, text string) (screen, tea.Cmd)
			}); ok && m.c.ahead != "" {
				var more tea.Cmd
				s, more = t.takeAhead(m.c, m.c.ahead)
				cmd = tea.Batch(cmd, more)
			}
			m.c.opening, m.c.ahead = 0, ""
		}
		m.stack = append(m.stack, s)
		m = m.closeBarForGuard(s)
		return m.setTop(), cmd
	case replaceMsg:
		old := m.top()
		m.c.cancelOwner(old.sid())
		if ref, ok := m.c.placeOf(old.sid()); ok {
			// A step of a flow replaces the one before: it is still the
			// same place.
			delete(m.c.places, old.sid())
			m.c.tag(msg.s.sid(), ref)
		}
		m.stack[len(m.stack)-1] = msg.s
		m = m.closeBarForGuard(msg.s)
		return m.setTop(), msg.cmd
	case backMsg:
		return m.leave(msg)
	case noteMsg:
		m.err, m.note = nil, msg.note
		return m, nil
	case deliverMsg:
		m, cmd := m.deliver(msg.to, msg.msg)
		return m, cmd
	case tickMsg:
		m, cmd := m.deliver(msg.to, msg)
		return m, cmd
	case followMsg:
		// The wait after a stream ended is over: the screen follows again.
		m, cmd := m.deliver(msg.to, msg)
		return m, cmd
	case flushMsg:
		// The wait after an event it could not read for is over.
		m, cmd := m.deliver(msg.to, msg)
		return m, cmd
	}
	return m, nil
}

// closeBarForGuard closes the bar when a screen that asks before it is left
// (the one that shows a secret once) comes to the top: a bar opened while the
// secret was on its way would otherwise jump away from it unasked, and the
// secret would be gone unseen.
func (m model) closeBarForGuard(s screen) model {
	if _, guarded := s.(guard); guarded {
		m.bar = barState{}
	}
	return m
}

// done finishes a call: it is forgotten, who-am-I goes to the header, an error
// goes to the bottom line, and everything else to the screen that asked.
func (m model) done(d doneMsg) (tea.Model, tea.Cmd) {
	p, known := m.c.pending[d.call]
	if !known || (p.canceled && isSwitched(d.msg)) {
		// A call made before a switch of context: its answer is from the other
		// server and no screen of this one asked for it. A switch the person
		// stopped is no switch, even when its client was made before the stop,
		// so the client it carries is closed rather than leaked or used.
		if sw, ok := d.msg.(switchedMsg); ok {
			m.c.release(sw.client)
		}
		if known {
			delete(m.c.pending, d.call)
		}
		return m, nil
	}
	background := p.background
	delete(m.c.pending, d.call)
	// first is what the menu asks for once it knows the caller: the summary
	// of the archive.
	var first tea.Cmd
	switch inner := d.msg.(type) {
	case failMsg:
		m.err, m.note = inner.err, ""
		// A flow that failed to read what it needs opens no screen: the
		// place it was to open must not mark the next screen pushed.
		m.c.nextPlace = nil
		// A form that shows a refusal beside its fields says it once: the
		// bottom line would repeat it.
		for _, s := range m.stack {
			if f, ok := s.(formScreen); ok && s.sid() == d.to && f.refusal {
				m.err = nil
			}
		}
	case canceledMsg:
		if background {
			// A stream stopped as its screen was left says nothing.
			return m, nil
		}
		m.err, m.note = nil, "canceled"
	case whoamiMsg:
		m.who = inner.principal
		m.c.acc = newAccess(inner.principal)
		m.c.server = inner.server
		if w := versionWarning(m.c.server); w != "" {
			m.note = w
		}
		// The menu is built from what the caller may do.
		m, first = m.deliver(m.stack[0].sid(), inner)
	case switchedMsg:
		m = m.switchContext(inner)
		return m, m.startHome()
	}
	if d.to == rootID {
		if _, failed := d.msg.(failMsg); failed {
			m.whoFailed = true
		}
		return m, first
	}
	m, cmd := m.deliver(d.to, d.msg)
	return m, cmd
}

// isSwitched says whether a message is the answer of a switch of context.
func isSwitched(msg tea.Msg) bool {
	_, ok := msg.(switchedMsg)
	return ok
}

// leave pops screens. The first screen, the menu, stays: q quits from it.
func (m model) leave(b backMsg) (tea.Model, tea.Cmd) {
	n := max(b.n, 1)
	for ; n > 0 && len(m.stack) > 1; n-- {
		m.c.cancelOwner(m.top().sid())
		delete(m.c.places, m.top().sid())
		m.stack = m.stack[:len(m.stack)-1]
	}
	m = m.setTop()
	if b.note != "" {
		m.note = b.note
	}
	if b.reload {
		m, cmd := m.deliver(m.top().sid(), reloadMsg{seek: b.seek})
		return m, tea.Batch(cmd, b.then)
	}
	return m, b.then
}

// versionWarning is the line "whoami" warns with when the server's build is not
// one this program is meant to talk to, or nothing when it is.
func versionWarning(server version.Info) string {
	local := version.Get()
	if !version.Differ(local, server) {
		return ""
	}
	l, r := version.Names(local, server)
	return "warning: the server is " + clean(r) + " and this program is " + clean(l) +
		"; they may not understand each other (see nopacs version)"
}

// switchContext makes the program talk to the server of another context: the
// calls still on their way are dropped, the client it made and checked is the
// one every call uses from now on, and the screens opened over the old server
// are closed, because what they show is that server's. The menu comes back
// built from what the new key may do.
func (m model) switchContext(sw switchedMsg) model {
	c := m.c
	c.cancelAll()
	c.pending = map[int]*pendingCall{}
	for _, cl := range c.owned {
		if cl == c.client {
			c.release(cl)
		}
	}
	c.client, c.where, c.current = sw.client, sw.where, sw.name
	c.owned = append(c.owned, sw.client)
	c.acc, c.server = newAccess(sw.principal), sw.server
	c.marked.clear()
	// What the other server's lists named, and where the person went on it,
	// say nothing of this one.
	c.places, c.nextPlace, c.names, c.recent = map[int]placeRef{}, nil, nameCache{}, nil
	m.bar = barState{}
	m.who, m.whoFailed, m.err = sw.principal, false, nil
	m.note = "switched to context " + clean(sw.name)
	if sw.note != "" {
		m.note = sw.note
	}
	if w := versionWarning(c.server); w != "" {
		m.note += "; " + w
	}
	m.stack = []screen{newMenu(c)}
	return m.setTop()
}

// startHome asks the first screen, the home screen, for its summary of the
// archive; the caller is known, so it asks only for what the caller may see.
func (m model) startHome() tea.Cmd {
	h, ok := m.stack[0].(menuScreen)
	if !ok {
		return nil
	}
	h, cmd := h.start(m.c)
	m.stack[0] = h
	return cmd
}

// closeOwned closes the clients the program made by switching.
func (c *ctx) closeOwned() {
	for _, cl := range c.owned {
		cl.Close()
	}
	c.owned = nil
}

// key handles a key press. esc first stops a call the screen is waiting for;
// the quit keys and the help key work everywhere no text is being typed, except
// on the screen that asks before it is left.
func (m model) key(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.err, m.note = nil, ""
	top := m.top()
	name := k.String()
	if name == "esc" && m.c.cancelWaiting(top.sid()) {
		// The bar closes too, keeping what it filtered: what the screen
		// says of the canceled call is under it.
		m.note, m.bar.open = "canceling", false
		return m, nil
	}
	// A screen with a guard under the help on top is as guarded: ctrl+c on the
	// help closes it, and the guarded screen then asks.
	guarded := false
	for _, sc := range m.stack {
		if _, ok := sc.(guard); ok {
			guarded = true
		}
	}
	// On the help screen every key, q and ? included, closes it.
	_, isHelp := top.(helpScreen)
	if m.bar.open {
		if name == "ctrl+c" {
			return m, m.quit()
		}
		return m.barKey(k)
	}
	switch {
	case name == "ctrl+c" && !guarded:
		return m, m.quit()
	case name == "/" && !top.editing() && !guarded && !isHelp:
		// The screen that shows a secret once is never left by a jump: it
		// asks before it is left, and only its own keys leave it.
		return m.openBar()
	case name == "q" && !top.editing() && !guarded && !isHelp:
		return m, m.quit()
	case (name == "?" && !top.editing() || name == helpKey && top.editing() && !guarded) && !isHelp:
		m.stack = append(m.stack, newHelp(m.c, m.stack))
		return m.setTop(), nil
	case name == "ctrl+p" && !top.editing() && !isHelp:
		if lv, ok := top.(liver); ok && lv.isLive() {
			return m.togglePause(top)
		}
	}
	m, cmd := m.deliver(top.sid(), k)
	return m, cmd
}

// togglePause pauses every live screen, or resumes them: on resume the screen
// on top reads fresh data at once, because what it showed went stale while it
// was paused.
func (m model) togglePause(top screen) (tea.Model, tea.Cmd) {
	m.c.paused, m.c.idlePaused = !m.c.paused, false
	if m.c.paused {
		m.note = "live refresh paused; ctrl+p resumes it"
		return m, nil
	}
	m.note = "live refresh resumed"
	m, cmd := m.deliver(top.sid(), reloadMsg{})
	return m, cmd
}

// idlePause is how long the program goes with no key before it pauses its
// live screens by itself. A screen left open refreshes every few seconds,
// each refresh several reads and a line of the server's log, for as long as
// it stays open: a window forgotten overnight was once tens of thousands of
// calls, and its log lines pushed a week of history out of a site's log.
const idlePause = 15 * time.Minute

// idleCheck pauses the live screens, as ctrl+p does, when nobody has pressed
// a key for idlePause and a screen of the stack is live: one under a help
// page still follows its tenant's events. A program holding nothing that
// reads by itself has nothing to pause.
func (m model) idleCheck() model {
	c := m.c
	if c.paused || c.refresh <= 0 || c.now().Sub(c.lastInput) < idlePause {
		return m
	}
	live := false
	for _, s := range m.stack {
		if lv, ok := s.(liver); ok && lv.isLive() {
			live = true
			break
		}
	}
	if !live {
		return m
	}
	c.paused, c.idlePaused = true, true
	m.note = "live refresh paused: no key for 15 minutes; any key resumes it"
	return m
}

// woken notes a key or a paste, and resumes the live screens when the
// program paused them for being idle, reporting it did: the screen on top,
// when it is live, reads fresh data at once, as on ctrl+p. The key then does
// what it does.
func (m model) woken() (model, bool, tea.Cmd) {
	c := m.c
	c.lastInput = c.now()
	if !c.idlePaused {
		return m, false, nil
	}
	c.paused, c.idlePaused = false, false
	if lv, ok := m.top().(liver); !ok || !lv.isLive() {
		return m, true, nil
	}
	m, cmd := m.deliver(m.top().sid(), reloadMsg{})
	return m, true, cmd
}

// quit stops every call and ends the program.
func (m model) quit() tea.Cmd {
	m.c.cancelAll()
	return tea.Quit
}

// View draws the whole frame: header, title, body, command hint, status line,
// key hints.
func (m model) View() tea.View {
	c := m.c
	var v tea.View
	v.AltScreen = true
	if c.w < minWidth || c.h < minHeight {
		v.SetContent(strings.Join(tooSmall(c), "\n"))
		return v
	}
	m.syncChrome()
	body := m.top().view(c)
	if len(body) > c.bodyHeight() {
		body = body[:c.bodyHeight()]
	}
	lines := make([]string, 0, c.h)
	lines = append(lines, m.header(), m.titleLine())
	lines = append(lines, m.purposeLines()...)
	lines = append(lines, body...)
	for len(lines) < c.h-2 {
		lines = append(lines, "")
	}
	if m.bar.open {
		// The bar stands over the bottom of the body, above the hint line.
		bar := m.barView()
		end := c.h - 2 - c.hintRows
		start := max(end-len(bar), 2+c.purposeRows)
		copy(lines[start:end], bar[len(bar)-(end-start):])
	}
	copy(lines[c.h-2-c.hintRows:c.h-2], m.hintLines())
	lines = append(lines, m.status(), m.hints())
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	v.SetContent(strings.Join(lines, "\n"))
	if m.bar.open {
		_, col := m.bar.input.render(c.w - 2)
		end := c.h - 2 - c.hintRows
		v.Cursor = tea.NewCursor(2+col, end-1)
		return v
	}
	if cur, ok := m.top().(cursorer); ok {
		if x, y, show := cur.cursorAt(c); show {
			v.Cursor = tea.NewCursor(x, y+2+c.purposeRows)
		}
	}
	return v
}

// tooSmall is what is drawn when the terminal is smaller than any screen can
// use; resizing redraws it.
func tooSmall(c *ctx) []string {
	return []string{
		trunc("terminal too small", max(c.w, 1)),
		trunc(strconv.Itoa(c.w)+" by "+strconv.Itoa(c.h)+" now,", max(c.w, 1)),
		trunc("needs 40 by 10", max(c.w, 1)),
	}
}

// status is the line above the key hints: an error, or that a call is
// waiting, or a note about what was just done.
func (m model) status() string {
	c := m.c
	switch {
	case m.err != nil:
		return c.st.bad(errorLine(m.err, c.w))
	case c.waiting():
		return c.st.faint(trunc("waiting for the server; esc cancels", c.w))
	case m.note != "":
		return c.st.good(trunc(clean(m.note), c.w))
	}
	return ""
}

// errorLine is the one line an error takes at the bottom of the screen: the
// text the command prints for the same failure, with the request id. When the
// line is too long for the terminal the server's message is cut, never the
// request id, because the id is what a person reports.
func errorLine(err error, w int) string {
	var ce *client.CallError
	if !errors.As(err, &ce) {
		return trunc(clean(fault.Message(err)), w)
	}
	full := clean(ce.Error())
	if width(full) <= w {
		return full
	}
	prefix := clean(ce.What) + ": "
	suffix := ""
	if ce.RequestID != "" {
		suffix = " (request id " + clean(ce.RequestID) + ")"
	}
	msg := clean(fault.Message(errors.Unwrap(ce)))
	room := w - width(prefix) - width(suffix)
	if room < 8 {
		return trunc(full, w)
	}
	return prefix + trunc(msg, room) + suffix
}
