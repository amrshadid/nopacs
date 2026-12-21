// SPDX-License-Identifier: Apache-2.0

//go:build windows

package dir

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestWindowsFlushesTheDirectory guards the flush of a directory on
// Windows: a file is written and renamed in the store's root, the way a Put
// does, then the directory is opened for writing and flushed through
// FlushFileBuffers, which must be called once and must succeed (or be
// refused for the account, which is ignored). Before it, nothing was
// flushed at all.
func TestWindowsFlushesTheDirectory(t *testing.T) {
	s := openTemp(t)
	root := s.root.Name()
	if err := os.WriteFile(filepath.Join(root, "f.tmp"), []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "f.tmp"), filepath.Join(root, "f")); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var flushErr error
	count := func(h syscall.Handle) error {
		calls++
		flushErr = syscall.FlushFileBuffers(h)
		return flushErr
	}
	if err := flushDirectory(root, count); err != nil {
		t.Fatalf("the directory's flush answered %v", err)
	}
	if calls != 1 {
		t.Fatalf("FlushFileBuffers was called %d times, want once", calls)
	}
	t.Logf("FlushFileBuffers on the directory answered %v (nil: flushed; access denied: refused and ignored)", flushErr)
	if err := syncDirectory(s.root, "."); err != nil {
		t.Errorf("syncDirectory answered %v", err)
	}
}

// TestWindowsPutFlushes guards that a whole Put succeeds on Windows with
// the flushes in place, so they never refuse an object on a plain NTFS
// volume.
func TestWindowsPutFlushes(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Put(context.Background(), "a/b/obj", bytes.NewReader([]byte("bytes"))); err != nil {
		t.Fatal(err)
	}
}

// TestWindowsFlushesADeepDirectory guards the flush of a directory whose
// path is past MAX_PATH (260 characters): the os package makes and opens
// such a path, so the flush must reach it too, through the \\?\ prefix,
// rather than fail every Put below it.
func TestWindowsFlushesADeepDirectory(t *testing.T) {
	s := openTemp(t)
	deep := strings.Repeat(strings.Repeat("d", 50)+`\`, 6)
	if err := s.root.MkdirAll(filepath.ToSlash(deep), 0o700); err != nil {
		t.Fatal(err)
	}
	if n := len(filepath.Join(s.root.Name(), deep)); n <= 260 {
		t.Fatalf("the path is %d characters, want one past MAX_PATH", n)
	}
	if err := syncDirectory(s.root, filepath.ToSlash(deep)); err != nil {
		t.Fatalf("the deep directory's flush answered %v", err)
	}
}

// TestExtendedPath guards the prefix given to a path before CreateFile: a
// drive path gets \\?\, a share \\?\UNC\, and a prefixed path is kept.
func TestExtendedPath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\data\store`:             `\\?\C:\data\store`,
		`\\server\share\store`:      `\\?\UNC\server\share\store`,
		`\\?\C:\data\store`:         `\\?\C:\data\store`,
		`C:\data\store\..\moved\.\`: `\\?\C:\data\moved`,
	} {
		if got, err := extendedPath(in); err != nil || got != want {
			t.Errorf("extendedPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
