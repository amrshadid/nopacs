// SPDX-License-Identifier: Apache-2.0

//go:build windows

package incoming

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestWindowsFlushesTheDirectory guards the flush of a directory on
// Windows: a file is written and renamed in it, the way a landing does,
// then its directory is opened for writing and flushed through
// FlushFileBuffers, which must be called once and must succeed (or be
// refused for the account, which is ignored). Before it, nothing was
// flushed at all and a name made just before a power loss had no chance to
// be on the disk.
func TestWindowsFlushesTheDirectory(t *testing.T) {
	a, dir := openArea(t)
	if err := os.WriteFile(dir+`\f.tmp`, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+`\f.tmp`, dir+`\f.new`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var flushErr error
	count := func(h syscall.Handle) error {
		calls++
		flushErr = syscall.FlushFileBuffers(h)
		return flushErr
	}
	if err := flushDirectory(dir, count); err != nil {
		t.Fatalf("the directory's flush answered %v", err)
	}
	if calls != 1 {
		t.Fatalf("FlushFileBuffers was called %d times, want once", calls)
	}
	t.Logf("FlushFileBuffers on the directory answered %v (nil: flushed; access denied: refused and ignored)", flushErr)
	if err := syncDirectory(a.root, "."); err != nil {
		t.Errorf("syncDirectory answered %v", err)
	}
	if err := syncLanded(a.root, "f.new"); err != nil {
		t.Errorf("syncLanded answered %v", err)
	}
}

// TestWindowsLandFlushes guards that a whole landing succeeds on Windows
// with the flushes in place, so the extra calls never refuse a file on a
// plain NTFS volume.
func TestWindowsLandFlushes(t *testing.T) {
	a, _ := openArea(t)
	f, err := a.Land(context.Background(), "dimse", strings.NewReader("bytes"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := a.Exists(f.Path); !ok || err != nil {
		t.Fatalf("the landed file is not there: %v", err)
	}
}

// BenchmarkWindowsLand measures a landing of a small file with the flushes
// and without them (the file's own sync stays in both), for the cost the
// flushes add per file: run with -bench=WindowsLand -benchtime=200x.
func BenchmarkWindowsLand(b *testing.B) {
	body := strings.Repeat("x", 64<<10)
	for _, flushed := range []bool{true, false} {
		name := "flushed"
		if !flushed {
			name = "unflushed"
		}
		b.Run(name, func(b *testing.B) {
			a, err := Open(b.TempDir(), "lab")
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = a.Close() }()
			if !flushed {
				a.steps.syncNew = func(*os.Root, string) error { return nil }
				a.steps.syncDir = func(*os.Root, string) error { return nil }
			}
			ctx := context.Background()
			for b.Loop() {
				if _, err := a.Land(ctx, "dimse", strings.NewReader(body), int64(len(body))); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "files/s")
		})
	}
}

// TestWindowsFlushesADeepDirectory guards the flush of a directory whose
// path is past MAX_PATH (260 characters): the os package makes and opens
// such a path, so the flush must reach it too, through the \\?\ prefix,
// rather than refuse every file landed below it.
func TestWindowsFlushesADeepDirectory(t *testing.T) {
	a, dir := openArea(t)
	deep := strings.Repeat(strings.Repeat("d", 50)+`\`, 6)
	if err := os.MkdirAll(filepath.Join(dir, deep), 0o700); err != nil {
		t.Fatal(err)
	}
	if n := len(filepath.Join(dir, deep)); n <= 260 {
		t.Fatalf("the path is %d characters, want one past MAX_PATH", n)
	}
	if err := syncDirectory(a.root, filepath.ToSlash(deep)); err != nil {
		t.Fatalf("the deep directory's flush answered %v", err)
	}
}

// TestExtendedPath guards the prefix given to a path before CreateFile: a
// drive path gets \\?\, a share \\?\UNC\, and a prefixed path is kept.
func TestExtendedPath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\data\incoming`:             `\\?\C:\data\incoming`,
		`\\server\share\incoming`:      `\\?\UNC\server\share\incoming`,
		`\\?\C:\data\incoming`:         `\\?\C:\data\incoming`,
		`C:\data\incoming\..\moved\.\`: `\\?\C:\data\moved`,
	} {
		if got, err := extendedPath(in); err != nil || got != want {
			t.Errorf("extendedPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// holdUnshared opens path the way a virus scanner may, sharing nothing, so
// any other open of it is refused with ERROR_SHARING_VIOLATION until the
// returned function closes it.
func holdUnshared(t *testing.T, path string) func() {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { _ = syscall.CloseHandle(h) }) }
	t.Cleanup(release)
	return release
}

// TestWindowsLandedFlushWaitsForAScanner guards the flush under a file's new
// name against a program that holds the file for a moment: a hold released
// within the tries is waited out, and one that stays fails the flush after
// a bounded wait, with the sharing violation, rather than hang.
func TestWindowsLandedFlushWaitsForAScanner(t *testing.T) {
	a, dir := openArea(t)
	if err := os.WriteFile(filepath.Join(dir, "f.new"), []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdUnshared(t, filepath.Join(dir, "f.new"))
	time.AfterFunc(2*sharingWait, release)
	if err := syncLanded(a.root, "f.new"); err != nil {
		t.Fatalf("a hold released after %v failed the flush: %v", 2*sharingWait, err)
	}

	holdUnshared(t, filepath.Join(dir, "f.new"))
	began := time.Now()
	err := syncLanded(a.root, "f.new")
	if !errors.Is(err, errorSharingViolation) {
		t.Fatalf("a hold that stays answered %v, want the sharing violation", err)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("a hold that stays took %v to fail, want about %v", took, sharingTries*sharingWait)
	}
}
