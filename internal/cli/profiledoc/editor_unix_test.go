// SPDX-License-Identifier: Apache-2.0

//go:build unix

package profiledoc

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// guarded runs cmd under a new guard with the given seams and returns what the
// test reads: the exit codes asked for, the order of events, and the editor's
// result once it ends.
type guarded struct {
	g      *Guard
	exited chan int
	events chan string
	ran    chan error
}

// startGuarded arms a guard around cmd, waits until the editor runs under it,
// and returns before any signal is sent.
func startGuarded(t *testing.T, cmd *exec.Cmd, remove func(), grace time.Duration) *guarded {
	t.Helper()
	h := &guarded{exited: make(chan int, 2), events: make(chan string, 8), ran: make(chan error, 1)}
	h.g = newGuard(func() { h.events <- "remove"; remove() }, func(code int) { h.events <- "exit"; h.exited <- code }, grace)
	h.g.armed = make(chan struct{})
	h.g.saved = func(*exec.Cmd) func() { return func() { h.events <- "restore" } }
	t.Cleanup(h.g.Stop)
	go func() { h.ran <- h.g.RunEditor(cmd) }()
	select {
	case <-h.g.armed:
	case <-time.After(10 * time.Second):
		t.Fatal("the guard was not armed")
	}
	return h
}

// TestSignalWhileTheEditorRunsRemovesTheDocument guards the profile text left
// in the temporary directory: a SIGTERM or SIGHUP that reaches the program
// while the editor process runs ends the editor, restores the terminal, then
// removes the file and its directory, ends the program with the signal's
// conventional code (143, 129), and the run returns.
func TestSignalWhileTheEditorRunsRemovesTheDocument(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		path, remove, err := PrivateFile("research", []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(remove)
		h := startGuarded(t, exec.Command("sleep", "30"), remove, editorGrace)
		if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-h.exited:
			if code != tc.code {
				t.Errorf("%v: exit code %d, want %d", tc.sig, code, tc.code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the program did not end on the signal", tc.sig)
		}
		select {
		case err := <-h.ran:
			if err == nil {
				t.Errorf("%v: the editor ended without error after being ended", tc.sig)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the editor was not ended", tc.sig)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%v: the file is still there: %v", tc.sig, err)
		}
		if got := []string{<-h.events, <-h.events, <-h.events}; got[0] != "restore" || got[1] != "remove" || got[2] != "exit" {
			t.Errorf("%v: events %v, want restore, remove, exit", tc.sig, got)
		}
	}
}

// TestTheEditorIsAskedBeforeItIsKilled guards the terminal of a full-screen
// editor: it gets the signal itself first and may end by its own hand (it
// leaves a mark, which a kill never would), and one that does not end is
// killed after the grace period.
func TestTheEditorIsAskedBeforeItIsKilled(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "term")
	polite := exec.Command( //nolint:gosec // a fixed test script; only the temp path varies
		"sh", "-c", "trap ': > "+mark+"; exit 0' TERM; while :; do sleep 0.05; done")
	h := startGuarded(t, polite, func() {}, editorGrace)
	time.Sleep(200 * time.Millisecond) // the shell sets its trap
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the program did not end on the signal")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("the editor was not asked to end before it was killed: %v", err)
	}

	stubborn := exec.Command("sh", "-c", "trap '' TERM; while :; do sleep 0.05; done")
	h = startGuarded(t, stubborn, func() {}, 300*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("an editor that ignores the signal held the program")
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Errorf("the editor was killed after %v, before its grace period", time.Since(start))
	}
}

// TestTheGuardLivesAfterTheEditorEnds guards the questions asked once the
// editor has closed: until Stop, a termination still removes the document and
// ends the program, with no editor to end.
func TestTheGuardLivesAfterTheEditorEnds(t *testing.T) {
	removed := make(chan struct{}, 1)
	exited := make(chan int, 1)
	g := NewGuard(func() { removed <- struct{}{} }, func(c int) { exited <- c })
	defer g.Stop()
	if err := g.RunEditor(exec.Command("true")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-exited:
		if c != 129 {
			t.Errorf("exit code %d, want 129", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a termination after the editor ended was not answered")
	}
	<-removed
}

// TestEditorEndedNormallyLeavesNothingArmed guards the end of an edit: an
// editor that ends on its own, and a guard that is stopped, leave nothing
// listening, so a later termination does not call the program's exit and the
// document is not removed by it.
func TestEditorEndedNormallyLeavesNothingArmed(t *testing.T) {
	exited := make(chan int, 1)
	removed := false
	if err := RunEditor(exec.Command("true"), func() { removed = true }, func(c int) { exited <- c }); err != nil {
		t.Fatal(err)
	}
	// Another listener keeps the test process alive for the signal; the guard,
	// if it were still armed, would answer it too.
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGTERM)
	defer signal.Stop(mine)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-mine
	select {
	case c := <-exited:
		t.Errorf("the guard ended the program with %d after the editor had ended", c)
	case <-time.After(200 * time.Millisecond):
	}
	if removed {
		t.Error("the document was removed though the editor ended on its own")
	}
}
