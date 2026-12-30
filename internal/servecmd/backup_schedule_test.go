// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// backupInstallation is the installation id of the tests' backups.
const backupInstallation = "inst-a"

// backupBench is one installation's scheduled backups under test: a real
// master database, a directory, and a clock the test moves. A server that
// starts again is a new schedule over the same bench (start).
type backupBench struct {
	*testing.T
	store master.Store
	keys  *secret.Keys
	// dir is backup.directory.
	dir string
	now time.Time
	seq int
}

// newBackupBench makes a bench with a backup every day at 02:00 UTC, its
// clock at 03:00.
func newBackupBench(t *testing.T) *backupBench {
	t.Helper()
	base := t.TempDir()
	b := &backupBench{T: t, store: openBenchMaster(t, base), keys: testkit.InstallationKeys(t), dir: filepath.Join(base, "backups"),
		now: time.Date(2026, 5, 10, 3, 0, 0, 0, time.UTC)}
	for name, value := range map[string]string{"backup.directory": b.dir, "backup.interval": "1d"} {
		b.set(name, value)
	}
	return b
}

// openBenchMaster opens the master database in base, made when it is not
// there.
func openBenchMaster(t *testing.T, base string) master.Store {
	t.Helper()
	m, err := driver.OpenMaster(context.Background(), driver.SQLiteScheme+filepath.Join(base, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// id returns a new id.
func (b *backupBench) id() string {
	b.seq++
	return fmt.Sprintf("e%d-%d", os.Getpid(), b.seq)
}

// set sets an installation setting.
func (b *backupBench) set(name, value string) {
	b.Helper()
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.SetSetting(context.Background(), name, value, e, master.LocalOperator()); err != nil {
		b.Fatal(err)
	}
}

// start returns the schedule of a server that starts now.
func (b *backupBench) start() *backupSchedule {
	return &backupSchedule{master: b.store, values: settingvalue.Reader{Master: b.store}, log: slog.New(slog.DiscardHandler),
		now: func() time.Time { return b.now }, newID: b.id,
		maker: backup.Maker{Installation: backupInstallation, Keys: b.keys, Master: b.store.(snapshot.Database), Slot: &backup.Slot{},
			Tenants:     func(context.Context) ([]backup.Database, error) { return nil, nil },
			MaxDuration: func(context.Context) (time.Duration, error) { return time.Minute, nil },
			Now:         func() time.Time { return b.now }}}
}

// look makes s look once.
func (b *backupBench) look(s *backupSchedule) {
	b.Helper()
	if err := s.look(context.Background()); err != nil {
		b.Errorf("a look at %v: %v", b.now, err)
	}
}

// day makes s look at the same time days days later.
func (b *backupBench) day(s *backupSchedule, days int) {
	b.Helper()
	b.now = b.now.AddDate(0, 0, days)
	b.look(s)
}

// runs returns every run, the first begun first.
func (b *backupBench) runs() []master.BackupRun {
	b.Helper()
	runs, next, err := b.store.ListBackupRuns(context.Background(), master.BackupRunFilter{}, master.Page{Limit: 1000})
	if err != nil || next != "" {
		b.Fatal(err, next)
	}
	slices.Reverse(runs)
	return runs
}

// states returns the state of every run, the first begun first.
func (b *backupBench) states() string {
	b.Helper()
	var out []string
	for _, r := range b.runs() {
		out = append(out, string(r.State))
	}
	return strings.Join(out, " ")
}

// files returns the names in the backup directory, sorted.
func (b *backupBench) files() []string {
	b.Helper()
	entries, err := os.ReadDir(b.dir)
	if err != nil && !os.IsNotExist(err) {
		b.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// wantStates and wantFiles fail unless the runs' states and the
// directory's names are those given.
func (b *backupBench) wantStates(what, want string) {
	b.Helper()
	if got := b.states(); got != want {
		b.Errorf("%s: the runs are %q, want %q", what, got, want)
	}
}

func (b *backupBench) wantFiles(what string, want ...string) {
	b.Helper()
	slices.Sort(want)
	if got := b.files(); !slices.Equal(got, want) {
		b.Errorf("%s: the directory holds %q, want %q", what, got, want)
	}
}

// entries returns the audit entries of method, the newest first.
func (b *backupBench) entries(method string) []master.AuditEntry {
	b.Helper()
	out, _, err := b.store.ListAudit(context.Background(), master.AuditFilter{Method: method}, master.Page{Limit: 1000})
	if err != nil {
		b.Fatal(err)
	}
	return out
}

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

// write writes a file in the backup directory.
func (b *backupBench) write(name, text string) {
	b.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(text), 0o600); err != nil {
		b.Fatal(err)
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

// damage changes one byte in the middle of the file name in dir.
func damage(t *testing.T, dir *os.Root, name string) {
	t.Helper()
	f, err := dir.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	one := make([]byte, 1)
	if _, err := f.ReadAt(one, info.Size()/2); err != nil {
		t.Fatal(err)
	}
	one[0] ^= 1
	if _, err := f.WriteAt(one, info.Size()/2); err != nil {
		t.Fatal(err)
	}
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

// crashEnv holds, in the child process TestBackupCrash starts, the directory
// of the bench it crashes in.
const crashEnv = "NOPACS_SERVECMD_BACKUP_CRASH"

// TestBackupCrash guards what a crash leaves: a server killed when a backup
// is written and not yet proven leaves no file under a final name; the next
// start records the run interrupted, counts it, removes the unfinished file
// and does not run its slot again; the next slot is made.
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
	b.day(s, 1)
	b.wantStates("the next day", "interrupted whole")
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
