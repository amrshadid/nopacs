// SPDX-License-Identifier: Apache-2.0

package filelock_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/filelock"
)

// TestHeldThenRefused guards the lock itself: while one open file holds
// it, a second Take of the same path, in this process or another, reports
// it held and returns no file; the holder's id written by Mark can be read
// by the refused one meanwhile.
func TestHeldThenRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	f, held, err := filelock.Take(path)
	if err != nil || held || f == nil {
		t.Fatalf("the first lock: %v %v %v", f, held, err)
	}
	t.Cleanup(func() { _ = filelock.Release(f) })
	filelock.Mark(f)
	g, held, err := filelock.Take(path)
	if err != nil || !held || g != nil {
		t.Errorf("a second lock while the first is held: %v %v %v", g, held, err)
	}
	if got := filelock.Holder(path); got != strconv.Itoa(os.Getpid()) {
		t.Errorf("the holder named: %q, not this process", got)
	}
}

// TestReleasedThenTakenAgain guards Release: once the holder releases the
// lock, the next Take gets it, and a lock file left behind is no lock.
func TestReleasedThenTakenAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	for i := range 3 {
		f, held, err := filelock.Take(path)
		if err != nil || held {
			t.Fatalf("take %d: %v %v", i, held, err)
		}
		if err := filelock.Release(f); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
}

// TestLockFileIsPrivate guards the file a lock makes: on Linux and macOS it
// is made private to the user (mode 0600); Windows gives it the access its
// directory passes on, so the mode is not checked there.
func TestLockFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no file mode; the file takes its directory's access list")
	}
	path := filepath.Join(t.TempDir(), "x.lock")
	f, _, err := filelock.Take(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = filelock.Release(f) })
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the lock file's mode: %v %v", fi.Mode(), err)
	}
}

// TestHolderOfNothing guards Holder on a file that names no process: a
// missing file, an empty one and one holding something else name none.
func TestHolderOfNothing(t *testing.T) {
	dir := t.TempDir()
	if got := filelock.Holder(filepath.Join(dir, "missing")); got != "" {
		t.Errorf("a missing file names %q", got)
	}
	for name, content := range map[string]string{"empty": "", "text": "not a process\n"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := filelock.Holder(p); got != "" {
			t.Errorf("a file of %s names %q", name, got)
		}
	}
}
