// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"strconv"
	"sync/atomic"
	"time"
	// The zones backup.zone names, for a machine or a container that holds
	// no zone database of its own.
	_ "time/tzdata"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/settingvalue"
)

const (
	// backupScheduleInterval is how often the server looks whether a backup
	// is due: a backup begins within a minute of its time.
	backupScheduleInterval = time.Minute
	// backupGrace is how long a backup that cannot begin (a tenant being
	// upgraded, a database or a disk away) is tried again before it is
	// recorded as failed: longer than a restart or a mount takes, and well
	// within the day before the next one is due.
	backupGrace = time.Hour
	// backupRecordTimeout bounds the record of a run's end, which is
	// written even as the server stops.
	backupRecordTimeout = 10 * time.Second
	// metricBackupFailures is the name of the counter of scheduled backups
	// not made.
	metricBackupFailures = "nopacs_backup_failures_total"
	// backupScheduleMethod is what the audit entries of a scheduled backup
	// name, in place of an API method: the server's own act, on no request.
	backupScheduleMethod = "backup.schedule"
	// backupRemoveMethod is what the audit entry of a scheduled backup's
	// removal names.
	backupRemoveMethod = "backup.remove"
)

// backupSchedule makes the installation's backups by itself, into the
// directory backup.directory names, when backup.interval, backup.time and
// backup.zone have one due (backupPlan). Each is recorded as a run in the
// master database, whose id is made from its slot, so a restart neither
// makes a slot's backup twice nor forgets one.
//
// A backup is written by the one maker the API's backups take too
// (backup.Maker), under a partial name; synced, read back whole and proven
// (proveBackup); and only then given its final name and recorded whole. So
// whatever lies under a final name was whole, and one that was not leaves
// the older ones as they are: they are removed, past backup.keep, only
// after a newer one was recorded whole (backup_retention.go).
//
// While another backup or an export runs, it waits and looks again at the
// next look: a backup that must wait has not failed. A runner: Start begins
// its looks, Stop ends them and the backup being made, which is recorded
// interrupted.
type backupSchedule struct {
	master master.Store
	values settingvalue.Reader
	// maker makes the backup, sharing the server's one place for a backup
	// with the API.
	maker backup.Maker
	// guarded are the server's own directories the backups may not lie in
	// (place.CheckBackupDirectory).
	guarded []string
	log     *slog.Logger
	now     func() time.Time
	newID   func() string
	// interval is how often it looks; 0 is backupScheduleInterval.
	interval time.Duration

	// failures counts the runs that ended failed or interrupted.
	failures atomic.Uint64
	// settled is set once no run a stop left running is on record: a run is
	// begun only then. Only the runner's goroutine uses it, as the two
	// below.
	settled bool
	// waiting is the slot a backup could not begin for, and since when.
	waiting      time.Time
	waitingSince time.Time

	// written, when set, is called with the directory and the partial name
	// once a backup is written and synced, before it is read back, so a
	// test can damage it or stop the server there.
	written func(dir *os.Root, partial string)

	cancel context.CancelFunc
	done   chan struct{}
}

