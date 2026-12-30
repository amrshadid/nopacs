// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// settle ends the run a stop, a crash or a master that did not answer left
// running, from what is on the disk: whole when the file lies under its
// final name and is proven again (the stop fell between the name and its
// record), interrupted otherwise. What is not whole is removed.
func (s *backupSchedule) settle(ctx context.Context) error {
	runs, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil || len(runs) == 0 {
		return err
	}
	run := runs[0]
	end := master.BackupRunEnd{State: master.BackupInterrupted, Reason: "the server stopped before the backup was whole"}
	dir, err := os.OpenRoot(run.Directory)
	if err == nil {
		defer func() { _ = dir.Close() }()
		proven, err := s.settleFile(ctx, dir, run.File)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			end.State, end.Reason = master.BackupFailed, clipReason(fault.Message(err))
		case proven != nil:
			end = master.BackupRunEnd{State: master.BackupWhole, Size: proven.size, SHA256: proven.sha256}
		}
	}
	end.Time = s.now()
	return s.end(ctx, run, nil, end)
}

// settleFile proves the file of a run left running, nil when there is none
// under its final name, and removes what is not whole. A file proven not
// whole is removed too: nothing under a final name may be less.
func (s *backupSchedule) settleFile(ctx context.Context, dir *os.Root, file string) (*provenBackup, error) {
	if !s.names().is(file) {
		// A record this server did not write names no file of its own.
		return nil, nil
	}
	if err := s.names().removePartials(dir); err != nil {
		s.log.Warn("backups: an unfinished backup's file could not be removed; the next backup removes it", "reason", fault.Message(err))
	}
	if _, err := dir.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	proven, err := proveBackup(ctx, dir, file, s.maker.Installation, s.maker.Keys)
	if err == nil {
		return &proven, nil
	}
	if ctx.Err() == nil {
		if rerr := dir.Remove(file); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			s.log.Error("backups: a backup's file that is not whole could not be removed; remove it by hand", "backup_file", file, "reason", "it cannot be removed"+whyFile(rerr))
		}
	}
	return nil, err
}

// retain removes the scheduled backups in dir, at path, past the newest
// backup.keep, after one was recorded whole. It removes only a file that a
// whole run of this installation's record names, under a name this
// installation gives, still a file of the size recorded: anything else is
// a person's, or another installation's, and is neither counted nor
// touched. The newest is never removed, whatever the setting says. A
// backup made while backup.directory named another directory stays there: a
// person moved on from it and decides.
//
// A failure is told in the log and not the backup's, which is whole.
func (s *backupSchedule) retain(ctx context.Context, dir *os.Root, path string) {
	keep, err := s.values.BackupKeep(ctx)
	if err != nil {
		s.log.Warn("backups: how many backups are kept could not be read; none is removed now", "reason", fault.Message(err))
		return
	}
	page := master.Page{Limit: master.MaxPageLimit}
	there := 0
	for {
		// The one begun last first, by the order the record keeps, which a
		// clock set back does not change.
		runs, next, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupWhole}, page)
		if err != nil {
			s.log.Warn("backups: the backups made could not be listed; none is removed now", "reason", fault.Message(err))
			return
		}
		for _, run := range runs {
			if !run.Removed.IsZero() || run.Directory != path || !s.names().is(run.File) {
				continue
			}
			info, err := dir.Lstat(run.File)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				if there >= keep {
					s.removed(ctx, run, true)
				}
				continue
			case err != nil || !info.Mode().IsRegular() || info.Size() != run.Size:
				s.log.Warn("backups: what lies under a backup's name is not the backup recorded; it is left as it is", "backup_run", run.ID, "backup_file", run.File)
				continue
			}
			there++
			if there == 1 || there <= keep {
				continue
			}
			if err := dir.Remove(run.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.log.Warn("backups: an old backup could not be removed; it is tried again after the next backup", "backup_run", run.ID, "backup_file", run.File, "reason", "it cannot be removed"+whyFile(err))
				continue
			}
			s.removed(ctx, run, false)
		}
		if next == "" {
			return
		}
		page.Cursor = next
	}
}

// removed records that the file of run is gone, missing when it was not
// there to remove. A record that cannot be written now is written after the
// next backup, when the file is found missing.
func (s *backupSchedule) removed(ctx context.Context, run master.BackupRun, missing bool) {
	details := map[string]string{}
	if missing {
		details["missing"] = "true"
	}
	if err := s.master.MarkBackupRemoved(ctx, run.ID, s.now(), s.entry(backupRemoveMethod, run, details)); err != nil {
		s.log.Warn("backups: the removal of an old backup could not be recorded; it is recorded after the next backup", "backup_run", run.ID, "reason", fault.Message(err))
		return
	}
	if missing {
		s.log.Info("backups: an old backup was found gone from the directory", "backup_run", run.ID, "backup_file", run.File)
		return
	}
	s.log.Info("backups: an old backup was removed", "backup_run", run.ID, "backup_file", run.File)
}
