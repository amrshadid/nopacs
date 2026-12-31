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
	"sync"
	"sync/atomic"
	"time"
	// The zones backup.zone names, for a machine or a container that holds
	// no zone database of its own.
	_ "time/tzdata"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/blob"
	blobdir "github.com/amrshadid/nopacs/internal/blob/dir"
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
	// backupTries is how often one slot's backup is tried: once, and three
	// times more, backupRetryAfter after the one before ended, while no
	// later slot is due. One failure must not cost an interval that can be
	// weeks, and a cause that stays is told each time and not each minute.
	backupTries      = 4
	backupRetryAfter = time.Hour
	// backupRecordTimeout bounds the record of a run's end, which is
	// written even as the server stops.
	backupRecordTimeout = 10 * time.Second
	// metricBackupFailures is the name of the counter of backups into the
	// directory not made.
	metricBackupFailures = "nopacs_backup_failures_total"
	// backupScheduleMethod is what the audit entries the server writes of a
	// backup into its directory name, in place of an API method: the server's
	// own act, on no request. A backup asked for is opened by its request's
	// entry and ended by one of these.
	backupScheduleMethod = "backup.schedule"
	// backupRemoveMethod is what the audit entry of a scheduled backup's
	// removal names.
	backupRemoveMethod = "backup.remove"
	// backupFoundMethod is what the audit entry of a backup recorded missing
	// and there again names.
	backupFoundMethod = "backup.found"
)

// backupSchedule makes the installation's backups by itself, into the
// directory backup.directory names, when backup.interval, backup.time and
// backup.zone have one due (backupPlan). Each is recorded as a run in the
// master database, whose id is made from its slot and which try of it this
// is, so a restart neither makes a slot's backup twice nor forgets one. One
// that failed or was interrupted is tried again (backupTries).
//
// A backup is written by the one maker the API's backups take too
// (backup.Maker), under a partial name; synced, read back whole and proven
// (proveBackup); and only then given its final name and recorded whole. So
// whatever lies under a final name was whole, and one that was not leaves
// the older ones as they are: they are removed, past backup.keep, only
// after a newer one was recorded whole (backup_retention.go).
//
// While another backup or an export runs, it waits and looks again at the
// next look: a backup that must wait has not failed. A backup a person asks
// for (backup_now.go) is made by the same steps, one of the two at a time. A
// runner: Start begins its looks, Stop ends them and the backup being made,
// which is recorded interrupted.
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
	// busy is held by whoever writes into the backup directory or judges what
	// lies in it: the schedule while it settles or makes a backup, and a
	// backup asked for until it ends. Without it one would remove the other's
	// unfinished file, or settle as left by a stop a run that is being made.
	busy sync.Mutex
	// asked are the backups asked for.
	asked askedRuns
	// settled is set once no run a stop left running is on record: a backup
	// of the schedule is begun only then. The four below are the runner's
	// goroutine's alone.
	settled atomic.Bool
	// waiting is the run that could not begin, and since when.
	waiting      string
	waitingSince time.Time
	// settling is the run a stop left that could not be settled yet, and
	// since when.
	settling      string
	settlingSince time.Time
	// unrecorded is how a run ended when its record could not be written,
	// nil when none is owed; and removedFiles are the backups, by run id,
	// whose files were removed when that could not be recorded. Both are
	// written at the next look (settle), from memory alone, and used only
	// under busy.
	unrecorded   *unrecordedEnd
	removedFiles map[string]master.BackupRun

	// usage reads the space of the disk a directory is on; nil is
	// diskUsage.
	usage func(ctx context.Context, path string) (blob.Usage, error)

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
	s.asked.open(ctx)
	go func() {
		defer close(s.done)
		// Closed to new backups first, then those being made are waited for.
		defer s.asked.closeAndWait()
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
	if !s.settled.Load() {
		if !s.busy.TryLock() {
			return nil // a backup asked for is being made
		}
		settled, err := s.settle(ctx)
		if err == nil && settled {
			s.settled.Store(true)
		}
		s.busy.Unlock()
		if err != nil || !settled {
			return err
		}
	}
	slot, try, err := s.dueNow(ctx)
	if err != nil || slot.IsZero() {
		return err
	}
	if !s.busy.TryLock() {
		// A backup asked for is being made: the one that is due waits, and
		// waiting is not the failure backupGrace counts.
		s.waitingSince = s.now()
		return nil
	}
	defer s.busy.Unlock()
	return s.make(ctx, slot, try)
}

