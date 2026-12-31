// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestScheduledBackupIsWholeAndPrivate guards one scheduled backup end to
// end: a file under a name with the installation and the time, for its owner
// alone, in a directory made for its owner alone, that verifies with the key
// file; a run recorded whole with its size and digest; two audit entries, in
// which no path of the server is; and the last backup's metric.
func TestScheduledBackupIsWholeAndPrivate(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	b.look(s)
	const name = "nopacs-inst-a-20260510T030000Z.backup"
	b.wantFiles("one backup", name)
	run := b.runs()[0]
	if run.State != master.BackupWhole || run.ID != "backup-20260510T020000Z" || run.File != name || !run.Slot.Equal(b.now.Add(-time.Hour)) {
		t.Errorf("the run is %+v", run)
	}
	f, err := os.Open(filepath.Join(b.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() != run.Size {
		t.Errorf("the file is %d bytes, %v; the run says %d", info.Size(), err, run.Size)
	}
	if v, err := backup.Verify(f, b.keys); err != nil || v.Header.Installation != backupInstallation {
		t.Errorf("the file verifies as %+v, %v", v.Header, err)
	}
	if di, err := os.Stat(b.dir); runtime.GOOS != "windows" && (err != nil || di.Mode().Perm() != 0o700 || info.Mode().Perm() != 0o600) {
		t.Errorf("the directory is %v and the file %v, want both their owner's alone", di.Mode(), info.Mode())
	}
	entries := b.entries(backupScheduleMethod)
	if len(entries) != 2 {
		t.Fatalf("%d audit entries, want one that opens and one that ends", len(entries))
	}
	for _, e := range entries {
		if e.Object != run.ID || e.Outcome != master.OutcomeDone || e.Details["file"] != name || strings.Contains(fmt.Sprint(e), b.dir) {
			t.Errorf("an entry of the backup: %+v", e)
		}
	}
	w := &backupWatch{master: b.store, log: s.log, now: s.now}
	if err := w.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g := w.gauges()[0]; g.Empty || g.Value != float64(b.now.Unix()) {
		t.Errorf("the last backup's metric is %+v, want %d", g, b.now.Unix())
	}
}

// TestBackupSlotRunsOnceAcrossARestart guards a slot run once: no look
// after it, by the same server or by one started again the same day, makes
// another, and the next day's is made.
func TestBackupSlotRunsOnceAcrossARestart(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	b.look(s)
	b.now = b.now.Add(time.Hour)
	b.look(s)
	again := b.start()
	b.look(again)
	b.wantStates("after a restart on the same day", "whole")
	if n := len(b.files()); n != 1 {
		t.Errorf("%d files, want 1", n)
	}
	b.day(again, 1)
	b.wantStates("the next day", "whole whole")
}

// TestMissedBackupRunsOnceAtStart guards the slots missed while the server
// was down: one backup is made at the start, for the latest of them, and not
// one for each.
func TestMissedBackupRunsOnceAtStart(t *testing.T) {
	b := newBackupBench(t)
	b.look(b.start())
	b.now = b.now.AddDate(0, 0, 5)
	s := b.start()
	for range 6 {
		b.look(s)
		b.now = b.now.Add(time.Minute)
	}
	b.wantStates("five days later", "whole whole")
	if id := b.runs()[1].ID; id != "backup-20260515T020000Z" {
		t.Errorf("the backup made is of %s, want the latest slot missed", id)
	}
}

// TestBackupsAfterAClockSetBack guards a clock moved back: a slot already
// run is not run again, one run made while the clock stood far ahead does
// not hold the days before it back, and the backups go by the order they
// were made in, so the newest is not taken for the oldest and removed.
func TestBackupsAfterAClockSetBack(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	b.now = b.now.Add(-30 * time.Minute)
	b.look(s)
	b.now = b.now.Add(-24 * time.Hour)
	b.look(s)
	made := b.runs()
	if len(made) != 2 || made[1].ID != "backup-20260509T020000Z" {
		t.Fatalf("after a day back the runs are %+v, want the day before's made and nothing twice", made)
	}
	b.wantFiles("the one made last is kept", made[1].File)

	b = newBackupBench(t)
	s = b.start()
	b.now = b.now.AddDate(10, 0, 0)
	b.look(s)
	b.now = b.now.AddDate(-10, 0, 0)
	b.look(s)
	b.day(s, 1)
	b.wantStates("a clock once ten years ahead", "whole whole whole")
}

// TestDamagedBackupIsNotKept guards the reading back: a backup whose bytes
// are not what was written, by one bit or by its end cut off, is recorded
// failed with its reason, counted, leaves no file, and the older ones stay,
// past backup.keep too.
func TestDamagedBackupIsNotKept(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	b.look(s)
	b.day(s, 1)
	b.set("backup.keep", "1")
	older := b.files()
	harm := []func(dir *os.Root, partial string){
		func(dir *os.Root, partial string) { damage(t, dir, partial) },
		func(dir *os.Root, partial string) {
			info, err := dir.Stat(partial)
			if err == nil {
				err = os.Truncate(filepath.Join(b.dir, partial), info.Size()-1)
			}
			if err != nil {
				t.Error(err)
			}
		},
	}
	for i, h := range harm {
		s.written = h
		b.day(s, 1)
		runs := b.runs()
		if last := runs[len(runs)-1]; last.State != master.BackupFailed || last.Reason == "" || last.Reason == "internal error" {
			t.Errorf("harm %d: the run is %+v", i, last)
		}
		b.wantFiles("a damaged backup", older...)
		if n := s.counters()[0].Value; n != uint64(i+1) {
			t.Errorf("harm %d: %d failures counted", i, n)
		}
	}
	if e := b.entries(backupScheduleMethod)[0]; e.Outcome != master.OutcomeFailed || e.Details["ended"] != "failed" || e.Reason == "" {
		t.Errorf("the entry that ends a damaged backup: %+v", e)
	}
}

// TestBackupWaitsForAnother guards the server's one place for a backup or an
// export: a slot due while it is held makes nothing and fails nothing, for
// however long, and is made once it is free; and while the scheduled backup
// is written another is refused, and no longer while it is proven.
func TestBackupWaitsForAnother(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	if err := s.maker.Slot.TakeExport("lab1"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		b.look(s)
		b.now = b.now.Add(time.Hour)
	}
	b.wantStates("while an export runs", "")
	s.maker.Slot.EndExport()
	s.maker.Tenants = func(context.Context) ([]backup.Database, error) {
		if err := s.maker.Slot.TakeBackup(); err != backup.ErrOneAtATime { //nolint:errorlint // The very value is what a caller compares.
			t.Errorf("a backup asked while the scheduled one is made: %v", err)
		}
		return nil, nil
	}
	s.written = func(*os.Root, string) {
		if err := s.maker.Slot.TakeBackup(); err != nil {
			t.Errorf("a backup asked while the scheduled one is proven: %v", err)
		}
		s.maker.Slot.EndBackup()
	}
	b.look(s)
	b.wantStates("once it is free", "whole")
	if n := s.counters()[0].Value; n != 0 {
		t.Errorf("%d failures counted, want none", n)
	}
}

// TestBackupThatCannotBegin guards a backup held up by what passes by
// itself: it is tried again for an hour, made when the cause is gone, and
// recorded failed, with the cause, only past the hour; and a directory that
// has come to lie in the server's own is one such cause.
func TestBackupThatCannotBegin(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	away := fault.New(fault.Unavailable, "the tenant lab1 is upgrading")
	s.maker.Tenants = func(context.Context) ([]backup.Database, error) { return nil, away }
	b.look(s)
	b.now = b.now.Add(59 * time.Minute)
	b.look(s)
	b.wantStates("within the hour", "")
	b.now = b.now.Add(time.Minute)
	b.look(s)
	b.wantStates("past the hour", "failed")
	if r := b.runs()[0]; r.Reason != "the tenant lab1 is upgrading" {
		t.Errorf("the reason is %q", r.Reason)
	}
	s.guarded = []string{filepath.Dir(b.dir)}
	b.now = b.now.AddDate(0, 0, 1)
	b.look(s)
	b.now = b.now.Add(time.Hour)
	b.look(s)
	b.wantStates("in the server's own directory", "failed failed")
	if r := b.runs()[1]; strings.Contains(r.Reason, b.dir) || !strings.Contains(r.Reason, "backup.directory") {
		t.Errorf("the reason is %q, want the setting named and no path", r.Reason)
	}
	b.wantFiles("nothing begun")
}

// TestStopInterruptsABackup guards a stop in the middle of a backup: Stop
// waits for it to be recorded interrupted, and it leaves no file; and a
// server that never started stops at once.
func TestStopInterruptsABackup(t *testing.T) {
	b := newBackupBench(t)
	if err := b.start().Stop(context.Background()); err != nil {
		t.Error(err)
	}
	s := b.start()
	reached := make(chan struct{})
	s.written = func(*os.Root, string) {
		// The first thing Stop does, done here so that it falls in the
		// middle of the backup.
		s.cancel()
		close(reached)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("no backup was made")
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	b.wantStates("after a stop", "interrupted")
	b.wantFiles("after a stop")
}

// TestNoBackupUntilAsked guards the default: with backup.interval 0 nothing
// is made, whatever the directory.
func TestNoBackupUntilAsked(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.interval", "0")
	s := b.start()
	b.look(s)
	b.day(s, 30)
	b.wantStates("never", "")
	b.wantFiles("never")
}

// TestFailedBackupIsTriedAgain guards one failure's cost: a slot whose
// backup failed or was interrupted is tried again an hour after each end, by
// a server started since too, four times in all and never after a whole one;
// each try is a run of its own; and once the next slot is due that one is
// made, not another try.
func TestFailedBackupIsTriedAgain(t *testing.T) {
	b := newBackupBench(t)
	spoil := func(dir *os.Root, partial string) { damage(b.T, dir, partial) }
	for range 44 {
		s := b.start()
		s.written = spoil
		b.look(s)
		b.now = b.now.Add(30 * time.Minute)
	}
	b.wantStates("a day of failures", "failed failed failed failed")
	runs := b.runs()
	for i, want := range []string{"backup-20260510T020000Z", "backup-20260510T020000Z-2", "backup-20260510T020000Z-3", "backup-20260510T020000Z-4"} {
		if runs[i].ID != want {
			t.Errorf("run %d is %s, want %s", i, runs[i].ID, want)
		}
		if i > 0 && runs[i].Started.Sub(runs[i-1].Ended) < time.Hour {
			t.Errorf("run %d began %v after the one before", i, runs[i].Started.Sub(runs[i-1].Ended))
		}
	}

	b = newBackupBench(t)
	s := b.start()
	s.written = spoil
	b.look(s)
	b.now = b.now.Add(59 * time.Minute)
	s.written = nil
	b.look(s)
	b.wantStates("within the hour", "failed")
	b.now = b.now.Add(time.Minute)
	for range 20 {
		b.look(s)
		b.now = b.now.Add(time.Hour)
	}
	b.wantStates("tried again whole", "failed whole")

	b = newBackupBench(t)
	b.now = time.Date(2026, 5, 10, 1, 30, 0, 0, time.UTC)
	s = b.start()
	s.written = spoil
	b.look(s)
	s.written = nil
	b.now = b.now.Add(61 * time.Minute)
	b.look(s)
	b.look(s)
	b.wantStates("the next slot is due", "failed whole")
	if id := b.runs()[1].ID; id != "backup-20260510T020000Z" {
		t.Errorf("the backup made is %s, want the next slot's", id)
	}
}

// TestBackupNeedsRoom guards a full disk: no backup is begun with less free
// space than the last whole one took and the reserve, the reason names what
// to change and no path, and it is made once there is room; before the first
// whole one, the reason speaks of the reserve alone; and a disk whose space
// cannot be told refuses nothing.
func TestBackupNeedsRoom(t *testing.T) {
	b := newBackupBench(t)
	b.set("storage.reserve", "1GiB")
	s := b.start()
	roomy := s.usage
	s.usage = func(context.Context, string) (blob.Usage, error) {
		return blob.Usage{Known: true, Total: 1 << 40, Free: 1<<30 - 1}, nil
	}
	if err := s.checkRoom(context.Background(), directoryTarget{path: b.dir}.disk()); fault.KindOf(err) != fault.Exhausted ||
		strings.Contains(err.Error(), "last whole") || !strings.Contains(err.Error(), "storage.reserve") {
		t.Errorf("no room for the first backup: %v", err)
	}
	s.usage = roomy
	b.look(s)
	size := b.runs()[0].Size
	free, known := int64(1<<30)+size-1, true
	s.usage = func(context.Context, string) (blob.Usage, error) {
		return blob.Usage{Known: known, Total: 1 << 40, Free: free}, nil
	}
	b.day(s, 1)
	b.wantStates("one byte short", "whole")
	b.now = b.now.Add(time.Hour)
	b.look(s)
	b.wantStates("one byte short for an hour", "whole failed")
	reason := b.runs()[1].Reason
	for _, want := range []string{"storage.reserve", "backup.keep", "bytes free"} {
		if !strings.Contains(reason, want) || strings.Contains(reason, b.dir) {
			t.Errorf("the reason is %q, want %q in it and no path", reason, want)
		}
	}
	if n := len(b.files()); n != 1 {
		t.Errorf("%d files, want the first backup alone", n)
	}
	free++
	b.now = b.now.Add(time.Hour)
	b.look(s)
	b.wantStates("room again", "whole failed whole")
	free, known = 0, false
	b.day(s, 1)
	b.wantStates("space not known", "whole failed whole whole")
}

// TestWaitingIsNotFailing guards the hour a backup may not begin: the time
// another backup or an export runs is not of it.
func TestWaitingIsNotFailing(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	failWith(s, fault.New(fault.Unavailable, "the tenant lab1 is upgrading"))
	b.look(s)
	b.now = b.now.Add(50 * time.Minute)
	if err := s.maker.Slot.TakeExport("lab1"); err != nil {
		t.Fatal(err)
	}
	b.look(s)
	s.maker.Slot.EndExport()
	b.now = b.now.Add(20 * time.Minute)
	b.look(s)
	b.wantStates("twenty minutes after an export", "")
	b.now = b.now.Add(40 * time.Minute)
	b.look(s)
	b.wantStates("an hour after it", "failed")
}

// TestBackupPastItsLimit guards the reason of a backup backup.max-duration
// stopped: it names the setting and what to do for a backup nobody asked
// for, not a broken write.
func TestBackupPastItsLimit(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	s.maker.MaxDuration = func(context.Context) (time.Duration, error) { return time.Millisecond, nil }
	s.maker.Tenants = func(ctx context.Context) ([]backup.Database, error) {
		<-ctx.Done()
		return nil, nil
	}
	b.look(s)
	b.wantStates("past the limit", "failed")
	if r := b.runs()[0].Reason; !strings.Contains(r, "backup.max-duration") || !strings.Contains(r, "faster disk") {
		t.Errorf("the reason is %q", r)
	}
}

// TestBackupDirectoryIsCheckedAgain guards the roots as they are when a
// backup begins: one that has come to hold the backup directory, a storage's
// or an import's, stops it, whatever let the setting through.
func TestBackupDirectoryIsCheckedAgain(t *testing.T) {
	for setting, what := range map[string]string{"storage.directory-roots": "the storage root fast", "import.roots": "the import root fast"} {
		b := newBackupBench(t)
		b.set(setting, "fast="+filepath.Dir(b.dir))
		s := b.start()
		b.look(s)
		b.now = b.now.Add(time.Hour)
		b.look(s)
		b.wantStates(setting, "failed")
		b.wantFiles(setting)
		if r := b.runs()[0].Reason; !strings.Contains(r, what) {
			t.Errorf("%s: the reason is %q, want %q in it", setting, r, what)
		}
	}
}

// TestRestoreSaysHowToScheduleAgain guards the last lines of a restore or a
// reconcile that leaves the installation without backups of its own: the
// commands that set the place and the interval it took again, a day and any
// directory when an earlier run took them, and nothing where none was set.
func TestRestoreSaysHowToScheduleAgain(t *testing.T) {
	for _, c := range []struct {
		was  backup.BackupsStopped
		want string
	}{
		{backup.BackupsStopped{Interval: "7d", Directory: "/srv/my backups"},
			"  nopacs setting set backup.directory '/srv/my backups'\n  nopacs setting set backup.interval 7d\n"},
		{backup.BackupsStopped{Interval: "0"}, "\n  nopacs setting set backup.interval 1d\n"},
		{backup.BackupsStopped{}, ""},
	} {
		var out bytes.Buffer
		if err := printRestore(Options{Stdout: &out}, "dir", backup.Report{Installation: "a", BackupsStopped: c.was}, nil); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.Contains(got, c.want) || strings.Contains(got, "backup.interval") != (c.want != "") {
			t.Errorf("%+v, want %q:\n%s", c.was, c.want, got)
		}
	}
}
