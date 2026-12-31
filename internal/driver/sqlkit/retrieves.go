// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Retrieve jobs (tenant.Retrieves) on a SQL database: the job's own part
// with its sealed selection until it ends, and its studies, which name a
// study by its archived UID only.

// retrieveJobIn reads a retrieve job's own part with the lock given on its
// job's row, or NotFound.
func (k Sending) retrieveJobIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.RetrieveJob, error) {
	var out tenant.RetrieveJob
	var method string
	var held bool
	found, err := tx.QueryRow(ctx, `SELECT node, receiver, method, verify, reason, as_received, selection IS NOT NULL FROM retrieve_jobs
		WHERE job_id = ?`, []any{id}, &out.Node, &out.Receiver, &method, &out.Verify, &out.Reason, &out.AsReceived, &held)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no retrieve job with this id")
	}
	out.Method, out.SelectionHeld = tenant.NodeMethod(method), held
	r, err := jobInTx(ctx, tx, id, lock)
	if err != nil {
		return out, err
	}
	out.Job = r.job
	out.Studies = map[tenant.RetrieveStudyState]int64{}
	if _, err := tx.QueryRow(ctx, `SELECT CAST(COALESCE(SUM(dropped), 0) AS BIGINT) FROM retrieve_studies WHERE job_id = ?`, []any{id}, &out.Dropped); err != nil {
		return out, err
	}
	err = tx.Query(ctx, `SELECT state, count(*) FROM retrieve_studies WHERE job_id = ? GROUP BY state`, []any{id}, func(row Row) error {
		var state string
		var n int64
		err := row.Scan(&state, &n)
		out.Studies[tenant.RetrieveStudyState(state)] = n
		return err
	})
	return out, err
}

// QueueRetrieve implements tenant.Retrieves.
func (k Sending) QueueRetrieve(ctx context.Context, q tenant.RetrieveQueue, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	if err := q.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var expected int64
	for _, e := range q.Expected {
		expected += max(e, 0)
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the retrieve cannot be queued", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		if len(q.Labels) > 0 {
			// Before any row is locked, as SendingTx.LockOwner asks.
			if err := lockPrepared(ctx, tx); err != nil {
				return err
			}
		}
		if _, err := nodeInTx(ctx, tx, q.Node, k.D.Share); err != nil {
			return err
		}
		if taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, q.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a job with this id exists")
		}
		for _, key := range q.StudyKeys {
			busy, err := exists(ctx, tx, `SELECT 1 FROM retrieve_studies s JOIN jobs ON jobs.id = s.job_id WHERE s.study_key = ? AND `+k.D.NotEnded, key)
			if err != nil {
				return err
			}
			if busy {
				return tenant.Precondition("a retrieve of the tenant that has not ended asks for one of these studies; two at once would count each other's files")
			}
		}
		events, err := k.giveRetrieveLabels(ctx, tx, q)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
			receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
			retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
			series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
			failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
			VALUES (?, 'retrieve', '', '', '', '', '', ?, NULL, 'queued', ?, '', ?, ?, NULL, ?, NULL, ?, '', '', '', ?, ?, ?, 0, '', '', 0,
			?, 0, ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
			q.ID, q.Receiver, k.D.Bool(false), q.KeyID, k.D.Time(q.Now), k.D.Time(q.Now), k.D.Time(q.Now),
			k.D.Bool(true), k.D.Bool(true), k.D.Bool(true), len(q.Expected), expected); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO retrieve_jobs (job_id, node, receiver, method, verify, reason, as_received, selection)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, q.ID, q.Node, q.Receiver, string(q.Method), k.D.Bool(q.Verify), q.Reason, k.D.Bool(q.AsReceived),
			q.Selection); err != nil {
			return err
		}
		for unit, e := range q.Expected {
			if _, err := tx.Exec(ctx, `INSERT INTO retrieve_studies (job_id, unit, state, archived_study_uid, study_key, expected, started,
				answered, node_completed, node_failed, node_warning, node_failed_uids, node_status, received, archived, duplicate, quarantined,
				receptions, foreign_files, patient_label, study_label, missing_not_listed, differs, detail, attempts, retry_after)
				VALUES (?, ?, 'queued', '', ?, ?, NULL, NULL, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '', '', 0, ?, '', 0, NULL)`,
				q.ID, unit, q.StudyKeys[unit], e, k.D.Bool(false)); err != nil {
				return err
			}
		}
		r, err := jobInTx(ctx, tx, q.ID, "")
		if err != nil {
			return err
		}
		e, err := tenant.JobStepEvent("", r.job, q.Now)
		if err != nil {
			return err
		}
		out = r.job
		if err := tx.WriteEvents(ctx, append(events, e)...); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	return out, err
}

