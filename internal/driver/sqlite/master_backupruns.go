// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// listBackupRuns names the list of backup runs in its cursors.
const listBackupRuns = "backup-runs"

// backupRunColumns are a run's columns, in the order scanBackupRun reads.
const backupRunColumns = `id, seq, slot, state, started, ended, directory, file, coalesce(file_size, 0), file_sha256, reason, removed_at, missing`

// scanBackupRun reads one row of backupRunColumns.
func scanBackupRun(row interface{ Scan(...any) error }) (master.BackupRun, error) {
	var r master.BackupRun
	var state string
	var started int64
	var slot, ended, removed sql.NullInt64
	err := row.Scan(&r.ID, &r.Seq, &slot, &state, &started, &ended, &r.Directory, &r.File, &r.Size, &r.SHA256, &r.Reason, &removed, &r.Missing)
	r.State = master.BackupRunState(state)
	r.Slot, r.Started, r.Ended, r.Removed = fromNullMicros(slot), fromMicros(started), fromNullMicros(ended), fromNullMicros(removed)
	return r, err
}

// BeginBackupRun implements master.BackupRuns. SQLite has one writer at a
// time, so no run is begun between the checks and the insert.
func (m *Master) BeginBackupRun(ctx context.Context, r master.BackupRun, audit master.AuditEntry, by master.Actor) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup run cannot be begun", func(tx *sql.Tx, s *statements) error {
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		var taken, whole, running int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM backup_runs WHERE id = ?), (SELECT count(*) FROM backup_runs WHERE slot = ? AND state = 'whole'),
			(SELECT count(*) FROM backup_runs WHERE state = 'running')`,
			r.ID, nullMicros(r.Slot)).Scan(&taken, &whole, &running); err != nil {
			return err
		}
		if taken > 0 {
			return fault.New(fault.Conflict, "a backup run with this id exists")
		}
		if whole > 0 {
			return fault.New(fault.Conflict, "a whole backup of this slot exists")
		}
		if running > 0 {
			return fault.New(fault.Precondition, "another backup run is running")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO backup_runs (id, seq, slot, state, started, directory, file)
			SELECT ?, coalesce(max(seq), 0) + 1, ?, 'running', ?, ?, ? FROM backup_runs`,
			r.ID, nullMicros(r.Slot), micros(r.Started), r.Directory, r.File); err != nil {
			return err
		}
		return insertAudit(ctx, tx, s, audit)
	})
}

// backupRunIn reads the run id in tx, or NotFound.
func backupRunIn(ctx context.Context, tx *sql.Tx, id string) (master.BackupRun, error) {
	r, err := scanBackupRun(tx.QueryRowContext(ctx, `SELECT `+backupRunColumns+` FROM backup_runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return master.BackupRun{}, errNoBackupRun()
	}
	return r, err
}

// errNoBackupRun is what a run no row holds is answered with.
func errNoBackupRun() error { return fault.New(fault.NotFound, "no such backup run") }

// EndBackupRun implements master.BackupRuns.
func (m *Master) EndBackupRun(ctx context.Context, id string, end master.BackupRunEnd, audit master.AuditEntry) error {
	if err := master.ValidateID("backup run id", id); err != nil {
		return err
	}
	if err := end.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup run cannot be ended", func(tx *sql.Tx, s *statements) error {
		r, err := backupRunIn(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.State != master.BackupRunning {
			return fault.New(fault.Precondition, "the backup run has ended")
		}
		var size, digest any
		if end.State == master.BackupWhole {
			size, digest = end.Size, end.SHA256
		}
		if _, err := tx.ExecContext(ctx, `UPDATE backup_runs SET state = ?, ended = ?, file_size = ?, file_sha256 = ?, reason = ? WHERE id = ?`,
			string(end.State), micros(end.Time), size, digest, end.Reason, id); err != nil {
			return err
		}
		// The event of the end is told with it: a platform learns of a backup
		// that was not made as its record says so.
		e, err := tenant.BackupEndedEvent(audit, r, end)
		if err != nil {
			return err
		}
		return auditWithEvent(ctx, tx, s, audit, e)
	})
}

// MarkBackupRemoved implements master.BackupRuns.
func (m *Master) MarkBackupRemoved(ctx context.Context, id string, at time.Time, missing bool, audit master.AuditEntry) error {
	if err := master.ValidateID("backup run id", id); err != nil {
		return err
	}
	if err := master.ValidateTime("backup's removal", at); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup's removal cannot be recorded", func(tx *sql.Tx, s *statements) error {
		r, err := backupRunIn(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.State != master.BackupWhole || !r.Removed.IsZero() {
			return fault.New(fault.Precondition, "the backup run has no file to remove")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE backup_runs SET removed_at = ?, missing = ? WHERE id = ?`, micros(at), missing, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, s, audit)
	})
}

