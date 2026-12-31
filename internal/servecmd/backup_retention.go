// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// settle records the removals still owed, and ends the run left running: with
// the end this server knows of it (unrecorded), and otherwise, after a stop
// or a crash, from what is on the disk (leftOf). It reports whether none is
// left. What cannot be told now, with the disk away or the file not
// readable, is looked at again for backupGrace, and then recorded as not
// known, with whatever lies there kept.
func (s *backupSchedule) settle(ctx context.Context) (bool, error) {
	// Not left to the run on record: it can be ended already, by a restore,
	// and its bucket set no more.
	s.cleanStaging()
	for _, run := range s.removedFiles {
		if !s.removed(ctx, run, false) {
			return false, nil
		}
	}
	runs, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil {
		return false, err
	}
	if len(runs) == 0 {
		s.unrecorded = nil
		return true, nil
	}
	run := runs[0]
	if u := s.unrecorded; u != nil && u.run.ID == run.ID {
		if err := s.end(ctx, u.run, u.held, u.end); err != nil {
			return false, err
		}
		s.unrecorded = nil
		return true, nil
	}
	s.unrecorded = nil // the record has moved on from it
	if s.settling != run.ID {
		s.settling, s.settlingSince = run.ID, s.now()
	}
	t, err := s.openRecorded(ctx, run)
	var end master.BackupRunEnd
	if err == nil {
		defer t.close()
		end, err = s.leftOf(ctx, t, run.File)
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
		if t != nil {
			if _, lerr := t.size(ctx, run.File); lerr == nil || fault.KindOf(lerr) == fault.DataLoss {
				end.State = master.BackupFailed
			}
		}
	}
	end.Time = s.now()
	if err := s.end(ctx, run, nil, end); err != nil {
		return false, err
	}
	if end.State == master.BackupFailed {
		s.log.Error("backups: a backup's file lies in the backup directory or bucket and is not proven whole; it is kept, and never removed by the server: "+
			"check it with nopacs-server backup verify, and remove it by hand", "backup_run", run.ID, "backup_file", run.File, "reason", end.Reason)
	}
	if t != nil {
		if err := t.clean(ctx); err != nil {
			s.log.Warn("backups: an unfinished backup's file could not be removed; the next backup removes it", "reason", fault.Message(err))
		}
	}
	return true, nil
}

// leftOf returns how the backup of file, left running, ended: whole when the
// file lies under its final name and is proven again (the stop fell between
// the name and its record); interrupted when it is known never to have been whole (backupTarget.unfinished);
// failed when the file is proven damaged. It removes nothing, a damaged file
// neither: it was proven whole before it had its name, so what damaged it, or
// makes a disk read it so, came later, and is a person's to look at. An error
// is what does not tell: nothing is there, as when another disk or none is
// mounted, or the file cannot be read or judged.
func (s *backupSchedule) leftOf(ctx context.Context, t backupTarget, file string) (master.BackupRunEnd, error) {
	interrupted := master.BackupRunEnd{State: master.BackupInterrupted, Reason: "the server stopped before the backup was whole"}
	if !s.names().is(file) {
		// A record this server did not write names no file of its own.
		return interrupted, nil
	}
	if _, err := t.size(ctx, file); errors.Is(err, fs.ErrNotExist) {
		if err := t.unfinished(file); err != nil {
			return master.BackupRunEnd{}, err
		}
		return interrupted, nil
	}
	proven, err := s.prove(ctx, t, file)
	switch {
	case err == nil:
		return master.BackupRunEnd{State: master.BackupWhole, Size: proven.size, SHA256: proven.sha256}, nil
	case !secret.BackupDamaged(err):
		return master.BackupRunEnd{}, err
	}
	return master.BackupRunEnd{State: master.BackupFailed, Reason: clipReason(fault.Message(err))}, nil
}

