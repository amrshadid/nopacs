// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The retry of an import job (tenant.Imports.RetryImportJob), and the two
// steps it shares with making one.

// refuseImportOverlap returns a precondition failure when a queued or
// running import job of the receiver reads some of the files path does
// (importpath.Overlap). The caller holds the tenant's lock of
// configuration, so two jobs made at once cannot both pass.
func (k Sending) refuseImportOverlap(ctx context.Context, tx SendingTx, receiver, path string) error {
	overlap := false
	if err := tx.Query(ctx, `SELECT ij.path FROM import_jobs AS ij JOIN jobs AS j ON j.id = ij.job_id
		WHERE ij.receiver = ? AND `+k.D.NotEnded, []any{receiver}, func(r Row) error {
		var p string
		if err := r.Scan(&p); err != nil {
			return err
		}
		overlap = overlap || importpath.Overlap(p, path)
		return nil
	}); err != nil {
		return err
	}
	if overlap {
		return tenant.Precondition("another import job of this receiver, queued or running, reads some of the same files")
	}
	return nil
}

// insertImportJob writes a queued import job's rows, the job's and its
// import's, with no unit: units is the count its caller then inserts, and
// listed says no unit is left to list its folders. retryOf is the ended job
// it retries, or empty.
func (k Sending) insertImportJob(ctx context.Context, tx SendingTx, j tenant.NewImportJob, retryOf, keyID string, listed bool, units int64) error {
	keyColumns, err := JSONText(nonNil(j.Map.KeyColumns))
	if err != nil {
		return err
	}
	keyParts, err := JSONText(nonNil(j.Map.KeyParts))
	if err != nil {
		return err
	}
	var mapCSV any
	if len(j.MapCSV) > 0 {
		mapCSV = j.MapCSV
	}
	if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
		receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
		retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
		series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
		failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
		VALUES (?, 'import', '', '', '', '', '', ?, NULL, 'queued', ?, '', ?, ?, NULL, ?, NULL, ?, ?, '', '', ?, ?, ?, 0, '', '', 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
		j.ID, j.Receiver, k.D.Bool(false), keyID, k.D.Time(j.Created), k.D.Time(j.Created), k.D.Time(j.Created), retryOf,
		k.D.Bool(false), k.D.Bool(true), k.D.Bool(true)); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO import_jobs (job_id, receiver, path, map_file, map_csv, map_key_columns,
		map_value_column, map_key_parts, map_gives, failures_kept, files_listed, files_not_listed, listed, units, units_walked,
		next_unit, next_file, fail_reason, settling_since, found, skipped, handed_in, archived, already_held, quarantined, lost,
		failed, discarded, processing, bytes_handed_in, label_differs, retention_start, shape)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, 0, ?, 1, '', NULL, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, ?, ?)`,
		j.ID, j.Receiver, j.Path, j.MapFile, mapCSV, keyColumns, j.Map.ValueColumn, keyParts, j.Map.Gives, j.FailuresKept,
		k.D.Bool(listed), units, units, k.nullTime(j.RetentionStart), j.Shape)
	return err
}

// retryableUnits are the folders of an ended import job whose unit must
// walk again, in the order of their folders: a unit that failed or was
// canceled, one with a file whose copy was lost, and one that skipped an
// entry that may be DICOM the archive lacks for a cause that can pass
// (unreadable, too large, in a directory too wide). A file skipped for its
// name or its path's length is not here: only renaming or moving the tree
// mends it, and a new job over the tree then reads it.
const retryableUnits = `SELECT u.folder_key, u.listing FROM import_units AS u WHERE u.job_id = ? AND ` + unitRetryable + `
	ORDER BY u.folder_key`

// unitRetryable is the condition on a row u of import_units that makes its
// unit walk again in a retry (retryableUnits).
const unitRetryable = `(
	u.state IN ('failed', 'canceled') OR u.lost > 0 OR EXISTS (
		SELECT 1 FROM import_tallies AS t WHERE t.job_id = u.job_id AND t.unit_id = u.unit_id AND t.kind = 'skip'
		AND t.code IN ('unreadable', 'too_large', 'directory_too_wide') AND t.count > 0))`

// finishedInRetriedJob reports whether the job retryOf, which a retry's
// listing unit is walking again, holds a unit for the folder key that ended
// done with nothing to walk again: the retry's listing then queues no unit for
// it, so the units are the ended job's that failed or were left, never the
// folders it had already finished.
func (k Sending) finishedInRetriedJob(ctx context.Context, tx SendingTx, retryOf string, key []byte) (bool, error) {
	return exists(ctx, tx, `SELECT 1 FROM import_units AS u WHERE u.job_id = ? AND u.folder_key = ? AND u.state = 'done' AND NOT `+unitRetryable,
		retryOf, key)
}

// RetryImportJob implements tenant.Imports.
func (k Sending) RetryImportJob(ctx context.Context, id, newID, shape string, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, tenant.Job{}, err
	}
	if err := master.ValidateID("job id", newID); err != nil {
		return tenant.Job{}, tenant.Job{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, tenant.Job{}, err
	}
	var ended, retry tenant.Job
	err := k.Host.Write(ctx, "the import job cannot be retried", func(tx SendingTx) error {
		// The configuration's lock first, as making a job takes it: the
		// overlap rule is judged under it.
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		old, err := jobInTx(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		if old.job.Kind != tenant.JobImport {
			return tenant.Precondition("the job is not an import job")
		}
		if old.job.RetryJob != "" {
			// Retried already: answered as it stands, nothing more made.
			r, err := jobInTx(ctx, tx, old.job.RetryJob, "")
			if err != nil {
				return err
			}
			ended, retry = old.job, r.job
			a, err := AddDetails(audit, tenant.DetailRetryJob, r.job.ID)
			if err != nil {
				return err
			}
			return tx.Audited(ctx, a, guard)
		}
		if !old.job.State.Ended() {
			return tenant.Precondition("the job is " + string(old.job.State) + "; only an ended job is retried")
		}
		ij, found, err := importJobInTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		if !found {
			return fault.New(fault.Internal, "an import job has no import row")
		}
		spec := ij.spec
		has, err := exists(ctx, tx, `SELECT 1 FROM receivers WHERE name = ?`+k.D.Share, spec.Receiver)
		if err != nil {
			return err
		}
		if !has {
			return tenant.Precondition("the job's receiver has been removed")
		}
		switch {
		case shape == "" && spec.Shape != "":
			// The caller read the job before it ended and so never read the
			// receiver: the receiver has not changed, the job has ended since.
			return fault.New(fault.Unavailable, "the job ended while the retry was being made; ask for the retry again")
		case spec.Shape != shape:
			return tenant.Precondition(tenant.ImportShapeChanged)
		}
		var folders [][]byte
		var listing []bool
		if err := tx.Query(ctx, retryableUnits, []any{id}, func(r Row) error {
			var f []byte
			var l bool
			if err := r.Scan(&f, &l); err != nil {
				return err
			}
			folders, listing = append(folders, f), append(listing, l)
			return nil
		}); err != nil {
			return err
		}
		if len(folders) == 0 {
			return tenant.Precondition("no unit of the job has anything to walk again")
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, newID)
		if err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "a job with this id exists")
		}
		var csv []byte
		if _, err := tx.QueryRow(ctx, `SELECT map_csv FROM import_jobs WHERE job_id = ?`, []any{id}, &csv); err != nil {
			return err
		}
		if err := k.refuseImportOverlap(ctx, tx, spec.Receiver, spec.Path); err != nil {
			return err
		}
		// The retry keeps what the job was made with: the map as kept then
		// (a file changed since changes nothing), its configuration, its
		// retention start and its bound on listed files.
		nj := tenant.NewImportJob{ID: newID, Receiver: spec.Receiver, Path: spec.Path, MapFile: spec.MapFile, MapCSV: csv,
			Map: spec.Map, FailuresKept: spec.FailuresKept, RetentionStart: spec.RetentionStart, Shape: spec.Shape, Created: now}
		// The listing unit, when it is among them, queues the job's folders
		// again as it ran; otherwise every folder is queued here and the
		// job is listed.
		listed := true
		for _, l := range listing {
			listed = listed && !l
		}
		if err := k.insertImportJob(ctx, tx, nj, id, audit.KeyID, listed, int64(len(folders))); err != nil {
			return err
		}
		for n, f := range folders {
			if err := k.insertImportUnit(ctx, tx, newID, int64(n), tenant.ImportPathOfKey(f), listing[n], now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET retry_job = ? WHERE id = ?`, newID, id); err != nil {
			return err
		}
		old.job.RetryJob = newID
		r, err := jobInTx(ctx, tx, newID, "")
		if err != nil {
			return err
		}
		ended, retry = old.job, r.job
		e, err := tenant.JobStepEvent("", r.job, now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, e); err != nil {
			return err
		}
		a, err := AddDetails(audit, tenant.DetailRetryJob, newID)
		if err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Job{}, tenant.Job{}, err
	}
	return ended, retry, nil
}
