// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's search backfills (tenant.SearchBackfills), as SQL both
// drivers run: the job's row of jobs, its own row of search_backfill_jobs
// (the attributes it covers, the last series written, the series skipped),
// and the writes of the search tables of search_write.go. The series are
// counted as the job's instances, one each, so its counts say how far it is.

// QueueSearchBackfill implements tenant.SearchBackfills.
func (k Sending) QueueSearchBackfill(ctx context.Context, q tenant.SearchBackfillQueue, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	if err := q.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the search backfill cannot be queued", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		var state string
		found, err := tx.QueryRow(ctx, `SELECT state FROM search_attributes WHERE field = ?`, []any{q.Field}, &state)
		if err != nil {
			return err
		}
		switch {
		case !found:
			return fault.New(fault.Invalid, "the tenant's search tables hold no attribute named "+strconv.Quote(q.Field)+"; it is added by a migration first")
		case state == "ready":
			return tenant.Precondition(q.Field + " is filled for every series already; there is nothing to backfill")
		}
		busy, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE kind = 'search_backfill' AND `+k.D.NotEnded)
		if err != nil {
			return err
		}
		if busy {
			return tenant.Precondition("the tenant has a search backfill job not ended; one runs at a time")
		}
		if taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, q.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a job with this id exists")
		}
		var fields []string
		err = tx.Query(ctx, `SELECT field FROM search_attributes WHERE state = 'building' ORDER BY field`, nil, func(r Row) error {
			var f string
			if err := r.Scan(&f); err != nil {
				return err
			}
			fields = append(fields, f)
			return nil
		})
		if err != nil {
			return err
		}
		seriesList, err := countBackfillSeries(ctx, tx)
		if err != nil {
			return err
		}
		if out, err = k.insertBackfillJob(ctx, tx, q.ID, q.KeyID, q.Now, seriesList, fields...); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	return out, err
}

// insertBackfillJob makes a queued search backfill job of the id covering
// fields, over seriesList series, with its event, in the caller's
// transaction, and returns it.
func (k Sending) insertBackfillJob(ctx context.Context, tx SendingTx, id, keyID string, now time.Time, seriesList int64, fields ...string) (tenant.Job, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
		receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
		retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
		series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
		failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
		VALUES (?, 'search_backfill', '', '', '', '', '', '', NULL, 'queued', ?, '', ?, ?, NULL, ?, NULL, ?, '', '', '', ?, ?, ?, 0, '', '', 0,
		?, 0, ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
		id, k.D.Bool(false), keyID, k.D.Time(now), k.D.Time(now), k.D.Time(now), k.D.Bool(true), k.D.Bool(true), k.D.Bool(true),
		seriesList, seriesList); err != nil {
		return tenant.Job{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO search_backfill_jobs (job_id, fields, after_series_id, skipped) VALUES (?, ?, 0, 0)`,
		id, strings.Join(fields, ",")); err != nil {
		return tenant.Job{}, err
	}
	r, err := jobInTx(ctx, tx, id, "")
	if err != nil {
		return tenant.Job{}, err
	}
	e, err := tenant.JobStepEvent("", r.job, now)
	if err != nil {
		return tenant.Job{}, err
	}
	return r.job, tx.WriteEvents(ctx, e)
}

// backfillIn reads a search backfill job's own part with the lock given, or
// NotFound.
func (k Sending) backfillIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.SearchBackfillJob, error) {
	var out tenant.SearchBackfillJob
	var fields string
	found, err := tx.QueryRow(ctx, `SELECT fields, after_series_id, skipped FROM search_backfill_jobs WHERE job_id = ?`+lock, []any{id},
		&fields, &out.After, &out.Skipped)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no search backfill job with this id")
	}
	if fields != "" {
		out.Fields = strings.Split(fields, ",")
	}
	if err := backfillExtras(ctx, tx, &out); err != nil {
		return out, err
	}
	r, err := jobInTx(ctx, tx, id, lock)
	if err != nil {
		return out, err
	}
	out.Job = r.job
	return out, nil
}

