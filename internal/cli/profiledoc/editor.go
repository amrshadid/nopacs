// SPDX-License-Identifier: Apache-2.0

package profiledoc

import (
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	xterm "github.com/charmbracelet/x/term"
)

// Exit codes of a program ended by a signal, by the shell's convention: 128
// and the signal's number.
const (
	exitHangup    = 129
	exitTerminate = 143
)

// editorGrace is how long an editor gets to end after it is asked to (SIGTERM),
// so a full-screen editor can put the terminal back, before it is killed.
const editorGrace = 2 * time.Second

// SoftCancel makes cmd, made with exec.CommandContext, end the way an editor
// can bear when its context is canceled: it is sent SIGTERM and killed only
// if it is still running after editorGrace. The default is an immediate kill,
// which leaves a full-screen editor no chance to restore the terminal. Where
// the system has no SIGTERM for a process (Windows) it is killed at once.
func SoftCancel(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = editorGrace
}

// running is an editor process the guard may have to end.
type running struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	restore func()
}

// Guard keeps a document's text from lingering on disk, and the terminal from
// staying broken, when the program is ended by SIGTERM or SIGHUP while the
// document is open. It is armed by NewGuard and lives until Stop, so it covers
// the editor and also what the program asks the person after the editor
// closes. On such a signal it asks the editor to end (the same signal) and
// kills it if it has not ended soon, restores the terminal mode saved before
// the editor started, calls remove and ends the program with exit(143) or
// exit(129).
//
// SIGINT is not watched. Ctrl-C is sent by the terminal to the whole
// foreground process group, so the editor gets it as well: a full-screen
// editor takes it as its own key and carries on, and a line editor ends. The
// command's own handling of SIGINT cancels its context, which ends the editor
// through SoftCancel and returns, so the deferred cleanup of the caller
// removes the document; a guard that exited on it would take a working editor
// down with the program.
type Guard struct {
	remove func()
	exit   func(int)
	sigs   chan os.Signal
	done   chan struct{}
	end    chan struct{}
	grace  time.Duration

	mu     sync.Mutex
	active *running

	// armed, when set, is closed once an editor is running under the guard,
	// and saved, when set, takes the place of saving the terminal mode: test
	// seams.
	armed chan struct{}
	saved func(*exec.Cmd) func()
}

// NewGuard arms the guard: remove is called, and then exit, when SIGTERM or
// SIGHUP arrives before Stop.
func NewGuard(remove func(), exit func(int)) *Guard { return newGuard(remove, exit, editorGrace) }

// newGuard is NewGuard with the editor's grace period given, for a test.
func newGuard(remove func(), exit func(int), grace time.Duration) *Guard {
	g := &Guard{remove: remove, exit: exit, grace: grace,
		sigs: make(chan os.Signal, 1), done: make(chan struct{}), end: make(chan struct{})}
	g.arm()
	return g
}

// arm starts listening for the signals.
func (g *Guard) arm() {
	signal.Notify(g.sigs, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		defer close(g.end)
		select {
		case s := <-g.sigs:
			g.handle(s)
		case <-g.done:
			// A signal that arrived before Stop is still answered, so it is
			// never lost to the order of the two.
			select {
			case s := <-g.sigs:
				g.handle(s)
			default:
			}
		}
	}()
}

// Stop disarms the guard. It returns after a signal that was already caught
// has been answered.
func (g *Guard) Stop() {
	signal.Stop(g.sigs)
	select {
	case <-g.done:
	default:
		close(g.done)
	}
	<-g.end
}

// handle answers one signal: the editor, if one runs, is asked to end and then
// killed, the terminal is restored, the document removed and the program ended.
func (g *Guard) handle(s os.Signal) {
	g.mu.Lock()
	r := g.active
	g.mu.Unlock()
	if r != nil {
		select {
		case <-r.exited:
		default:
			if err := r.cmd.Process.Signal(s); err != nil {
				_ = r.cmd.Process.Kill()
			}
			select {
			case <-r.exited:
			case <-time.After(g.grace):
				_ = r.cmd.Process.Kill()
				<-r.exited
			}
		}
		if r.restore != nil {
			r.restore()
		}
	}
	g.remove()
	code := exitTerminate
	if s == syscall.SIGHUP {
		code = exitHangup
	}
	g.exit(code)
}

// RunEditor runs cmd under the guard and waits for it. The terminal mode is
// saved before the editor starts, when cmd's input is a terminal.
func (g *Guard) RunEditor(cmd *exec.Cmd) error {
	save := saveTerminal
	if g.saved != nil {
		save = g.saved
	}
	r := &running{cmd: cmd, exited: make(chan struct{}), restore: save(cmd)}
	// The editor is registered in the same step it starts, so a signal never
	// finds it started and unknown to the guard.
	g.mu.Lock()
	if err := cmd.Start(); err != nil {
		g.mu.Unlock()
		return err
	}
	g.active = r
	g.mu.Unlock()
	if g.armed != nil {
		close(g.armed)
	}
	err := cmd.Wait()
	close(r.exited)
	g.mu.Lock()
	g.active = nil
	g.mu.Unlock()
	return err
}

// saveTerminal saves the mode of the terminal cmd reads from, and returns what
// puts it back; nil when cmd's input is not a terminal.
func saveTerminal(cmd *exec.Cmd) func() {
	f, ok := cmd.Stdin.(*os.File)
	if !ok || !xterm.IsTerminal(f.Fd()) {
		return nil
	}
	state, err := xterm.GetState(f.Fd())
	if err != nil {
		return nil
	}
	return func() { _ = xterm.Restore(f.Fd(), state) }
}

// RunEditor runs cmd, a person's editor on a file PrivateFile made, under a
// Guard of its own, and waits for it. A SIGTERM or SIGHUP while it runs ends
// the editor (see Guard), calls remove (the one PrivateFile returned) and ends
// the program with exit(143) or exit(129); a normal end leaves nothing armed.
func RunEditor(cmd *exec.Cmd, remove func(), exit func(int)) error {
	g := NewGuard(remove, exit)
	defer g.Stop()
	return g.RunEditor(cmd)
}
