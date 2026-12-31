// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// listBackupRuns names the list of backup runs in its cursors.
const listBackupRuns = "backup-runs"

// backupRunColumns are a run's columns, in the order scanBackupRun reads.
const backupRunColumns = `id, seq, slot, state, started, ended, directory, file, coalesce(file_size, 0), file_sha256, reason, removed_at, missing`

// backupRunLockKey is the advisory lock BeginBackupRun takes before it looks
// for a running run and for the last place, so two runs begun at once are
// checked one after the other. It holds no row: the run it guards against is
// not yet written. The key is made from the schema's name, so two masters in
// two schemas of one database never wait for each other.
const backupRunLockKey = `hashtextextended('nopacs/backup-runs/' || current_schema(), 0)`

// scanBackupRun reads one row of backupRunColumns.
func scanBackupRun(row scanner) (master.BackupRun, error) {
	var r master.BackupRun
	var state string
	var started time.Time
	var slot, ended, removed *time.Time
	err := row.Scan(&r.ID, &r.Seq, &slot, &state, &started, &ended, &r.Directory, &r.File, &r.Size, &r.SHA256, &r.Reason, &removed, &r.Missing)
	r.State = master.BackupRunState(state)
	r.Slot, r.Started, r.Ended, r.Removed = fromNullMicros(slot), started.UTC(), fromNullMicros(ended), fromNullMicros(removed)
	return r, err
}

// BeginBackupRun implements master.BackupRuns under backupRunLockKey.
func (m *Master) BeginBackupRun(ctx context.Context, r master.BackupRun, audit master.AuditEntry, by master.Actor) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup run cannot be begun", func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+backupRunLockKey+`)`); err != nil {
			return err
		}
		var taken, whole, running bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backup_runs WHERE id = $1), EXISTS (SELECT 1 FROM backup_runs WHERE slot = $2 AND state = 'whole'),
			EXISTS (SELECT 1 FROM backup_runs WHERE state = 'running')`,
			r.ID, nullMicros(r.Slot)).Scan(&taken, &whole, &running); err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "a backup run with this id exists")
		}
		if whole {
			return fault.New(fault.Conflict, "a whole backup of this slot exists")
		}
		if running {
			return fault.New(fault.Precondition, "another backup run is running")
		}
		var seq int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM backup_runs`).Scan(&seq); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO backup_runs (id, seq, slot, state, started, directory, file) VALUES ($1, $2, $3, 'running', $4, $5, $6)`,
			r.ID, seq, nullMicros(r.Slot), micros(r.Started), r.Directory, r.File); err != nil {
			return err
		}
		return insertAudit(ctx, tx, m.red, audit)
	})
}

// lockBackupRun reads the run id in tx, locking its row FOR UPDATE, so two
// ends of one run are ordered and the second reads the first's. NotFound
// when there is none.
func lockBackupRun(ctx context.Context, tx pgx.Tx, id string) (master.BackupRun, error) {
	r, err := scanBackupRun(tx.QueryRow(ctx, `SELECT `+backupRunColumns+` FROM backup_runs WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return master.BackupRun{}, notFoundIn(err, noBackupRun)
	}
	return r, nil
}

// noBackupRun is what a run no row holds is answered with.
const noBackupRun = "no such backup run"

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
	return m.write(ctx, "the backup run cannot be ended", func(tx pgx.Tx) error {
		r, err := lockBackupRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.State != master.BackupRunning {
			return fault.New(fault.Precondition, "the backup run has ended")
		}
		var size *int64
		var digest []byte
		if end.State == master.BackupWhole {
			size, digest = &end.Size, end.SHA256
		}
		if _, err := tx.Exec(ctx, `UPDATE backup_runs SET state = $1, ended = $2, file_size = $3, file_sha256 = $4, reason = $5 WHERE id = $6`,
			string(end.State), micros(end.Time), size, digest, end.Reason, id); err != nil {
			return err
		}
		// The event of the end is told with it: a platform learns of a backup
		// that was not made as its record says so.
		e, err := tenant.BackupEndedEvent(audit, r, end)
		if err != nil {
			return err
		}
		return m.auditWithEvent(ctx, tx, audit, e)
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
	return m.write(ctx, "the backup's removal cannot be recorded", func(tx pgx.Tx) error {
		r, err := lockBackupRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.State != master.BackupWhole || !r.Removed.IsZero() {
			return fault.New(fault.Precondition, "the backup run has no file to remove")
		}
		if _, err := tx.Exec(ctx, `UPDATE backup_runs SET removed_at = $1, missing = $2 WHERE id = $3`, micros(at), missing, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, m.red, audit)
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
	return m.write(ctx, "that a backup is there again cannot be recorded", func(tx pgx.Tx) error {
		r, err := lockBackupRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if !r.Missing {
			return fault.New(fault.Precondition, "the backup run's file is not recorded missing")
		}
		if _, err := tx.Exec(ctx, `UPDATE backup_runs SET removed_at = NULL, missing = false WHERE id = $1`, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, m.red, audit)
	})
}

// BackupRun implements master.BackupRuns: one read of the primary key.
func (m *Master) BackupRun(ctx context.Context, id string) (master.BackupRun, error) {
	if err := master.ValidateID("backup run id", id); err != nil {
		return master.BackupRun{}, err
	}
	return m.oneBackupRun(ctx, `id = $1`, id)
}

// LastScheduledBackup implements master.BackupRuns.
func (m *Master) LastScheduledBackup(ctx context.Context, notAfter time.Time) (master.BackupRun, error) {
	return m.oneBackupRun(ctx, `slot IS NOT NULL AND slot <= $1 ORDER BY slot DESC, seq DESC LIMIT 1`, micros(notAfter))
}

// oneBackupRun returns the one run the condition finds, or NotFound.
func (m *Master) oneBackupRun(ctx context.Context, where string, arg any) (master.BackupRun, error) {
	if err := m.open(); err != nil {
		return master.BackupRun{}, err
	}
	r, err := scanBackupRun(m.pool.QueryRow(ctx, `SELECT `+backupRunColumns+` FROM backup_runs WHERE `+where, arg))
	if isNoRow(err) {
		return master.BackupRun{}, fault.New(fault.NotFound, noBackupRun)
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
	if err := m.open(); err != nil {
		return nil, "", err
	}
	q := `SELECT ` + backupRunColumns + ` FROM backup_runs WHERE seq < $1`
	args := []any{before}
	if filter.State != "" {
		args = append(args, string(filter.State))
		q += ` AND state = $2`
	}
	args = append(args, page.Limit+1)
	rows, err := m.pool.Query(ctx, q+` ORDER BY seq DESC LIMIT $`+strconv.Itoa(len(args)), args...)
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