// Start begins looking and returns at once: a backup missed while the server
// was down is made once the server serves, not before.
func (s *backupSchedule) Start(ctx context.Context) error {
	ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		every := s.interval
		if every == 0 {
			every = backupScheduleInterval
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			if err := s.look(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("backups: whether a backup is due could not be looked up; it is looked up again", "kind", fault.KindOf(err).String(),
					"reason", fault.Message(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Stop ends the looks and the backup being made, and waits for it to be
// recorded.
func (s *backupSchedule) Stop(ctx context.Context) error {
	if s.cancel == nil {
		return nil
	}
	s.cancel()
	select {
	case <-s.done:
	case <-ctx.Done():
	}
	return nil
}

// look settles what a stop left and makes the backup that is due now, if
// one is.
func (s *backupSchedule) look(ctx context.Context) error {
	if !s.settled {
		if err := s.settle(ctx); err != nil {
			return err
		}
		s.settled = true
	}
	slot, err := s.dueNow(ctx)
	if err != nil || slot.IsZero() {
		return err
	}
	return s.make(ctx, slot)
}

// dueNow returns the slot a backup is due for, zero when none is.
func (s *backupSchedule) dueNow(ctx context.Context) (time.Time, error) {
	plan := backupPlan{}
	var err error
	if plan.days, err = s.values.BackupInterval(ctx); err != nil || plan.days == 0 {
		return time.Time{}, err
	}
	if plan.at, err = s.values.BackupTime(ctx); err != nil {
		return time.Time{}, err
	}
	if plan.zone, err = s.values.BackupZone(ctx); err != nil {
		return time.Time{}, err
	}
	now := s.now()
	last, err := s.master.LastScheduledBackup(ctx, now)
	if err != nil && fault.KindOf(err) != fault.NotFound {
		return time.Time{}, err
	}
	return plan.due(now, last.Slot), nil
}

// backupRunID is the id of the run of a slot: one slot, one id, whatever
// server run it is computed in.
func backupRunID(slot time.Time) string { return "backup-" + slot.UTC().Format(backupStamp) }

// make makes the backup due at slot. An error is one nothing is recorded
// for: the next look tries again.
func (s *backupSchedule) make(ctx context.Context, slot time.Time) error {
	if !s.waiting.Equal(slot) {
		s.waiting, s.waitingSince = slot, s.now()
	}
	path, err := s.values.BackupDirectory(ctx)
	if err != nil {
		return err
	}
	if path == "" {
		return fault.New(fault.Precondition, settings.BackupDirectory+" names no directory, so no backup is made")
	}
	started := s.now()
	run := master.BackupRun{ID: backupRunID(slot), Slot: slot, Started: started, Directory: path, File: s.names().file(started)}
	dir, err := s.openDirectory(ctx, path)
	if err != nil {
		return s.notBegun(ctx, run, err)
	}
	defer func() { _ = dir.Close() }()
	session, err := s.maker.Begin(ctx)
	if err != nil {
		return s.notBegun(ctx, run, err)
	}
	defer session.End()
	held := backup.TenantDetails(session.Tenants())
	if err := s.begin(ctx, run, held); err != nil {
		return err
	}
	proven, err := s.produce(ctx, session, dir, run.File)
	if whole := s.finish(ctx, run, held, proven, err); whole {
		s.retain(ctx, dir, path)
	}
	return nil
}

// names are the names of this installation's backups.
func (s *backupSchedule) names() backupNames { return backupNames{installation: s.maker.Installation} }

// notBegun handles a backup that could not begin for err: it is tried again
// at the next look, for ever while another backup or an export runs, and
// otherwise until backupGrace has passed since its first try, when it is
// recorded failed.
func (s *backupSchedule) notBegun(ctx context.Context, run master.BackupRun, err error) error {
	if errors.Is(err, backup.ErrOneAtATime) || ctx.Err() != nil {
		s.waitingSince = s.now()
		return nil
	}
	if s.now().Sub(s.waitingSince) < backupGrace {
		s.log.Warn("backups: the backup that is due cannot begin; it is tried again", "backup_run", run.ID, "kind", fault.KindOf(err).String(),
			"reason", fault.Message(err))
		return nil
	}
	if err := s.begin(ctx, run, nil); err != nil {
		return err
	}
	s.finish(ctx, run, nil, provenBackup{}, err)
	return nil
}

// begin records run as running, with the entry that opens it.
func (s *backupSchedule) begin(ctx context.Context, run master.BackupRun, held map[string]string) error {
	err := s.master.BeginBackupRun(ctx, run, s.entry(backupScheduleMethod, run, held, map[string]string{"stream": "opened"}), master.Server())
	if fault.KindOf(err) == fault.Precondition {
		// A run whose end could not be recorded: settled at the next look.
		s.settled = false
	}
	return err
}

// openDirectory returns the directory backups go to, checked as it is now:
// the roots, a link or a mount can have changed since the setting was made.
// It is made, for its owner alone, when only it is missing.
func (s *backupSchedule) openDirectory(ctx context.Context, path string) (*os.Root, error) {
	storage, err := s.values.DirectoryRoots(ctx)
	if err != nil {
		return nil, err
	}
	imports, err := s.values.ImportRoots(ctx)
	if err != nil {
		return nil, err
	}
	if err := place.CheckBackupDirectory(path, storage, imports, s.guarded); err != nil {
		return nil, fault.Wrap(fault.Precondition, err, "the directory "+settings.BackupDirectory+" names "+fault.Message(err))
	}
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fault.Wrap(fault.Unavailable, err, "the backup directory cannot be made"+whyFile(err))
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "the backup directory cannot be opened"+whyFile(err))
	}
	return dir, nil
}

// produce writes the backup, proves it and gives it its name. On an error
// nothing of it is left, but for a partial file that could not be removed,
// which the next backup removes.
func (s *backupSchedule) produce(ctx context.Context, session *backup.Session, dir *os.Root, file string) (proven provenBackup, err error) {
	if err := s.names().removePartials(dir); err != nil {
		return provenBackup{}, err
	}
	partial := s.names().partial(file)
	defer func() {
		if err != nil {
			if rerr := dir.Remove(partial); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				s.log.Warn("backups: an unfinished backup's file could not be removed; the next backup removes it", "reason", "it cannot be removed"+whyFile(rerr))
			}
		}
	}()
	sum, err := writePartial(dir, partial, func(out io.Writer) (backup.Summary, error) { return session.Write(session.Context(), out) })
	if err != nil {
		if session.PastLimit() != nil {
			return provenBackup{}, errScheduledPastLimit
		}
		return provenBackup{}, err
	}
	// Nothing more is read of the databases: another backup may run, and
	// the audit logs be sealed, while this one is proven.
	session.End()
	if s.written != nil {
		s.written(dir, partial)
	}
	if proven, err = proveBackup(ctx, dir, partial, s.maker.Installation, s.maker.Keys); err != nil {
		return provenBackup{}, err
	}
	if err := proven.same(sum); err != nil {
		return provenBackup{}, err
	}
	return proven, placeBackup(dir, partial, file)
}

// errScheduledPastLimit is the failure of a scheduled backup that ran past
// backup.max-duration.
var errScheduledPastLimit = fault.New(fault.Exhausted, "the backup ran past "+settings.BackupMaxDuration+" and was stopped: raise the setting, or name a faster disk")

// finish records how run ended: whole, or for err failed, or interrupted
// when the server is stopping; it reports whether the run is on record as
// whole. A record that cannot be written leaves the run running, and the
// next look settles it from what is on the disk.
func (s *backupSchedule) finish(ctx context.Context, run master.BackupRun, held map[string]string, proven provenBackup, err error) bool {
	end := master.BackupRunEnd{State: master.BackupWhole, Time: s.now(), Size: proven.size, SHA256: proven.sha256}
	switch {
	case err != nil && ctx.Err() != nil:
		end = master.BackupRunEnd{State: master.BackupInterrupted, Time: s.now(), Reason: "the server stopped before the backup was whole"}
	case err != nil:
		end = master.BackupRunEnd{State: master.BackupFailed, Time: s.now(), Reason: clipReason(fault.Message(err))}
	}
	if rerr := s.end(ctx, run, held, end); rerr != nil {
		s.settled = false
		s.log.Error("backups: how a backup ended could not be recorded; it is settled at the next look", "backup_run", run.ID, "reason", fault.Message(rerr))
		return false
	}
	return err == nil
}

// end records the end of run with the entry that ends it, and says so in the
// log, even while the server stops.
func (s *backupSchedule) end(ctx context.Context, run master.BackupRun, held map[string]string, end master.BackupRunEnd) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backupRecordTimeout)
	defer cancel()
	details := map[string]string{"stream": "ended", "ended": string(end.State)}
	if end.State == master.BackupWhole {
		details["size_bytes"], details["sha256"] = strconv.FormatInt(end.Size, 10), hex.EncodeToString(end.SHA256)
	}
	entry := s.entry(backupScheduleMethod, run, held, details)
	if end.State != master.BackupWhole {
		entry.Outcome, entry.Reason = master.OutcomeFailed, end.Reason
	}
	if err := s.master.EndBackupRun(ctx, run.ID, end, entry); err != nil {
		return err
	}
	if end.State == master.BackupWhole {
		s.log.Info("backups: a backup was made and proven whole", "backup_run", run.ID, "backup_file", run.File, "bytes", end.Size)
		return nil
	}
	s.failures.Add(1)
	s.log.Error("backups: the backup that was due was not made; the next is made at its time", "backup_run", run.ID, "state", string(end.State), "reason", end.Reason)
	return nil
}

