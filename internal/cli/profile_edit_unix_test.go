// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// TestProfileEditTerminatedInTheEditorLeavesNothing guards the document of
// "profile edit" when the command is killed while the editor has it open: a
// SIGTERM or SIGHUP removes the file and its directory and ends the command
// with 143 or 129, where the file used to stay in the temporary directory.
func TestProfileEditTerminatedInTheEditorLeavesNothing(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		path, remove, err := profiledoc.PrivateFile("research", []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(remove)
		started := filepath.Join(tmp, "started")
		script := filepath.Join(tmp, "editor.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\n: > "+started+"\nexec sleep 30\n"), 0o700); err != nil { // #nosec G306 -- the test's editor must run.
			t.Fatal(err)
		}
		exited := make(chan int, 1)
		e := &profileEdit{a: &app{env: Env{Stderr: io.Discard}}, editor: []string{script}, path: path, remove: remove,
			exit: func(code int) { exited <- code }}
		// The test's own listener keeps the process alive should the signal
		// come before the command arms its guard; the test then fails by its
		// timeout rather than ending the run.
		mine := make(chan os.Signal, 2)
		signal.Notify(mine, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(mine)
		ran := make(chan error, 1)
		go func() { ran <- e.openEditor(t.Context()) }()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(started); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the editor did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
		// The guard is armed right after the editor process exists, which is
		// before the script has written its mark; a short pause covers the rest.
		time.Sleep(100 * time.Millisecond)
		if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-exited:
			if code != tc.code {
				t.Errorf("%v: exit code %d, want %d", tc.sig, code, tc.code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the command did not end on the signal", tc.sig)
		}
		if err := <-ran; err == nil {
			t.Errorf("%v: the editor ended without error after being killed", tc.sig)
		}
		if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
			t.Errorf("%v: the directory of the document is still there: %v", tc.sig, err)
		}
	}
}

// TestCancelledContextAsksTheEditorToEnd guards the terminal of a full-screen
// editor when the command is sent SIGTERM: the canceled context ends the
// editor with SIGTERM first, which it can answer by putting the terminal
// back (the test's editor leaves a mark that a kill would not), and not with
// an immediate kill.
func TestCancelledContextAsksTheEditorToEnd(t *testing.T) {
	tmp := t.TempDir()
	mark := filepath.Join(tmp, "term")
	script := filepath.Join(tmp, "editor.sh")
	body := "#!/bin/sh\ntrap ': > " + mark + "; exit 0' TERM\n: > " + filepath.Join(tmp, "started") + "\nwhile :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil { // #nosec G306 -- the test's editor must run.
		t.Fatal(err)
	}
	e := &profileEdit{a: &app{env: Env{Stderr: io.Discard}}, editor: []string{script}, path: filepath.Join(tmp, "doc.json"), remove: func() {}, exit: func(int) {}}
	ctx, cancel := context.WithCancel(t.Context())
	ran := make(chan error, 1)
	go func() { ran <- e.openEditor(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(tmp, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the editor did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the shell sets its trap
	cancel()
	select {
	case err := <-ran:
		t.Logf("the editor ended: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the canceled editor did not end")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("the editor was killed without being asked to end: %v", err)
	}
}
