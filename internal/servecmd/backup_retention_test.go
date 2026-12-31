// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestBackupRetention guards what is removed: after a whole backup, the
// oldest past backup.keep, each with its audit entry; and nothing else in
// the directory, whatever it is named: another installation's backup, a
// person's file, a file under a name of this installation's no run is
// recorded for, and one that replaced a backup of the record.
func TestBackupRetention(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "2")
	s := b.start()
	b.look(s)
	foreign := []string{"nopacs-inst-b-20260101T020000Z.backup", "nopacs-inst-a-20260101T020000Z.backup", "notes.txt", ".nopacs-inst-b-20260101T020000Z.backup.partial"}
	for _, name := range foreign {
		b.write(name, "not this one's")
	}
	replaced := b.runs()[0].File
	b.write(replaced, "a person's")
	for range 4 {
		b.day(s, 1)
	}
	runs := b.runs()
	b.wantFiles("five backups, two kept", append(foreign, replaced, runs[3].File, runs[4].File)...)
	for i, r := range runs {
		if gone := !r.Removed.IsZero(); gone != (i == 1 || i == 2) {
			t.Errorf("run %d is recorded removed: %v", i, gone)
		}
	}
	removals := b.entries(backupRemoveMethod)
	if len(removals) != 2 || removals[0].Object != runs[2].ID || removals[1].Object != runs[1].ID {
		t.Errorf("the removals' entries are %+v", removals)
	}
}

// TestNewestBackupIsNeverRemoved guards the newest whole backup, with the
// fewest kept, over days on which every later one fails: the failures remove
// nothing, and the next whole one takes its place only once it is there.
func TestNewestBackupIsNeverRemoved(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	first := b.runs()[0].File
	s.written = func(dir *os.Root, partial string) { damage(b.T, dir, partial) }
	for range 3 {
		b.day(s, 1)
		b.wantFiles("a backup that failed", first)
	}
	s.written = func(*os.Root, string) {
		if !slices.Contains(b.files(), first) {
			t.Error("the older backup was removed before the newer one was whole")
		}
	}
	b.day(s, 1)
	b.wantStates("after three failures", "whole failed failed failed whole")
	b.wantFiles("the newer one is whole", b.runs()[4].File)
}

// TestRetentionStaysInItsDirectory guards the files of another directory: a
// person who copies the backups to a new disk and names it keeps the copies,
// which no run of that directory is recorded for though each has the name and
// the size of one that is, and the ones in the old directory.
func TestRetentionStaysInItsDirectory(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	b.look(s)
	b.day(s, 1)
	b.set("backup.keep", "1")
	old, copies := b.dir, b.files()
	b.dir = old + "-new"
	if err := os.CopyFS(b.dir, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	b.set("backup.directory", b.dir)
	b.day(s, 1)
	b.wantFiles("the new directory", append(copies, b.runs()[2].File)...)
	b.dir = old
	b.wantFiles("the old directory", copies...)
}

// TestMissingBackup guards a backup whose file is gone from the directory:
// it is recorded missing only once as many newer ones as are kept are there,
// so a file away for a while is not written off early; one that is there
// again counts again, says so in the audit log, and is removed when it is
// past backup.keep; and one the server removed that a person put back stays.
func TestMissingBackup(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "2")
	s := b.start()
	b.look(s)
	first := b.runs()[0]
	kept := b.read(first.File)
	gone := func() bool { return !b.runs()[0].Removed.IsZero() }
	if err := os.Remove(filepath.Join(b.dir, first.File)); err != nil {
		t.Fatal(err)
	}
	b.day(s, 1)
	if gone() {
		t.Error("recorded missing with one newer backup there and two kept")
	}
	b.day(s, 1)
	if r := b.runs()[0]; !gone() || !r.Missing {
		t.Errorf("with two newer ones there the run is %+v, want it recorded missing", r)
	}
	b.write(first.File, kept)
	b.set("backup.keep", "10")
	b.day(s, 1)
	if r := b.runs()[0]; gone() || r.Missing {
		t.Errorf("with its file there again the run is %+v", r)
	}
	if e := b.entries(backupFoundMethod); len(e) != 1 || e[0].Object != first.ID {
		t.Errorf("the entries of a backup found again are %+v", e)
	}
	b.set("backup.keep", "1")
	b.day(s, 1)
	runs := b.runs()
	b.wantFiles("one kept", runs[len(runs)-1].File)
	if r := runs[0]; r.Removed.IsZero() || r.Missing {
		t.Errorf("removed by the server, the run is %+v", r)
	}
	b.write(first.File, kept)
	b.day(s, 1)
	runs = b.runs()
	b.wantFiles("one put back", first.File, runs[len(runs)-1].File)
}