// SearchBackfillJob implements tenant.SearchBackfills.
func (k Sending) SearchBackfillJob(ctx context.Context, id string) (tenant.SearchBackfillJob, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.SearchBackfillJob{}, err
	}
	var out tenant.SearchBackfillJob
	err := k.Host.Read(ctx, "the search backfill job cannot be read", func(tx SendingTx) error {
		var err error
		out, err = k.backfillIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// lowestHeldSQL is the lowest SOP Instance UID series p holds, the file its
// search values are read from; null when it holds none.
const lowestHeldSQL = `(SELECT min(i.sop_instance_uid) FROM instances AS i WHERE i.series_id = p.id)`

// SearchBackfillSeries implements tenant.SearchBackfills.
func (k Sending) SearchBackfillSeries(ctx context.Context, after int64, limit int) ([]tenant.SearchBackfillSeries, error) {
	if limit < 1 || limit > tenant.MaxSearchBackfillPage {
		return nil, fault.New(fault.Invalid, "a page of series holds 1 to "+strconv.Itoa(tenant.MaxSearchBackfillPage))
	}
	var out []tenant.SearchBackfillSeries
	err := k.Host.Read(ctx, "the series cannot be listed", func(tx SendingTx) error {
		out = nil
		// The lowest instance is looked up for the page's series alone,
		// each by its index.
		return tx.Query(ctx, `SELECT p.id, p.patient_label, p.study_label, p.label, p.storage, p.manifest_sha256, p.instances, p.correction_id,
				coalesce(CASE WHEN p.correction_id = '' THEN `+lowestHeldSQL+`
				ELSE (SELECT min(h.sop_instance_uid) FROM hidden_instances AS h WHERE h.correction_id = p.correction_id AND h.series_id = p.id) END, '')
			FROM (SELECT id, patient_label, study_label, label, storage, manifest_sha256, instances, '' AS correction_id FROM series WHERE id > ?
			UNION ALL SELECT id, patient_label, study_label, label, storage, manifest_sha256, instances, correction_id FROM hidden_series WHERE id > ?
			ORDER BY id, correction_id LIMIT ?) AS p ORDER BY p.id, p.correction_id`,
			[]any{after, after, limit}, func(r Row) error {
				var s tenant.SearchBackfillSeries
				var manifest []byte
				err := r.Scan(&s.ID, &s.Path.Patient, &s.Path.Study, &s.Path.Series, &s.Storage, &manifest, &s.Instances, &s.Correction, &s.Lowest)
				s.Manifest = ToSHA256(manifest)
				out = append(out, s)
				return err
			})
	})
	return out, err
}

// ApplySearchBackfill implements tenant.SearchBackfills.
func (k Sending) ApplySearchBackfill(ctx context.Context, a tenant.SearchBackfillApply) (tenant.SearchBackfillJob, error) {
	if err := a.Validate(); err != nil {
		return tenant.SearchBackfillJob{}, err
	}
	var out tenant.SearchBackfillJob
	err := k.Host.Write(ctx, "the search backfill's page cannot be written", func(tx SendingTx) error {
		bj, err := k.backfillIn(ctx, tx, a.JobID, k.D.Lock)
		if err != nil {
			return err
		}
		if bj.Job.State.Ended() {
			return tenant.Precondition("the search backfill job has ended " + string(bj.Job.State) + "; it writes nothing more")
		}
		if bj.Removes.No != 0 {
			return tenant.Precondition("the search backfill job removes an extra attribute; it reads no series")
		}
		if bj.After != a.After {
			return tenant.Precondition("the page begins at series " + strconv.FormatInt(a.After, 10) + " and the job stands at series " +
				strconv.FormatInt(bj.After, 10) + "; another runner wrote it")
		}
		var filled, skipped int64
		for _, r := range a.Rows {
			var manifest []byte
			var path label.Path
			var held bool
			var err error
			// The series' row is locked after the job's, as the lock order
			// has it (a job's row, then its series'): a correction or an
			// arrival that changes the series afterwards waits for the page,
			// and one that changed it first is seen in its manifest.
			dest := []any{&manifest, &path.Patient, &path.Study, &path.Series}
			if r.Correction != "" {
				held, err = tx.QueryRow(ctx, `SELECT manifest_sha256, patient_label, study_label, label FROM hidden_series
					WHERE correction_id = ? AND id = ?`+k.D.Lock, []any{r.Correction, r.ID}, dest...)
			} else {
				held, err = tx.QueryRow(ctx, `SELECT manifest_sha256, patient_label, study_label, label FROM series WHERE id = ?`+k.D.Lock,
					[]any{r.ID}, dest...)
			}
			if err != nil {
				return err
			}
			if !held {
				// The series was listed and is gone: deleted (its row is now in
				// the hidden tables), undone, or purged since. The page is read
				// again, which lists it where it is, or no more; skipping it
				// would end the job with its attribute ready and the series'
				// column empty.
				return tenant.SearchBackfillStaleError(r.ID)
			}
			// The metadata was read under a manifest: a series that has another
			// now was changed by an edit or an arrival, which wrote its own
			// row, and the one read would undo it.
			if ToSHA256(manifest) != r.Manifest {
				return tenant.SearchBackfillStaleError(r.ID)
			}
			// A delete of an instance and its undo leave the manifest as it
			// is and change which file the series' values are read from: a
			// row read of another is not the series' any more.
			if r.Correction == "" && r.Lowest != "" {
				var lowest string
				if _, err := tx.QueryRow(ctx, `SELECT coalesce(`+lowestHeldSQL+`, '') FROM series AS p WHERE p.id = ?`, []any{r.ID}, &lowest); err != nil {
					return err
				}
				if lowest != r.Lowest {
					return tenant.SearchBackfillStaleError(r.ID)
				}
			}
			if bj.FillsInstances() {
				// A series whose metadata could not be read gives its
				// instances the catalog's columns only (no line names
				// them): every instance has a row, its values missing,
				// never false.
				var read []tenant.SearchBackfillInstance
				if !r.Skipped {
					read = r.Instances
				}
				if err := k.fillInstanceRows(ctx, tx, r.ID, path, read); err != nil {
					return err
				}
			}
			if r.Skipped {
				skipped++
				continue
			}
			if len(bj.Extras) > 0 {
				// A job that fills extra attributes writes only their rows.
				if err := fillExtras(ctx, tx, bj.Extras, r); err != nil {
					return err
				}
				filled++
				continue
			}
			if r.Correction != "" {
				if err := writeHiddenSearch(ctx, tx, r.Correction, r.ID, r.Row.Normal()); err != nil {
					return err
				}
			} else if err := WriteSearch(ctx, tx, r.ID, r.Row.Normal(), search.LowestOrSame); err != nil {
				return err
			}
			filled++
		}
		c := bj.Job.Counts
		done := c.SeriesDone + int64(len(a.Rows))
		sent, refused := c.InstancesSent+filled, c.InstancesRefused+skipped
		if _, err := tx.Exec(ctx, `UPDATE search_backfill_jobs SET after_series_id = ?, skipped = skipped + ? WHERE job_id = ?`,
			a.Reached(), skipped, a.JobID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET series_done = ?, series = ?, sent = ?, refused = ?, instances = ? WHERE id = ?`,
			done, max(c.Series, done), sent, refused, max(c.Instances, sent+refused), a.JobID); err != nil {
			return err
		}
		events, err := k.batchProgressed(ctx, tx, bj.Job, a.Now)
		if err != nil {
			return err
		}
		if out, err = k.backfillIn(ctx, tx, a.JobID, ""); err != nil {
			return err
		}
		return tx.WriteEvents(ctx, events...)
	})
	return out, err
}

// EndSearchBackfill implements tenant.SearchBackfills.
func (k Sending) EndSearchBackfill(ctx context.Context, id string, now time.Time) (tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the search backfill job cannot be ended", func(tx SendingTx) error {
		bj, err := k.backfillIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = bj.Job
		if bj.Job.State.Ended() {
			return nil
		}
		if more, err := exists(ctx, tx, `SELECT 1 FROM series WHERE id > ? UNION ALL SELECT 1 FROM hidden_series WHERE id > ?`, bj.After, bj.After); err != nil || more {
			if err != nil {
				return err
			}
			return tenant.Precondition("the search backfill job has series past its place left to read")
		}
		if bj.Removes.No != 0 {
			return tenant.Precondition("the search backfill job removes an extra attribute; its rows are removed in pages, which end it")
		}
		for _, f := range bj.Fields {
			if _, err := tx.Exec(ctx, `UPDATE search_attributes SET state = 'ready' WHERE field = ?`, f); err != nil {
				return err
			}
		}
		for _, x := range bj.Extras {
			if _, err := tx.Exec(ctx, `UPDATE `+search.ExtraDefinitions+` SET state = ? WHERE attr_no = ? AND state = ?`,
				search.ExtraReady, x.No, search.ExtraBuilding); err != nil {
				return err
			}
		}
		if len(bj.Extras) > 0 {
			// #nosec G202 -- the table name is the package's constant.
			if _, err := tx.Exec(ctx, `ANALYZE `+search.ExtraTable); err != nil {
				return err
			}
		}
		// The planner counts rows from the statistics, and the column is new:
		// without them an index on it is chosen blind.
		if _, err := tx.Exec(ctx, `ANALYZE `+search.SeriesTable); err != nil {
			return err
		}
		if bj.FillsInstances() {
			for _, t := range search.InstanceTables() {
				// #nosec G202 -- the table names are the registry's.
				if _, err := tx.Exec(ctx, `ANALYZE `+t); err != nil {
					return err
				}
			}
		}
		// The series a page found gone are not the job's; its counts are of
		// the series it wrote or could not read.
		c := bj.Job.Counts
		if _, err := tx.Exec(ctx, `UPDATE jobs SET instances = ?, series = ? WHERE id = ?`, c.InstancesSent+c.InstancesRefused, c.SeriesDone, id); err != nil {
			return err
		}
		after, err := jobInTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		state, reason := tenant.EndState(after.job.Counts)
		ended, events, err := k.endJob(ctx, tx, after.job, state, reason, now)
		if err != nil {
			return err
		}
		out = ended
		return tx.WriteEvents(ctx, events...)
	})
	if err != nil {
		return tenant.Job{}, err
	}
	return out, nil
}

// StopSearchBackfill implements tenant.SearchBackfills.
func (k Sending) StopSearchBackfill(ctx context.Context, id, reason string, now time.Time) (tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, err
	}
	if reason == "" || len(reason) > tenant.MaxFailureLength {
		return tenant.Job{}, fault.New(fault.Invalid, "a search backfill job is stopped with a reason of 1 to "+strconv.Itoa(tenant.MaxFailureLength)+" bytes")
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the search backfill job cannot be stopped", func(tx SendingTx) error {
		bj, err := k.backfillIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = bj.Job
		if bj.Job.State.Ended() {
			return nil
		}
		ended, events, err := k.endJob(ctx, tx, bj.Job, tenant.JobFailed, reason, now)
		if err != nil {
			return err
		}
		out = ended
		return tx.WriteEvents(ctx, events...)
	})
	if err != nil {
		return tenant.Job{}, err
	}
	return out, nil
}

// writeHiddenSearch gives the row a delete hid, of the series with the id, the
// values of row, as LowestOrSame gives a held series' (search.UpdateHiddenSQL),
// with the rows of its values tables. A series with no hidden row has nothing
// to give.
func writeHiddenSearch(ctx context.Context, tx SendingTx, correction string, seriesID int64, row search.Row) error {
	if row.IsZero() {
		row = search.Empty()
	}
	args := search.Args(seriesID, row)[1:]
	args = append(args, correction, seriesID, row.Source)
	n, err := tx.Exec(ctx, search.UpdateHiddenSQL(), args...)
	if err != nil || n == 0 {
		return err
	}
	for _, q := range search.DeleteHiddenValuesSQL() {
		if _, err := tx.Exec(ctx, q, correction, seriesID); err != nil {
			return err
		}
	}
	for _, v := range search.Values(row) {
		if _, err := tx.Exec(ctx, search.InsertHiddenValueSQL(v), append([]any{correction}, v.InsertArgs(seriesID)...)...); err != nil {
			return err
		}
	}
	return nil
}