// RetrieveJob implements tenant.Retrieves.
func (k Sending) RetrieveJob(ctx context.Context, id string) (tenant.RetrieveJob, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.RetrieveJob{}, err
	}
	var out tenant.RetrieveJob
	err := k.Host.Read(ctx, "the retrieve job cannot be read", func(tx SendingTx) error {
		var err error
		out, err = k.retrieveJobIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// RetrieveJobsNotEnded implements tenant.Retrieves.
func (k Sending) RetrieveJobsNotEnded(ctx context.Context) ([]string, error) {
	var out []string
	err := k.Host.Read(ctx, "the retrieve jobs cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT jobs.id FROM jobs JOIN retrieve_jobs ON retrieve_jobs.job_id = jobs.id WHERE `+k.D.NotEnded+`
			ORDER BY jobs.created, jobs.id`, nil, func(r Row) error {
			var id string
			err := r.Scan(&id)
			out = append(out, id)
			return err
		})
	})
	return out, err
}

// RetrieveSelection implements tenant.Retrieves. The sealed bytes are read
// as stored and handed back as they are; nothing here opens or logs them.
func (k Sending) RetrieveSelection(ctx context.Context, id string) ([]byte, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return nil, err
	}
	var out []byte
	err := k.Host.Read(ctx, "the retrieve's selection cannot be read", func(tx SendingTx) error {
		found, err := tx.QueryRow(ctx, `SELECT selection FROM retrieve_jobs WHERE job_id = ? AND selection IS NOT NULL`, []any{id}, &out)
		if err == nil && !found {
			return notFound("the tenant has no retrieve job with this id that still holds its selection")
		}
		return err
	})
	return out, err
}

// retrieveStudyColumns are a study's columns as a read returns them.
const retrieveStudyColumns = `unit, state, archived_study_uid, expected, started, answered, node_completed, node_failed, node_warning,
	node_failed_uids, node_status, received, archived, duplicate, quarantined, receptions, foreign_files, patient_label, study_label,
	missing_not_listed, differs, detail, attempts, retry_after, dropped_before, dropped`

// scanRetrieveStudy reads one row of retrieveStudyColumns.
func scanRetrieveStudy(row Row) (tenant.RetrieveStudy, error) {
	var s tenant.RetrieveStudy
	var state string
	var started, answered, retryAfter DBTime
	err := row.Scan(&s.Unit, &state, &s.ArchivedStudyUID, &s.Expected, &started, &answered, &s.NodeCompleted, &s.NodeFailed,
		&s.NodeWarning, &s.NodeFailedUIDs, &s.NodeStatus, &s.Received, &s.Archived, &s.Duplicate, &s.Quarantined, &s.Receptions,
		&s.Foreign, &s.PatientLabel, &s.StudyLabel, &s.MissingNotListed, &s.Differs, &s.Detail, &s.Attempts, &retryAfter, &s.DroppedBefore, &s.Dropped)
	s.State, s.Started, s.Answered, s.RetryAfter = tenant.RetrieveStudyState(state), started.T, answered.T, retryAfter.T
	return s, err
}

// RetrieveStudies implements tenant.Retrieves.
func (k Sending) RetrieveStudies(ctx context.Context, id string, after, limit int) ([]tenant.RetrieveStudy, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return nil, err
	}
	if limit < 1 || limit > tenant.MaxRetrieveStudyPage {
		return nil, fault.New(fault.Invalid, "a page of a retrieve's studies holds 1 to 1000")
	}
	var out []tenant.RetrieveStudy
	err := k.Host.Read(ctx, "the retrieve's studies cannot be read", func(tx SendingTx) error {
		out = nil
		if has, err := exists(ctx, tx, `SELECT 1 FROM retrieve_jobs WHERE job_id = ?`, id); err != nil || !has {
			if err != nil {
				return err
			}
			return notFound("the tenant has no retrieve job with this id")
		}
		if err := tx.Query(ctx, `SELECT `+retrieveStudyColumns+` FROM retrieve_studies WHERE job_id = ? AND unit > ? ORDER BY unit LIMIT ?`,
			[]any{id, after, limit}, func(row Row) error {
				s, err := scanRetrieveStudy(row)
				out = append(out, s)
				return err
			}); err != nil {
			return err
		}
		if len(out) == 0 {
			return nil
		}
		first, last := out[0].Unit, out[len(out)-1].Unit
		at := map[int]*tenant.RetrieveStudy{}
		for i := range out {
			at[out[i].Unit] = &out[i]
		}
		if err := tx.Query(ctx, `SELECT unit, reason, files FROM retrieve_quarantine WHERE job_id = ? AND unit BETWEEN ? AND ?`,
			[]any{id, first, last}, func(row Row) error {
				var unit int
				var reason string
				var files int64
				if err := row.Scan(&unit, &reason, &files); err != nil {
					return err
				}
				if s := at[unit]; s != nil {
					if s.QuarantinedByReason == nil {
						s.QuarantinedByReason = map[tenant.QuarantineReason]int64{}
					}
					s.QuarantinedByReason[tenant.QuarantineReason(reason)] = files
				}
				return nil
			}); err != nil {
			return err
		}
		return tx.Query(ctx, `SELECT unit, archived_instance_uid FROM retrieve_missing WHERE job_id = ? AND unit BETWEEN ? AND ?
			ORDER BY unit, archived_instance_uid`, []any{id, first, last}, func(row Row) error {
			var unit int
			var uid string
			if err := row.Scan(&unit, &uid); err != nil {
				return err
			}
			if s := at[unit]; s != nil {
				s.Missing = append(s.Missing, uid)
			}
			return nil
		})
	})
	return out, err
}

// listRetrieveStudies is the name of the list of a retrieve job's studies,
// the first field of its cursor.
const listRetrieveStudies = "tenant-retrieve-studies"

// ListRetrieveStudies implements tenant.Retrieves.
func (k Sending) ListRetrieveStudies(ctx context.Context, id string, page master.Page) ([]tenant.RetrieveStudy, string, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	binding := k.Host.Binding(id)
	after := -1
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, listRetrieveStudies, binding, 1)
		if err != nil {
			return nil, "", err
		}
		n, err := DecodeCursorInt(f[0])
		if err != nil || n < 0 || n >= tenant.MaxRetrieveStudies {
			return nil, "", fault.New(fault.Invalid, "the cursor does not name a study of the job")
		}
		after = int(n)
	}
	out, err := k.RetrieveStudies(ctx, id, after, min(page.Limit+1, tenant.MaxRetrieveStudyPage))
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(listRetrieveStudies, binding, strconv.Itoa(last.Unit)), nil
}

// retrieveStudyState reads a study's state with the job's lock taken, and
// refuses a job ended.
func (k Sending) retrieveStudyState(ctx context.Context, tx SendingTx, id string, unit int) (tenant.RetrieveJob, tenant.RetrieveStudyState, error) {
	rj, err := k.retrieveJobIn(ctx, tx, id, k.D.Lock)
	if err != nil {
		return rj, "", err
	}
	if rj.Job.State.Ended() {
		return rj, "", fault.Wrap(fault.Precondition, tenant.ErrRetrieveEnded, "the retrieve job has ended "+string(rj.Job.State))
	}
	var state string
	found, err := tx.QueryRow(ctx, `SELECT state FROM retrieve_studies WHERE job_id = ? AND unit = ?`+k.D.Lock, []any{id, unit}, &state)
	if err != nil {
		return rj, "", err
	}
	if !found {
		return rj, "", notFound("the retrieve job has no such study")
	}
	return rj, tenant.RetrieveStudyState(state), nil
}

// StartRetrieveStudy implements tenant.Retrieves.
func (k Sending) StartRetrieveStudy(ctx context.Context, id string, unit int, archivedUID string, now time.Time) error {
	if err := master.ValidateID("job id", id); err != nil {
		return err
	}
	if archivedUID != "" {
		if err := tenant.ValidateStudyUID(archivedUID); err != nil {
			return err
		}
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the retrieve's study cannot be started", func(tx SendingTx) error {
		rj, state, err := k.retrieveStudyState(ctx, tx, id, unit)
		if err != nil {
			return err
		}
		if state != tenant.RetrieveQueued && state != tenant.RetrieveRetrieving {
			return tenant.Precondition("a study " + string(state) + " is not started again")
		}
		if state == tenant.RetrieveQueued {
			if err := k.beginPull(ctx, tx, rj, unit, now); err != nil {
				return err
			}
		}
		// What was dropped of the study before this start comes again with
		// it, or was none of the pull's: what is dropped is counted from here
		// (RetrieveStudy.Dropped).
		if archivedUID != "" {
			before, err := studyDropped(ctx, tx, rj.Receiver, archivedUID)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE retrieve_studies SET dropped_before = ? WHERE job_id = ? AND unit = ?`,
				before, id, unit); err != nil {
				return err
			}
		}
		// The first Started is kept: files a cut-short attempt brought are
		// still the study's.
		if _, err := tx.Exec(ctx, `UPDATE retrieve_studies SET state = 'retrieving', started = coalesce(started, ?) WHERE job_id = ? AND unit = ?`,
			k.D.Time(now), id, unit); err != nil {
			return err
		}
		if rj.Job.State != tenant.JobQueued {
			return nil
		}
		events, err := k.batchProgressed(ctx, tx, rj.Job, now)
		if err != nil {
			return err
		}
		return tx.WriteEvents(ctx, events...)
	})
}

