// SPDX-License-Identifier: Apache-2.0

//go:build unix

package output_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestOpenRegularRefusesANamedPipe guards the path of a named pipe: it is refused before it is opened, where an open would wait for a writer that never comes.
func TestOpenRegularRefusesANamedPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("no named pipe here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := output.OpenRegular(path)
		if f != nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("a named pipe was read: %v", err)
		}
	case <-time.After(5 * time.Second):
		// Release the reader blocked in its open so the test ends, then fail.
		if w, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
			_ = w.Close()
		}
		t.Fatal("the read of a named pipe waited for a writer")
	}
}