// entry returns an audit entry of the server's own act on run, with the
// details given. The directory is never in it: a path of the server's disks
// has no place in a log that is exported.
func (s *backupSchedule) entry(method string, run master.BackupRun, details ...map[string]string) master.AuditEntry {
	all := map[string]string{"file": run.File}
	if !run.Slot.IsZero() {
		all["slot"] = run.Slot.UTC().Format(time.RFC3339)
	}
	for _, d := range details {
		maps.Copy(all, d)
	}
	return master.AuditEntry{ID: s.newID(), Time: s.now(), Method: method, Object: run.ID, Outcome: master.OutcomeDone, Details: all}
}

// clipReason cuts a reason to what a run's record and an audit entry hold.
func clipReason(reason string) string {
	if len(reason) <= master.MaxBackupReasonLength {
		return reason
	}
	cut := master.MaxBackupReasonLength
	for cut > 0 && reason[cut]&0xC0 == 0x80 {
		cut-- // not inside a character
	}
	return reason[:cut]
}

// counters returns the count of scheduled backups not made.
func (s *backupSchedule) counters() []obs.Counter {
	return []obs.Counter{{Name: metricBackupFailures, Value: s.failures.Load(),
		Help: "Scheduled backups that were not made since the server started: failed, not whole when read back, or interrupted by a stop, the one a stop before this start left unfinished among them. Alert on any increase."}}
}
