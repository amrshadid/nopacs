// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// crashEnv holds, in the child process TestBackupCrash starts, the directory
// of the bench it crashes in.
const crashEnv = "NOPACS_SERVECMD_BACKUP_CRASH"

// TestBackupCrash guards what a crash leaves: a server killed when a backup
// is written and not yet proven leaves no file under a final name; the next
// start records the run interrupted, counts it and removes the unfinished
// file; an hour later its slot is made, once.
func TestBackupCrash(t *testing.T) {
	base := os.Getenv(crashEnv)
	child := base != ""
	if !child {
		base = t.TempDir()
	}
	b := &backupBench{T: t, store: openBenchMaster(t, base), keys: testkit.InstallationKeysAt(t, filepath.Join(base), !child),
		dir: filepath.Join(base, "backups"), now: time.Date(2026, 5, 10, 3, 0, 0, 0, time.UTC)}
	if child {
		s := b.start()
		s.written = func(*os.Root, string) { os.Exit(9) }
		b.look(s)
		t.Fatal("the child was not stopped")
	}
	b.set("backup.directory", b.dir)
	b.set("backup.interval", "1d")
	cmd := exec.Command(os.Args[0], "-test.run=^TestBackupCrash$") //nolint:gosec // G204: this test's own binary.
	cmd.Env = append(os.Environ(), crashEnv+"="+base)
	if out, err := cmd.CombinedOutput(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 9 {
		t.Fatalf("the child ended %v:\n%s", err, out)
	}
	b.wantFiles("after a crash", ".nopacs-inst-a-20260510T030000Z.backup.partial")
	b.wantStates("after a crash", "running")
	b.now = b.now.Add(time.Hour)
	s := b.start()
	b.look(s)
	b.wantFiles("after the next start")
	b.wantStates("after the next start", "interrupted")
	if n := s.counters()[0].Value; n != 1 {
		t.Errorf("%d failures counted, want the interrupted one", n)
	}
	b.now = b.now.Add(time.Hour)
	b.look(s)
	b.look(b.start())
	b.wantStates("an hour later", "interrupted whole")
}

// failingEnd is a master whose first record of a run's end fails.
type failingEnd struct {
	master.Store
	failed bool
}

func (m *failingEnd) EndBackupRun(ctx context.Context, id string, end master.BackupRunEnd, audit master.AuditEntry) error {
	if !m.failed {
		m.failed = true
		return fault.New(fault.Unavailable, "the master database does not answer")
	}
	return m.Store.EndBackupRun(ctx, id, end, audit)
}

// TestBackupNamedButNotRecorded guards a backup whole under its final name
// whose record was not written (a crash between the two, a master that did
// not answer): it is proven again and recorded whole at the next look; and
// one no longer whole by then is recorded failed and removed.
func TestBackupNamedButNotRecorded(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	b.wantStates("a record that failed", "running")
	b.look(s)
	b.wantStates("the next look", "whole")
	if n := len(b.files()); n != 1 {
		t.Errorf("%d files, want the backup", n)
	}
	kept := b.files()
	b.now = b.now.AddDate(0, 0, 1)
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	dir, err := os.OpenRoot(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	damage(t, dir, b.runs()[1].File)
	b.look(b.start())
	b.wantStates("one damaged meanwhile", "whole failed")
	b.wantFiles("one damaged meanwhile", kept...)
}

// TestUnprovenBackupIsKept guards a whole backup a stop left without its
// record and that cannot be read or judged at the next start (a disk that
// answers with an error, a key version the key file lacks): it is never
// removed, it is recorded whole once it is read, and past the hour the run
// ends failed with the file kept and nothing of it counted by the retention.
func TestUnprovenBackupIsKept(t *testing.T) {
	for name, c := range map[string]struct{ harm, heal func(path string) error }{
		"a file that does not open": {
			func(p string) error { return os.Chmod(p, 0) },
			func(p string) error { return os.Chmod(p, 0o600) },
		},
		// Bytes 9 to 12 of a backup name its key version.
		"a key version not held": {
			func(p string) error { return flipByte(p, 12) },
			func(p string) error { return flipByte(p, 12) },
		},
	} {
		if name == "a file that does not open" && (runtime.GOOS == "windows" || os.Getuid() == 0) {
			continue // no mode keeps this user from reading it
		}
		b := newBackupBench(t)
		run := b.unrecorded()
		path := filepath.Join(b.dir, run.File)
		if err := c.harm(path); err != nil {
			t.Fatal(err)
		}
		s := b.start()
		b.look(s)
		b.now = b.now.Add(59 * time.Minute)
		b.look(s)
		b.wantStates(name+", within the hour", "running")
		b.wantFiles(name+", within the hour", run.File)
		if err := c.heal(path); err != nil {
			t.Fatal(err)
		}
		b.look(s)
		b.wantStates(name+", read again", "whole")

		b.now = b.now.AddDate(0, 0, 1)
		b.set("backup.keep", "1")
		run = b.unrecorded()
		if err := c.harm(filepath.Join(b.dir, run.File)); err != nil {
			t.Fatal(err)
		}
		s = b.start()
		b.look(s)
		b.now = b.now.Add(time.Hour)
		b.look(s)
		b.wantStates(name+", past the hour", "whole failed")
		if r := b.runs()[1]; !strings.Contains(r.Reason, "cannot be told") || strings.Contains(r.Reason, b.dir) {
			t.Errorf("%s: the reason is %q", name, r.Reason)
		}
		b.day(s, 1)
		if !slices.Contains(b.files(), run.File) {
			t.Errorf("%s: the unproven file was removed", name)
		}
	}
}

// flipByte changes the last bit of the byte at of the file at path.
func flipByte(path string, at int) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	raw[at] ^= 1
	return os.WriteFile(path, raw, 0o600) //nolint:gosec // G703: a file in the test's own directory.
}

// TestBackupDirectoryAwayAtStart guards a whole backup a stop left without
// its record when its directory is away as the server starts, missing or an
// empty mount point: the run waits for it and is recorded whole when it is
// back; past the hour it is recorded interrupted, and its file, once back,
// is untouched.
func TestBackupDirectoryAwayAtStart(t *testing.T) {
	for _, empty := range []bool{false, true} {
		b := newBackupBench(t)
		away := b.dir + "-away"
		unmount := func() {
			t.Helper()
			if err := os.Rename(b.dir, away); err != nil {
				t.Fatal(err)
			}
			if empty {
				if err := os.Mkdir(b.dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
		}
		mount := func() {
			t.Helper()
			if err := os.RemoveAll(b.dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(away, b.dir); err != nil {
				t.Fatal(err)
			}
		}
		first := b.unrecorded()
		unmount()
		s := b.start()
		b.look(s)
		b.wantStates("away", "running")
		mount()
		b.look(s)
		b.wantStates("back", "whole")

		b.now = b.now.AddDate(0, 0, 1)
		second := b.unrecorded()
		unmount()
		s = b.start()
		b.look(s)
		b.now = b.now.Add(time.Hour)
		b.look(s)
		b.wantStates("away for an hour", "whole interrupted")
		mount()
		b.look(s)
		b.wantFiles("back too late", first.File, second.File)
	}
}