// retain removes the backups at t past the newest backup.keep of
// their kind, after one was recorded whole. The two kinds, the schedule's and
// those asked for, are counted apart, so that a few asked for in a row do not
// take the schedule's history. It removes only a file that a
// whole run of this installation's record names, under a name this
// installation gives, still a file of the size recorded and, read again before it is removed,
// of its SHA-256: anything else is a person's, or another installation's, and
// is neither counted nor touched. The newest of either kind is never removed, whatever the setting says. A
// backup made while another directory or bucket was set stays there: a
// person moved on from it and decides. One found gone and recorded missing,
// whose file is there again (its disk was away), counts again; one the
// server removed itself and a person put back is theirs.
//
// A target that does not answer ends it: nothing it does not answer for is
// gone, damaged or counted. So does the first removal it refuses: credentials
// with no right to delete refuse every one, and each file is read back whole
// before it is tried. A failure is told in the log and is not the
// backup's, which is whole.
func (s *backupSchedule) retain(ctx context.Context, t backupTarget) {
	keep, err := s.values.BackupKeep(ctx)
	if err != nil {
		s.log.Warn("backups: how many backups are kept could not be read; none is removed now", "reason", fault.Message(err))
		return
	}
	page := master.Page{Limit: master.MaxPageLimit}
	// How many are there, of those asked for (true) and the schedule's.
	there := map[bool]int{}
	for {
		// The one begun last first, by the order the record keeps, which a
		// clock set back does not change.
		runs, next, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupWhole}, page)
		if err != nil {
			s.log.Warn("backups: the backups made could not be listed; none is removed now", "reason", fault.Message(err))
			return
		}
		for _, run := range runs {
			if (!run.Removed.IsZero() && !run.Missing) || run.Directory != t.where() || !s.names().is(run.File) {
				continue
			}
			if _, ok := s.removedFiles[run.ID]; ok {
				// What lies there now, if anything, a person put back.
				s.removed(ctx, run, false)
				continue
			}
			asked := run.Slot.IsZero()
			size, err := t.size(ctx, run.File)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				if there[asked] >= keep && !run.Missing {
					s.removed(ctx, run, true)
				}
				continue
			case fault.KindOf(err) == fault.Unavailable:
				if ctx.Err() == nil {
					s.log.Warn("backups: an old backup could not be looked at, so none is removed now; they are looked at again after the next backup", "backup_run", run.ID,
						"backup_file", run.File, "reason", fault.Message(err))
				}
				return
			case err != nil || size != run.Size:
				s.log.Warn("backups: what lies under a backup's name is not the backup recorded; it is left as it is", "backup_run", run.ID, "backup_file", run.File)
				continue
			}
			if run.Missing && !s.found(ctx, run) {
				continue
			}
			there[asked]++
			if there[asked] == 1 || there[asked] <= keep {
				continue
			}
			same, err := isRecorded(ctx, t, run)
			if ctx.Err() != nil {
				return // the server stops
			}
			if err != nil {
				s.log.Warn("backups: an old backup could not be read, so it is not removed; it is tried again after the next backup", "backup_run", run.ID, "backup_file", run.File, "reason", fault.Message(err))
				continue
			}
			if !same {
				there[asked]--
				s.log.Warn("backups: what lies under a backup's name is not the backup recorded; it is left as it is", "backup_run", run.ID, "backup_file", run.File)
				continue
			}
			if err := t.remove(ctx, run.File); err != nil {
				s.log.Warn("backups: an old backup could not be removed, so no other is removed now; they are tried again after the next backup", "backup_run", run.ID, "backup_file", run.File, "reason", fault.Message(err))
				return
			}
			s.removed(ctx, run, false)
		}
		if next == "" {
			return
		}
		page.Cursor = next
	}
}

// isRecorded reports whether the file of run at from has the SHA-256 on
// record: another of the same size is not the server's to remove.
func isRecorded(ctx context.Context, from backupReader, run master.BackupRun) (bool, error) {
	f, err := from.read(ctx, run.File)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, &countedReader{r: f, ctx: ctx}); err != nil {
		return false, err
	}
	return bytes.Equal(h.Sum(nil), run.SHA256), nil
}

// removed records that the file of run is gone, missing when it was not
// there to remove, and reports whether nothing of it is owed to the record.
// It is written even as the server stops, and a removal that cannot be
// recorded is kept in memory and written at the next look: read from the
// directory alone it would be recorded missing, and a file a person then puts
// back be taken for the server's and removed. A server that ends before the
// record is written, by a crash between the two or while the master does not
// answer, forgets it, and that one is recorded missing.
func (s *backupSchedule) removed(ctx context.Context, run master.BackupRun, missing bool) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backupRecordTimeout)
	defer cancel()
	details := map[string]string{}
	if missing {
		details["missing"] = "true"
	}
	switch err := s.master.MarkBackupRemoved(ctx, run.ID, s.now(), missing, s.entry(backupRemoveMethod, run, details)); {
	case fault.KindOf(err) == fault.Precondition && !missing:
		// On record already: a commit whose answer was lost.
	case err != nil && missing:
		s.log.Warn("backups: that an old backup is gone could not be recorded; it is recorded after the next backup", "backup_run", run.ID, "reason", fault.Message(err))
		return true
	case err != nil:
		if s.removedFiles == nil {
			s.removedFiles = map[string]master.BackupRun{}
		}
		s.removedFiles[run.ID] = run
		s.settled.Store(false)
		s.log.Warn("backups: the removal of an old backup could not be recorded; it is recorded at the next look", "backup_run", run.ID, "reason", fault.Message(err))
		return false
	}
	delete(s.removedFiles, run.ID)
	if missing {
		s.log.Info("backups: an old backup was found gone from the backup directory or bucket", "backup_run", run.ID, "backup_file", run.File)
		return true
	}
	s.log.Info("backups: an old backup was removed", "backup_run", run.ID, "backup_file", run.File)
	return true
}

// found records that the file of run, recorded missing, is there again, and
// reports whether it did: a backup that is not on record is not counted, nor
// removed.
func (s *backupSchedule) found(ctx context.Context, run master.BackupRun) bool {
	if err := s.master.MarkBackupFound(ctx, run.ID, s.entry(backupFoundMethod, run)); err != nil {
		s.log.Warn("backups: that a missing backup is there again could not be recorded; it is recorded after the next backup", "backup_run", run.ID, "reason", fault.Message(err))
		return false
	}
	s.log.Info("backups: a backup recorded missing is there again", "backup_run", run.ID, "backup_file", run.File)
	return true
}
