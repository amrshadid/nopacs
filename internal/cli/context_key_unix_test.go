// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSignalWhileTheKeyIsStagedRemovesIt guards the staged key file of "context
// add --key-stdin": a SIGHUP (or SIGTERM) that ends the command while the
// server's answer is awaited removes the file and ends the command with the
// signal's code, where the file would stay.
func TestSignalWhileTheKeyIsStagedRemovesIt(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGHUP, 129}, {syscall.SIGTERM, 143}} {
		dir := t.TempDir()
		exited := make(chan int, 1)
		a := &app{env: Env{Stdin: strings.NewReader("k3-staged\n"), Stderr: io.Discard}, exit: func(c int) { exited <- c }}
		a.hidden = func(io.Reader, func()) ([]byte, bool, error) { return nil, false, nil }
		k, err := a.beginStdinKey(filepath.Join(dir, "prod.key"), false)
		if err != nil {
			t.Fatal(err)
		}
		staged := k.path()
		if b, err := os.ReadFile(staged); err != nil || string(b) != "k3-staged\n" {
			t.Fatalf("the staged file holds %q (%v)", b, err)
		}
		if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
			t.Fatal(err)
		}
		select {
		case c := <-exited:
			if c != tc.code {
				t.Errorf("%v: exit code %d, want %d", tc.sig, c, tc.code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: the command was not ended", tc.sig)
		}
		if _, err := os.Stat(staged); !os.IsNotExist(err) {
			t.Errorf("%v: the staged key file is still there: %v", tc.sig, err)
		}
		k.close()
	}
}
