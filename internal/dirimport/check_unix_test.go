// SPDX-License-Identifier: Apache-2.0

//go:build unix

package dirimport

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestStatNowDoesNotWaitOnAPipe guards the examination of an import root: a
// named pipe put at the root's path is answered at once as not a directory,
// never waited on until a writer appears.
func TestStatNowDoesNotWaitOnAPipe(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "root")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	done := make(chan bool, 1)
	go func() {
		info, err := statNow(pipe)
		done <- err != nil || !info.IsDir()
	}()
	select {
	case notADir := <-done:
		if !notADir {
			t.Error("a named pipe was taken for a directory")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("examining a named pipe still waits after 5 s")
	}
}
