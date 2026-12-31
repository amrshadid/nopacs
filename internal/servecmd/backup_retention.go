// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// settle ends the run a stop, a crash or a master that did not answer left
// running, from what is on the disk (leftOf), and reports whether none is
// left. What cannot be told now, with the disk away or the file not
// readable, is looked at again for backupGrace, and then recorded as not
// known, with whatever lies there kept.
func (s *backupSchedule) settle(ctx context.Context) (bool, error) {
	runs, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil || len(runs) == 0 {
		return err == nil, err
	}
	run := runs[0]
	if s.settling != run.ID {
		s.settling, s.settlingSince = run.ID, s.now()
	}
	dir, err := os.OpenRoot(run.Directory)
	if err != nil {
		err = fault.Wrap(fault.Unavailable, err, "the backup directory cannot be opened"+whyFile(err))
	} else {
		defer func() { _ = dir.Close() }()
	}
	var end master.BackupRunEnd
	if err == nil {
		end, err = s.leftOf(ctx, dir, run.File)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		if s.now().Sub(s.settlingSince) < backupGrace {
			s.log.Warn("backups: whether the backup a stop left is whole cannot be told now; it is looked at again", "backup_run", run.ID,
				"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
			return false, nil
		}
		end = master.BackupRunEnd{State: master.BackupInterrupted,
			Reason: clipReason("the server stopped before the backup was recorded whole, and whether it is cannot be told: " + fault.Message(err))}
		if dir != nil {
			if _, lerr := dir.Lstat(run.File); lerr == nil {
				end.State = master.BackupFailed
				s.log.Error("backups: a backup's file lies in the backup directory unproven, as it cannot be read; it is kept, and never removed by the server: "+
					"check it with nopacs-server backup verify", "backup_run", run.ID, "backup_file", run.File, "reason", fault.Message(err))
			}
		}
	}
	end.Time = s.now()
	if err := s.end(ctx, run, nil, end); err != nil {
		return false, err
	}
	if dir != nil {
		if err := s.names().removePartials(dir); err != nil {
			s.log.Warn("backups: an unfinished backup's file could not be removed; the next backup removes it", "reason", fault.Message(err))
		}
	}
	return true, nil
}

// leftOf returns how the backup of file, left running, ended: whole when the
// file lies under its final name and is proven again (the stop fell between
// the name and its record); interrupted when only its partial file is there;
// failed when the file is proven damaged, which is removed, as nothing
// proven less than whole may keep a final name. An error is what does not
// tell: nothing is there, as when another disk or none is mounted, or the
// file cannot be read or judged. Nothing is removed for one.
func (s *backupSchedule) leftOf(ctx context.Context, dir *os.Root, file string) (master.BackupRunEnd, error) {
	interrupted := master.BackupRunEnd{State: master.BackupInterrupted, Reason: "the server stopped before the backup was whole"}
	if !s.names().is(file) {
		// A record this server did not write names no file of its own.
		return interrupted, nil
	}
	if _, err := dir.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		if _, err := dir.Lstat(s.names().partial(file)); err != nil {
			return master.BackupRunEnd{}, fault.New(fault.Unavailable, "neither the backup nor its unfinished file is in the backup directory")
		}
		return interrupted, nil
	}
	proven, err := s.prove(ctx, dir, file)
	switch {
	case err == nil:
		return master.BackupRunEnd{State: master.BackupWhole, Size: proven.size, SHA256: proven.sha256}, nil
	case !secret.BackupDamaged(err):
		return master.BackupRunEnd{}, err
	}
	if rerr := dir.Remove(file); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		s.log.Error("backups: a backup's file that is not whole could not be removed; remove it by hand", "backup_file", file, "reason", "it cannot be removed"+whyFile(rerr))
	}
	return master.BackupRunEnd{State: master.BackupFailed, Reason: clipReason(fault.Message(err))}, nil
}

// retain removes the scheduled backups in dir, at path, past the newest
// backup.keep, after one was recorded whole. It removes only a file that a
// whole run of this installation's record names, under a name this
// installation gives, still a file of the size recorded: anything else is
// a person's, or another installation's, and is neither counted nor
// touched. The newest is never removed, whatever the setting says. A
// backup made while backup.directory named another directory stays there: a
// person moved on from it and decides. One found gone and recorded missing,
// whose file is there again (its disk was away), counts again; one the
// server removed itself and a person put back is theirs.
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
			if (!run.Removed.IsZero() && !run.Missing) || run.Directory != path || !s.names().is(run.File) {
				continue
			}
			info, err := dir.Lstat(run.File)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				if there >= keep && !run.Missing {
					s.removed(ctx, run, true)
				}
				continue
			case err != nil || !info.Mode().IsRegular() || info.Size() != run.Size:
				s.log.Warn("backups: what lies under a backup's name is not the backup recorded; it is left as it is", "backup_run", run.ID, "backup_file", run.File)
				continue
			}
			if run.Missing && !s.found(ctx, run) {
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
	if err := s.master.MarkBackupRemoved(ctx, run.ID, s.now(), missing, s.entry(backupRemoveMethod, run, details)); err != nil {
		s.log.Warn("backups: the removal of an old backup could not be recorded; it is recorded after the next backup", "backup_run", run.ID, "reason", fault.Message(err))
		return
	}
	if missing {
		s.log.Info("backups: an old backup was found gone from the directory", "backup_run", run.ID, "backup_file", run.File)
		return
	}
	s.log.Info("backups: an old backup was removed", "backup_run", run.ID, "backup_file", run.File)
}

// found records that the file of run, recorded missing, is there again, and
// reports whether it did: a backup that is not on record is not counted, nor
// removed.
func (s *backupSchedule) found(ctx context.Context, run master.BackupRun) bool {
	if err := s.master.MarkBackupFound(ctx, run.ID, s.entry(backupFoundMethod, run)); err != nil {
		s.log.Warn("backups: that a missing backup is there again could not be recorded; it is recorded after the next backup", "backup_run", run.ID, "reason", fault.Message(err))
		return false
	}
	s.log.Info("backups: a backup recorded missing is in the directory again", "backup_run", run.ID, "backup_file", run.File)
	return true
}