// dueNow returns the slot a backup is due for, zero when none is, and which
// try of it this is, from 1.
func (s *backupSchedule) dueNow(ctx context.Context) (time.Time, int, error) {
	plan := backupPlan{}
	var err error
	if plan.days, err = s.values.BackupInterval(ctx); err != nil || plan.days == 0 {
		return time.Time{}, 0, err
	}
	if plan.at, err = s.values.BackupTime(ctx); err != nil {
		return time.Time{}, 0, err
	}
	if plan.zone, err = s.values.BackupZone(ctx); err != nil {
		return time.Time{}, 0, err
	}
	now := s.now()
	last, err := s.master.LastScheduledBackup(ctx, now)
	if err != nil && fault.KindOf(err) != fault.NotFound {
		return time.Time{}, 0, err
	}
	if slot := plan.due(now, last.Slot); !slot.IsZero() {
		return slot, 1, nil
	}
	if try := nextTry(last, now); try > 0 {
		return last.Slot, try, nil
	}
	return time.Time{}, 0, nil
}

// nextTry returns which try of its slot is due after last, the last run of
// it, or 0: none after a whole one, before backupRetryAfter has passed, or
// after backupTries.
func nextTry(last master.BackupRun, now time.Time) int {
	if (last.State != master.BackupFailed && last.State != master.BackupInterrupted) || now.Before(last.Ended.Add(backupRetryAfter)) {
		return 0
	}
	for try := 1; try < backupTries; try++ {
		if last.ID == backupRunID(last.Slot, try) {
			return try + 1
		}
	}
	return 0
}

// backupRunID is the id of a try of a slot: one id for each, whatever server
// run it is computed in.
func backupRunID(slot time.Time, try int) string {
	id := "backup-" + slot.UTC().Format(backupStamp)
	if try > 1 {
		id += "-" + strconv.Itoa(try)
	}
	return id
}

// make makes the backup due at slot, its try-th. An error is one nothing is recorded
// for: the next look tries again.
func (s *backupSchedule) make(ctx context.Context, slot time.Time, try int) error {
	id := backupRunID(slot, try)
	if s.waiting != id {
		s.waiting, s.waitingSince = id, s.now()
	}
	path, err := s.values.BackupDirectory(ctx)
	if err != nil {
		return err
	}
	if path == "" {
		return fault.New(fault.Precondition, settings.BackupDirectory+" names no directory, so no backup is made")
	}
	started := s.now()
	run := master.BackupRun{ID: id, Slot: slot, Started: started, Directory: path, File: s.names().file(started)}
	dir, err := s.openDirectory(ctx, path)
	if err != nil {
		return s.notBegun(ctx, run, err)
	}
	defer func() { _ = dir.Close() }()
	// What a crash left goes first: it can be what fills the disk.
	if err := s.names().removePartials(dir); err != nil {
		return s.notBegun(ctx, run, err)
	}
	if err := s.checkRoom(ctx, path); err != nil {
		return s.notBegun(ctx, run, err)
	}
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
	if berr := s.begin(ctx, run, nil); berr != nil {
		s.unrecorded.end.Reason = clipReason(fault.Message(err)) // why there is no backup, not why there is no record
		return berr
	}
	s.finish(ctx, run, nil, provenBackup{}, err)
	return nil
}

// begin records run as running, with the entry that opens it.
func (s *backupSchedule) begin(ctx context.Context, run master.BackupRun, held map[string]string) error {
	err := s.master.BeginBackupRun(ctx, run, s.entry(backupScheduleMethod, run, held, map[string]string{"stream": "opened"}), master.Server())
	if err != nil {
		s.notRecorded(run, held, err)
	}
	return err
}

// unrecordedEnd is the end of a run that is not on record yet.
type unrecordedEnd struct {
	run  master.BackupRun
	held map[string]string
	end  master.BackupRunEnd
}

