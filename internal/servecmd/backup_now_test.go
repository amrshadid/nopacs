// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// askable returns a schedule that backups may be asked of, as one the server
// has started, without its looks.
func (b *backupBench) askable() *backupSchedule {
	b.Helper()
	s := b.start()
	s.asked.open(context.Background())
	b.Cleanup(s.asked.closeAndWait)
	return s
}

// ask asks s for a backup, as an administrator's request does.
func (b *backupBench) ask(s *backupSchedule) (master.BackupRun, error) {
	b.Helper()
	return s.StartBackup(context.Background(), master.LocalOperator(), func(run string, details map[string]string) master.AuditEntry {
		return master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Object: run, Outcome: master.OutcomeDone, Details: details}
	})
}

// TestBackupAskedTakesNoSlot guards the schedule beside a backup asked for:
// one made after a slot's time, before the schedule looked, does not stand
// for it, and the schedule's is made all the same.
func TestBackupAskedTakesNoSlot(t *testing.T) {
	b := newBackupBench(t)
	s := b.askable()
	run, err := b.ask(s)
	if err != nil {
		t.Fatal(err)
	}
	s.asked.wg.Wait()
	b.wantStates("asked for", "whole")
	if !run.Slot.IsZero() || run.State != master.BackupRunning {
		t.Errorf("the run answered: %+v", run)
	}
	b.now = b.now.Add(time.Minute)
	b.look(s)
	b.wantStates("after the schedule's look", "whole whole")
	if id := b.runs()[1].ID; id != "backup-20260510T020000Z" {
		t.Errorf("the schedule made %s, want its slot's backup", id)
	}
	b.wantFiles("both kept", run.File, b.runs()[1].File)
}

// TestFailedBackupAskedIsNotRetried guards one asked for that fails: the
// failure is counted, and the schedule, whose slot is covered, makes nothing
// in its place.
func TestFailedBackupAskedIsNotRetried(t *testing.T) {
	b := newBackupBench(t)
	s := b.askable()
	b.look(s)
	b.now = b.now.Add(time.Minute)
	s.written = func(dir *os.Root, partial string) { damage(b.T, dir, partial) }
	if _, err := b.ask(s); err != nil {
		t.Fatal(err)
	}
	s.asked.wg.Wait()
	s.written = nil
	for range 5 {
		b.now = b.now.Add(2 * time.Hour)
		b.look(s)
	}
	b.wantStates("hours later", "whole failed")
	if n := s.counters()[0].Value; n != 1 {
		t.Errorf("%d failures counted, want 1", n)
	}
}

// TestOneBackupAskedAtATime guards the server's one backup: while one asked
// for is written, another is refused and the schedule waits without removing
// the unfinished file or settling the run as left by a stop.
func TestOneBackupAskedAtATime(t *testing.T) {
	b := newBackupBench(t)
	s := b.askable()
	reached, release := make(chan struct{}), make(chan struct{})
	// Only the first backup written is held: one that should have been
	// refused runs to its end, and the test fails instead of hanging.
	var held atomic.Bool
	s.written = func(*os.Root, string) {
		if held.CompareAndSwap(false, true) {
			reached <- struct{}{}
			<-release
		}
	}
	run, err := b.ask(s)
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	b.now = b.now.Add(time.Minute)
	if _, err := b.ask(s); err != backup.ErrOneAtATime { //nolint:errorlint // The very value is what a caller compares.
		t.Errorf("a second backup while one is written: %v", err)
	}
	b.look(s)
	b.wantStates("while one is written", "running")
	b.wantFiles("the unfinished file stays", s.names().partial(run.File))
	close(release)
	s.asked.wg.Wait()
	s.written = nil
	b.wantStates("once it ends", "whole")
	b.look(s)
	b.wantStates("the schedule's, once it is free", "whole whole")
}

// TestBackupAskedIsRefused guards what refuses a backup asked for, with
// nothing recorded: no directory, a run a stop left, and a server that is
// stopping.
func TestBackupAskedIsRefused(t *testing.T) {
	b := newBackupBench(t)
	b.set("backup.directory", "")
	s := b.askable()
	if _, err := b.ask(s); fault.KindOf(err) != fault.Precondition {
		t.Errorf("with no directory: %v", err)
	}
	b.wantStates("with no directory", "")

	b.set("backup.directory", b.dir)
	b.set("backup.interval", "0")
	left := master.BackupRun{ID: "backup-left", State: master.BackupRunning, Started: b.now, Directory: b.dir, File: "left.backup"}
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.BeginBackupRun(context.Background(), left, e, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ask(s); fault.KindOf(err) != fault.Precondition {
		t.Errorf("with a run a stop left: %v", err)
	}
	b.wantStates("with a run a stop left", "running")

	s.asked.closeAndWait()
	if _, err := b.ask(s); fault.KindOf(err) != fault.Unavailable {
		t.Errorf("while stopping: %v", err)
	}
}

// TestStopInterruptsABackupAsked guards a stop in the middle of a backup
// asked for: the stop waits for it to be recorded interrupted.
func TestStopInterruptsABackupAsked(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	life, stop := context.WithCancel(context.Background())
	defer stop()
	s.asked.open(life)
	s.written = func(*os.Root, string) { stop() }
	if _, err := b.ask(s); err != nil {
		t.Fatal(err)
	}
	s.asked.closeAndWait()
	b.wantStates("after a stop", "interrupted")
	b.wantFiles("after a stop")
}
