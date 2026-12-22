// SPDX-License-Identifier: Apache-2.0

package installation_test

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
)

// TestLock guards one server per data directory within one process: a second
// lock on a data directory is refused, naming the holder's process, and once
// released the directory can be locked again. (The process-level test with
// signal 9 is in package servecmd.)
func TestLock(t *testing.T) {
	dir := t.TempDir()
	l, err := installation.TakeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = installation.TakeLock(dir)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(err.Error(), "process "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("a second lock: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	l2, err := installation.TakeLock(dir)
	if err != nil {
		t.Fatalf("relocking after release: %v", err)
	}
	_ = l2.Release()
	_ = l.Release()
}