// MarkBackupFound implements master.BackupRuns.
func (m *Master) MarkBackupFound(ctx context.Context, id string, audit master.AuditEntry) error {
	if err := master.ValidateID("backup run id", id); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "that a backup is there again cannot be recorded", func(tx *sql.Tx, s *statements) error {
		r, err := backupRunIn(ctx, tx, id)
		if err != nil {
			return err
		}
		if !r.Missing {
			return fault.New(fault.Precondition, "the backup run's file is not recorded missing")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE backup_runs SET removed_at = NULL, missing = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, s, audit)
	})
}

// BackupRun implements master.BackupRuns: one read of the primary key.
func (m *Master) BackupRun(ctx context.Context, id string) (master.BackupRun, error) {
	if err := master.ValidateID("backup run id", id); err != nil {
		return master.BackupRun{}, err
	}
	return m.oneBackupRun(ctx, `id = ?`, id)
}

// LastScheduledBackup implements master.BackupRuns.
func (m *Master) LastScheduledBackup(ctx context.Context, notAfter time.Time) (master.BackupRun, error) {
	return m.oneBackupRun(ctx, `slot IS NOT NULL AND slot <= ? ORDER BY slot DESC, seq DESC LIMIT 1`, micros(notAfter))
}

// oneBackupRun returns the one run the condition finds, or NotFound.
func (m *Master) oneBackupRun(ctx context.Context, where string, arg any) (master.BackupRun, error) {
	if _, err := m.ready(ctx); err != nil {
		return master.BackupRun{}, err
	}
	r, err := scanBackupRun(m.p.read.QueryRowContext(ctx, `SELECT `+backupRunColumns+` FROM backup_runs WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return master.BackupRun{}, errNoBackupRun()
	}
	if err != nil {
		return master.BackupRun{}, m.fail(ctx, err, "the backup run cannot be read")
	}
	return r, nil
}

// ListBackupRuns implements master.BackupRuns.
func (m *Master) ListBackupRuns(ctx context.Context, filter master.BackupRunFilter, page master.Page) ([]master.BackupRun, string, error) {
	if err := filter.Validate(); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	before := int64(math.MaxInt64)
	if page.Cursor != "" {
		f, err := sqlkit.DecodeCursor(page.Cursor, listBackupRuns, filter.Binding(), 1)
		if err != nil {
			return nil, "", err
		}
		if before, err = sqlkit.DecodeCursorInt(f[0]); err != nil {
			return nil, "", err
		}
	}
	if _, err := m.ready(ctx); err != nil {
		return nil, "", err
	}
	q := `SELECT ` + backupRunColumns + ` FROM backup_runs WHERE seq < ?`
	args := []any{before}
	if filter.State != "" {
		q += ` AND state = ?`
		args = append(args, string(filter.State))
	}
	rows, err := m.p.read.QueryContext(ctx, q+` ORDER BY seq DESC LIMIT ?`, append(args, page.Limit+1)...)
	out, err := collect(rows, err, scanBackupRun)
	if err != nil {
		return nil, "", m.fail(ctx, err, "the backup runs cannot be listed")
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(listBackupRuns, filter.Binding(), strconv.FormatInt(last.Seq, 10)), nil
}
