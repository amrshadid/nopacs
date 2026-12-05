// SPDX-License-Identifier: Apache-2.0

//go:build unix

package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestSignalWhileTheEditorRunsRemovesTheDocument guards the profile text left
// in the temporary directory: a termination that reaches the program while the
// editor process runs ends the editor through profiledoc.RunEditor, removes the file and its directory,
// ends the program with the exit code of the signal, and Run returns.
func TestSignalWhileTheEditorRunsRemovesTheDocument(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		dir, err := os.MkdirTemp("", editorDirPrefix)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		file := filepath.Join(dir, "p.json")
		if err := os.WriteFile(file, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		exited := make(chan int, 1)
		// The editor says it runs by making a file; the guard is armed at
		// the start of the process, before the shell has made it.
		marker := filepath.Join(t.TempDir(), "running")
		ec := &editorCommand{cmd: exec.Command("sh", "-c", `touch "$1"; exec sleep 30`, "sh", marker), remove: func() { _ = os.RemoveAll(dir) },
			exit: func(code int) { exited <- code }}
		ran := make(chan error, 1)
		go func() { ran <- ec.Run() }()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the editor did not start")
			}
		}
		if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-exited:
			if code != tc.code {
				t.Errorf("%v: exit code %d, want %d", tc.sig, code, tc.code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the program did not end on the signal", tc.sig)
		}
		select {
		case err := <-ran:
			if err == nil {
				t.Errorf("%v: the editor ended without error after being killed", tc.sig)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the editor was not ended", tc.sig)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%v: the directory is still there: %v", tc.sig, err)
		}
	}
}

// TestEditorEndedNormallyLeavesNoGuard guards the end of an edit: when the
// editor ends on its own the guard is disarmed, so a later termination does
// not call the program's exit.
func TestEditorEndedNormallyLeavesNoGuard(t *testing.T) {
	exited := make(chan int, 1)
	removed := false
	ec := &editorCommand{cmd: exec.Command("true"), remove: func() { removed = true }, exit: func(c int) { exited <- c }}
	if err := ec.Run(); err != nil {
		t.Fatal(err)
	}
	// With the guard gone a signal would end the test process, so this one is
	// caught here to prove nothing else is listening for it.
	time.Sleep(20 * time.Millisecond)
	select {
	case c := <-exited:
		t.Fatalf("the program ended with %d after a normal edit", c)
	default:
	}
	if removed {
		t.Error("the guard removed the document of an edit that ended normally")
	}
}