// notRecorded handles a run whose beginning was answered with err: the
// record may have been made all the same (a commit whose answer was lost),
// or another run is on record as running. The next look settles either;
// this run, which nothing goes on with, as failed for err.
func (s *backupSchedule) notRecorded(run master.BackupRun, held map[string]string, err error) {
	s.unrecorded = &unrecordedEnd{run: run, held: held, end: master.BackupRunEnd{State: master.BackupFailed, Time: s.now(),
		Reason: clipReason("the beginning of the backup could not be recorded: " + fault.Message(err))}}
	s.settled.Store(false)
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

// checkRoom refuses to begin a backup on a disk with less free space than
// the last whole backup took and the reserve of storage.reserve: it would
// fill the disk, for whatever else is on it, and fail at its end. A disk
// whose space cannot be told is written to: the write says if it is full.
func (s *backupSchedule) checkRoom(ctx context.Context, path string) error {
	reserve, err := s.values.Reserve(ctx)
	if err != nil {
		return err
	}
	last, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupWhole}, master.Page{Limit: 1})
	if err != nil {
		return err
	}
	usage := s.usage
	if usage == nil {
		usage = diskUsage
	}
	u, err := usage(ctx, path)
	if err != nil || !u.Known {
		return nil //nolint:nilerr // Space that is not known refuses nothing.
	}
	need := reserve.Of(u.Total)
	if len(last) > 0 {
		need += last[0].Size
	}
	if u.Free >= need {
		return nil
	}
	if len(last) == 0 {
		return fault.New(fault.Exhausted, "the backup directory's disk has "+strconv.FormatInt(u.Free, 10)+" bytes free, and "+
			strconv.FormatInt(need, 10)+" must stay free, the reserve of "+settings.StorageReserve+", beside the backup, whose size is not known before the first: "+
			"free space there or name a larger disk")
	}
	return fault.New(fault.Exhausted, "the backup directory's disk has "+strconv.FormatInt(u.Free, 10)+" bytes free, and a backup needs "+
		strconv.FormatInt(need, 10)+", the size of the last whole one and the reserve of "+settings.StorageReserve+": free space there or name a larger disk; "+
		settings.BackupKeep+" says how many backups are kept, and a lower one takes effect after the next whole backup")
}

// diskUsage reads the space of the disk the directory at path is on.
func diskUsage(ctx context.Context, path string) (blob.Usage, error) {
	st, err := blobdir.OpenForReading(path)
	if err != nil {
		return blob.Usage{}, err
	}
	defer func() { _ = st.Close() }()
	return st.Usage(ctx)
}

// prove is proveBackup of a backup of this installation.
func (s *backupSchedule) prove(ctx context.Context, dir *os.Root, file string) (provenBackup, error) {
	return proveBackup(ctx, dir, file, s.maker.Installation, s.maker.Keys)
}

// produce writes the backup, proves it and gives it its name. On an error
// nothing of it is left, but for a partial file that could not be removed,
// which the next backup removes.
func (s *backupSchedule) produce(ctx context.Context, session *backup.Session, dir *os.Root, file string) (proven provenBackup, err error) {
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
	if proven, err = s.prove(ctx, dir, partial); err != nil {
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
// next look writes it; after a restart, the run is settled from what is on
// the disk.
func (s *backupSchedule) finish(ctx context.Context, run master.BackupRun, held map[string]string, proven provenBackup, err error) bool {
	end := master.BackupRunEnd{State: master.BackupWhole, Time: s.now(), Size: proven.size, SHA256: proven.sha256}
	switch {
	case err != nil && ctx.Err() != nil:
		end = master.BackupRunEnd{State: master.BackupInterrupted, Time: s.now(), Reason: "the server stopped before the backup was whole"}
	case err != nil:
		end = master.BackupRunEnd{State: master.BackupFailed, Time: s.now(), Reason: clipReason(fault.Message(err))}
	}
	if rerr := s.end(ctx, run, held, end); rerr != nil {
		s.unrecorded = &unrecordedEnd{run: run, held: held, end: end}
		s.settled.Store(false)
		s.log.Error("backups: how a backup ended could not be recorded; it is recorded at the next look", "backup_run", run.ID, "reason", fault.Message(rerr))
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
	if run.Slot.IsZero() {
		s.log.Error("backups: the backup asked for was not made; it is not tried again by itself",
			"backup_run", run.ID, "state", string(end.State), "reason", end.Reason)
		return nil
	}
	s.log.Error("backups: the backup that was due was not made; it is tried again up to three times, an hour apart, and the next is made at its time",
		"backup_run", run.ID, "state", string(end.State), "reason", end.Reason)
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

// counters returns the count of backups into the directory not made.
func (s *backupSchedule) counters() []obs.Counter {
	return []obs.Counter{{Name: metricBackupFailures, Value: s.failures.Load(),
		Help: "Backups into the backup directory, scheduled or asked for, that were not made since the server started: failed, not whole when read back, or interrupted by a stop, the one a stop before this start left unfinished among them. Alert on any increase."}}
}
