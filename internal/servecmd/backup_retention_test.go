// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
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

// TestRemovalNotRecorded guards a backup the server removed while the master
// did not answer: its removal is recorded at the next look as the server's
// own and not as a file found gone, so a file a person puts back meanwhile is
// theirs and stays.
func TestRemovalNotRecorded(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	first := b.runs()[0]
	kept := b.read(first.File)
	s.master = &lostAnswers{Store: b.store, failedRemovals: 2}
	b.day(s, 1)
	b.wantFiles("removed", b.runs()[1].File)
	if r := b.runs()[0]; !r.Removed.IsZero() {
		t.Fatalf("the record was made: %+v", r)
	}
	b.write(first.File, kept)
	for range 2 {
		b.now = b.now.Add(time.Minute)
		b.look(s)
	}
	if r := b.runs()[0]; r.Removed.IsZero() || r.Missing {
		t.Errorf("two looks later the run is %+v, want it removed by the server", r)
	}
	for range 2 {
		b.day(s, 1)
	}
	runs := b.runs()
	b.wantFiles("two backups later", first.File, runs[len(runs)-1].File)
	if n := len(s.removedFiles); n != 0 {
		t.Errorf("%d removals still owed", n)
	}
}

// TestRemovalNotRecordedBeforeOneAskedFor guards the same when the next to
// look at the directory is a backup asked for, which waits for no look.
func TestRemovalNotRecordedBeforeOneAskedFor(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "1")
	s := b.askable()
	b.look(s)
	first := b.runs()[0]
	kept := b.read(first.File)
	s.master = &lostAnswers{Store: b.store, failedRemovals: 1}
	b.day(s, 1)
	b.write(first.File, kept)
	b.now = b.now.Add(time.Minute)
	if _, err := b.ask(s); err != nil {
		t.Fatal(err)
	}
	s.asked.wg.Wait()
	runs := b.runs()
	b.wantFiles("after one asked for", first.File, runs[1].File, runs[2].File)
	if r := runs[0]; r.Removed.IsZero() || r.Missing {
		t.Errorf("the run is %+v, want it removed by the server", r)
	}
}

// TestRemovalIsRecordedWhileStopping guards the record of a removal when the
// server is told to stop between the two: it is written all the same.
func TestRemovalIsRecordedWhileStopping(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	b.look(s)
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if !s.removed(stopped, b.runs()[0], false) || b.runs()[0].Removed.IsZero() {
		t.Errorf("the run is %+v, want it recorded removed", b.runs()[0])
	}
}

// TestAnotherFileIsNotRemoved guards a file of a person's under a backup's
// name that has the size on record and not the content: it is left when its
// turn to be removed comes, and the backups that are the server's still are
// removed. A stop while a file is read removes nothing.
func TestAnotherFileIsNotRemoved(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "2")
	s := b.start()
	b.look(s)
	b.day(s, 1)
	other := b.runs()[0].File
	if err := flipByte(filepath.Join(b.dir, other), 40); err != nil {
		t.Fatal(err)
	}
	b.day(s, 1)
	b.day(s, 1)
	runs := b.runs()
	b.wantFiles("four backups, two kept", other, runs[2].File, runs[3].File)
	if r := runs[0]; !r.Removed.IsZero() {
		t.Errorf("the file left is recorded removed: %+v", r)
	}

	dir, err := os.OpenRoot(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if same, err := isRecorded(stopped, directoryTarget{dir: dir}, runs[3]); err == nil || same {
		t.Errorf("a file read while the server stops: %v, %v", same, err)
	}
	if same, err := isRecorded(context.Background(), directoryTarget{dir: dir}, runs[3]); err != nil || !same {
		t.Errorf("the backup recorded: %v, %v", same, err)
	}
}

// TestKindsAreKeptApart guards the schedule's history beside backups asked
// for: several asked for in a row remove the older of their own kind alone,
// the schedule's are removed for the schedule's alone, and the newest of
// either kind stays.
func TestKindsAreKeptApart(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "2")
	s := b.askable()
	b.look(s)
	b.day(s, 1)
	scheduled := b.files()
	var asked []string
	for range 3 {
		b.now = b.now.Add(time.Minute)
		run, err := b.ask(s)
		if err != nil {
			t.Fatal(err)
		}
		s.asked.wg.Wait()
		asked = append(asked, run.File)
	}
	b.wantFiles("three asked for in a row", append(scheduled, asked[1:]...)...)

	b.set("backup.keep", "1")
	b.day(s, 1)
	runs := b.runs()
	b.wantFiles("one kept of each", asked[2], runs[len(runs)-1].File)
	b.day(s, 1)
	runs = b.runs()
	b.wantFiles("the one asked for, days later", asked[2], runs[len(runs)-1].File)
}
