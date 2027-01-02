// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"os/exec"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/upload"
	"github.com/amrshadid/nopacs/internal/version"
)

// pendingCall is a call in flight: who asked for it and how to stop it.
type pendingCall struct {
	owner    int
	cancel   context.CancelFunc
	canceled bool
	// background marks a call the screen does not wait for, such as a
	// stream it follows: esc leaves the screen rather than stopping it,
	// the bottom line does not say the program is waiting, and leaving the
	// screen stops it without a note.
	background bool
}

// ctx is what the screens share: the client to make calls with, the size of
// the terminal, how things are worded and drawn, and the calls in flight. It
// is held by pointer so the screens, which are values, need not carry it, and
// it is only ever used from the program's one update loop; a command reads
// from it before it starts, never while it runs.
type ctx struct {
	base    context.Context
	client  *client.Client
	where   string
	st      styler
	now     func() time.Time
	loc     *time.Location
	refresh time.Duration
	// after makes the command that sends a screen a tickMsg when the refresh
	// interval has passed; nil means tea.Tick. A test replaces it.
	after func(to int) tea.Cmd

	w, h     int
	nextID   int
	nextCall int
	pending  map[int]*pendingCall
	topID    int
	// hintRows is how many lines the screen on top shows its command on (0:
	// none), so its body is that many lines shorter.
	hintRows int
	// purposeRows is how many lines under the title say what the screen on
	// top is for (0: none).
	purposeRows int
	// acc is what the caller may do, from who-am-I; nil until known.
	acc *access
	// marked holds the references marked in the catalog and in search
	// results, which download, send, transfer and batch delete take.
	marked selection
	// echoes are the results of the tries of the tenant's nodes in this
	// study, so the nodes list shows which answered.
	echoes echoBook
	// paused stops every live screen from refreshing itself, until the person
	// resumes it with ctrl+p.
	paused bool
	// idlePaused says the program paused itself, idlePause after the last
	// key; the next key resumes it.
	idlePaused bool
	// stale says a key ended a slow or paused time and the screen on top has
	// yet to be read again (freshen).
	stale bool
	// lastInput is when the person last pressed a key or pasted.
	lastInput time.Time
	// turns is when each screen, by its id, last read by itself while the
	// program was slow (holds); the next key forgets them.
	turns map[int]time.Time
	// server is the build of the server the program is connected to, from
	// who-am-I; its version is empty until the answer arrives.
	server version.Info
	// current is the name of the context the program is connected through,
	// empty when it was started with flags or the environment.
	current string
	// getenv, timeout and dial are what a switch to another context needs to
	// make its client: the environment that finds the file of contexts, the
	// deadline of each call, and the way a client is made. dial is a test seam.
	getenv  func(string) string
	timeout time.Duration
	// localDirs are the data directories searched for a local socket by the
	// connect flow.
	localDirs []string
	dial      func(client.Config) (*client.Client, error)
	// owned are the clients this program made by switching, which it closes
	// when it leaves one or ends; the client it was given is its caller's.
	owned []*client.Client
	// onClose is a test seam: it is told of each client closed by release.
	onClose func(*client.Client)
	// runEditor runs a person's editor with the terminal handed over to it;
	// nil is tea.ExecProcess. It is a test seam: a test edits the file in
	// place of a terminal it does not have.
	runEditor func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	// exit ends the process when a signal arrives while the editor runs; nil
	// is os.Exit. A test sets it so the signal does not end the test.
	exit func(int)
	// uploadVia, when set, makes the STOW-RS client an upload sends through
	// and says who the caller is, in place of the program's own client. It
	// is a test seam: a test's client holds no key, which no STOW-RS
	// receiver takes.
	uploadVia func(ctx context.Context, tenant string) (upload.Store, upload.Caller, error)
	// places records which place each screen on the stack stands for, by its
	// id; nextPlace is the place of the screen a flow is about to open.
	places    map[int]placeRef
	nextPlace *placeRef
	// opening is the id of a picker being opened over a form: it is on its
	// way to the stack as a command's answer, and the letters typed meanwhile
	// reach the form, which keeps them in ahead until the picker is there to
	// take them.
	opening int
	ahead   string
	// names holds the names the lists and choices have read, for the bar;
	// recent are the last places opened, newest first.
	names  nameCache
	recent []placeRef
}

// release closes a client the program made by switching.
func (c *ctx) release(cl *client.Client) {
	cl.Close()
	if c.onClose != nil {
		c.onClose(cl)
	}
}

// newID gives the next screen id.
func (c *ctx) newID() int {
	c.nextID++
	return c.nextID
}

// bodyHeight is the number of lines a screen may draw.
func (c *ctx) bodyHeight() int {
	return max(c.h-chrome-c.hintRows-c.purposeRows, 1)
}

// call makes the command for one API call owned by a screen. The function runs
// beside the interface, in a command, with a context that esc (or leaving the
// screen) cancels; client.Call gives it the same deadline as a command's. Its
// message comes back inside a doneMsg, and an error becomes a failMsg, which
// the root draws on the bottom line.
func (c *ctx) call(owner int, fn func(context.Context) tea.Msg) tea.Cmd {
	c.nextCall++
	id := c.nextCall
	cctx, cancel := context.WithCancel(c.base)
	c.pending[id] = &pendingCall{owner: owner, cancel: cancel}
	return func() tea.Msg {
		msg := fn(cctx)
		// Read before cancel, or every call would look canceled.
		wasCanceled := errors.Is(cctx.Err(), context.Canceled)
		cancel()
		if _, failed := msg.(failMsg); failed && wasCanceled {
			msg = canceledMsg{}
		}
		return doneMsg{call: id, to: owner, msg: msg}
	}
}

// follow is call for a call the screen does not wait for (pendingCall's
// background): a stream it follows for as long as it is open.
func (c *ctx) follow(owner int, fn func(context.Context) tea.Msg) tea.Cmd {
	cmd := c.call(owner, fn)
	c.pending[c.nextCall].background = true
	return cmd
}

// cancelOwner cancels every call of a screen, those it follows included, as
// it is left, and reports whether any was one it waited for.
func (c *ctx) cancelOwner(owner int) bool {
	found := false
	for _, p := range c.pending {
		if p.owner == owner && !p.canceled {
			p.canceled = true
			p.cancel()
			found = found || !p.background
		}
	}
	return found
}

// cancelWaiting cancels the calls a screen is waiting for, not those it
// follows, and reports whether there were any: what esc stops.
func (c *ctx) cancelWaiting(owner int) bool {
	found := false
	for _, p := range c.pending {
		if p.owner == owner && !p.canceled && !p.background {
			p.canceled = true
			p.cancel()
			found = true
		}
	}
	return found
}

// cancelAll stops every call, on the way out.
func (c *ctx) cancelAll() {
	for _, p := range c.pending {
		p.canceled = true
		p.cancel()
	}
}

// waiting says whether any call that has not been canceled is in flight.
func (c *ctx) waiting() bool {
	for _, p := range c.pending {
		if !p.canceled && !p.background {
			return true
		}
	}
	return false
}