// DeferRetrieveStudy implements tenant.Retrieves.
func (k Sending) DeferRetrieveStudy(ctx context.Context, id string, unit int, retryAfter, now time.Time) error {
	if err := master.ValidateID("job id", id); err != nil {
		return err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	if err := master.ValidateTime("retry time", retryAfter); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the retrieve's study cannot be queued again", func(tx SendingTx) error {
		_, state, err := k.retrieveStudyState(ctx, tx, id, unit)
		if err != nil {
			return err
		}
		if state != tenant.RetrieveQueued && state != tenant.RetrieveRetrieving {
			return tenant.Precondition("a study " + string(state) + " is not queued again")
		}
		_, err = tx.Exec(ctx, `UPDATE retrieve_studies SET state = 'queued', attempts = attempts + 1, retry_after = ? WHERE job_id = ? AND unit = ?`,
			k.D.Time(retryAfter), id, unit)
		return err
	})
}

// RecordRetrieveAnswer implements tenant.Retrieves.
func (k Sending) RecordRetrieveAnswer(ctx context.Context, a tenant.RetrieveAnswer) error {
	if err := a.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the node's answer cannot be recorded", func(tx SendingTx) error {
		_, state, err := k.retrieveStudyState(ctx, tx, a.JobID, a.Unit)
		if err != nil {
			return err
		}
		to := tenant.RetrieveArriving
		if a.Failed {
			to = tenant.RetrieveFailed
		}
		switch {
		case state == to:
			return nil
		case state == tenant.RetrieveQueued && a.Failed:
			// A study the job could not ask for at all (its receiver gone)
			// fails from queued, never having an archived UID.
		case state != tenant.RetrieveRetrieving:
			return tenant.Precondition("a study " + string(state) + " takes no answer of the node")
		}
		if _, err := tx.Exec(ctx, `UPDATE retrieve_studies SET state = ?, answered = ?, node_completed = ?, node_failed = ?, node_warning = ?,
			node_failed_uids = ?, node_status = ?, foreign_files = ?, detail = ?, differs = ? WHERE job_id = ? AND unit = ?`, string(to), k.D.Time(a.Now),
			a.NodeCompleted, a.NodeFailed, a.NodeWarning, a.NodeFailedUIDs, a.NodeStatus, a.Foreign, a.Detail, k.D.Bool(a.Failed), a.JobID, a.Unit); err != nil {
			return err
		}
		if !a.Failed {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET series_done = series_done + 1 WHERE id = ?`, a.JobID)
		return err
	})
}

// FinishRetrieveStudy implements tenant.Retrieves.
func (k Sending) FinishRetrieveStudy(ctx context.Context, a tenant.RetrieveArrival) error {
	if err := a.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the retrieve's study cannot be finished", func(tx SendingTx) error {
		rj, state, err := k.retrieveStudyState(ctx, tx, a.JobID, a.Unit)
		if err != nil {
			return err
		}
		switch state {
		case tenant.RetrieveDone:
			return nil
		case tenant.RetrieveArriving:
		default:
			return tenant.Precondition("a study " + string(state) + " is not finished")
		}
		if _, err := tx.Exec(ctx, `UPDATE retrieve_studies SET state = 'done', archived_study_uid = ?, received = ?, archived = ?, duplicate = ?,
			quarantined = ?, dropped = ?, receptions = ?, patient_label = ?, study_label = ?, missing_not_listed = ?, differs = ?, detail = ?
			WHERE job_id = ? AND unit = ?`,
			a.ArchivedStudyUID, a.Received, a.Archived, a.Duplicate, a.Quarantined, a.Dropped, a.Receptions, a.PatientLabel, a.StudyLabel,
			a.MissingNotListed, k.D.Bool(a.Differs), a.Detail, a.JobID, a.Unit); err != nil {
			return err
		}
		reasons := make([]tenant.QuarantineReason, 0, len(a.QuarantinedByReason))
		for r, n := range a.QuarantinedByReason {
			if n > 0 {
				reasons = append(reasons, r)
			}
		}
		slices.Sort(reasons)
		for _, r := range reasons {
			if _, err := tx.Exec(ctx, `INSERT INTO retrieve_quarantine (job_id, unit, reason, files) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				a.JobID, a.Unit, string(r), a.QuarantinedByReason[r]); err != nil {
				return err
			}
		}
		for _, u := range a.Missing {
			if _, err := tx.Exec(ctx, `INSERT INTO retrieve_missing (job_id, unit, archived_instance_uid) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
				a.JobID, a.Unit, u); err != nil {
				return err
			}
		}
		// What arrived counts as sent and refused; a study whose node said
		// nothing of its size, or that brought more than it said, grows the
		// job's instances, which the job's counts never pass.
		sent := a.Archived + a.Duplicate
		if _, err := tx.Exec(ctx, `UPDATE jobs SET sent = sent + ?, refused = refused + ?, series_done = series_done + 1,
			instances = CASE WHEN sent + warned + refused + ? > instances THEN sent + warned + refused + ? ELSE instances END WHERE id = ?`,
			sent, a.Quarantined, sent+a.Quarantined, sent+a.Quarantined, a.JobID); err != nil {
			return err
		}
		events, err := k.batchProgressed(ctx, tx, rj.Job, a.Now)
		if err != nil {
			return err
		}
		return tx.WriteEvents(ctx, events...)
	})
}

// EndRetrieve implements tenant.Retrieves.
func (k Sending) EndRetrieve(ctx context.Context, id string, state tenant.JobState, reason string, now time.Time) (tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, err
	}
	if state != tenant.JobDone && state != tenant.JobPartial && state != tenant.JobFailed {
		return tenant.Job{}, fault.New(fault.Invalid, "a retrieve job ends done, partial or failed")
	}
	if len(reason) > tenant.MaxFailureLength {
		return tenant.Job{}, fault.New(fault.Invalid, "a retrieve job's reason is at most 256 bytes")
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the retrieve job cannot be ended", func(tx SendingTx) error {
		rj, err := k.retrieveJobIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = rj.Job
		if rj.Job.State.Ended() {
			return nil
		}
		ended, events, err := k.endJob(ctx, tx, rj.Job, state, reason, now)
		if err != nil {
			return err
		}
		out = ended
		if err := k.dropRetrieveSelection(ctx, tx, id); err != nil {
			return err
		}
		return tx.WriteEvents(ctx, events...)
	})
	return out, err
}

// dropRetrieveSelection deletes a retrieve job's sealed originals, in the
// transaction that ends the job: once it has ended nothing asks the node
// for them again, and an original kept past its use is one more place it
// could be read from. Where the database allows (SendingDialect.Overwrite)
// the bytes are first overwritten in the same transaction, so the page that
// held them does not keep them once the value is NULL.
func (k Sending) dropRetrieveSelection(ctx context.Context, tx SendingTx, id string) error {
	if k.D.Overwrite != "" {
		if _, err := tx.Exec(ctx, k.D.Overwrite, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE retrieve_jobs SET selection = NULL WHERE job_id = ?`, id)
	return err
}

// cancelRetrieveInTx cancels a retrieve job as cancelInTx does any job and
// deletes its sealed selection in the same transaction.
func (k Sending) cancelRetrieveInTx(ctx context.Context, tx SendingTx, id, reason string, now time.Time) (tenant.Job, *tenant.EventRecord, error) {
	job, e, err := k.cancelInTx(ctx, tx, id, reason, now)
	if err != nil {
		return job, e, err
	}
	return job, e, k.dropRetrieveSelection(ctx, tx, id)
}
