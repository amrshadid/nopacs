// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// TempDir returns a new directory removed when the test ends, like
// t.TempDir, for a test that leaves database files in it.
//
// On Windows a file cannot be removed while any process holds it open, and
// a file just closed can stay held for a while by a process that is not the
// test's (a virus scanner reading it, the search indexer): t.TempDir tries
// for two seconds and fails the test, which a SQLite file the test had
// closed did on a loaded runner. This one tries for thirty seconds before
// it fails, so a file the test truly left open still fails it.
func TempDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nopacs-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := removeAll(dir, 30*time.Second); err != nil {
			t.Errorf("the test's directory could not be removed: %v", err)
		}
	})
	return dir
}

// removeAll removes dir and what it holds, trying again while Windows
// reports a file in use, for at most wait.
func removeAll(dir string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := os.RemoveAll(dir)
		if err == nil || runtime.GOOS != "windows" || !retryable(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// retryable reports whether err is Windows refusing a removal because a
// file is in use: ERROR_ACCESS_DENIED (5) or ERROR_SHARING_VIOLATION (32),
// the two the testing package's own removal tries again on.
func retryable(err error) bool {
	var en syscall.Errno
	if errors.As(err, &en) && (en == 5 || en == 32) {
		return true
	}
	return errors.Is(err, fs.ErrPermission)
}
