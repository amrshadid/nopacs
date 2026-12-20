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
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Changes of topics by search (tenant.TopicBatches) on a SQL database: the
// job's row of jobs and its own row of topics_batch_jobs (each driver's
// migrations/tenant/0008_topics_batch.sql). The rows are found by the
// search's own compiled condition (SearchReader.compiled), read in pages by
// the catalog's runner; each page is then changed in one write transaction
// through the one change of a row's topics (Sending.changeTopicsIn), with the
// place it reaches, so a step run again neither changes a row twice nor skips
// one.

// TopicBatches is tenant.TopicBatches on a SQL database: Search finds the
// rows, Sending writes the job and each row's change.
type TopicBatches[T any] struct {
	// Search is the tenant's search, which compiles the condition.
	Search SearchReader[T]
	// Sending runs the transactions that write.
	Sending Sending
}

// topicsBatchQuery returns the search a change of topics by search reads:
// its level and condition, a masked caller's restriction with it.
func topicsBatchQuery(level string, cond query.Node, masked bool, now time.Time) tenant.SearchQuery {
	return tenant.SearchQuery{Level: query.Level(level), Condition: cond, Hide: masked, Now: now}
}

// countAndTop counts the rows a compiled search matches, reading at most
// tenant.MaxTopicsBatchRows+1 of them, and returns the highest id among them.
func (b TopicBatches[T]) countAndTop(ctx context.Context, q tenant.SearchQuery) (int64, int64, error) {
	sq, _, err := b.Search.compiled(ctx, q)
	if err != nil {
		return 0, 0, err
	}
	t, _ := search.Registry().Table(q.Level)
	key := sq.Alias + "." + t.Key
	text := "SELECT count(*), COALESCE(max(k), 0) FROM (SELECT " + key + " AS k FROM " + sq.From + " WHERE " + sq.Where + // #nosec G202 -- the compiler's text: registry names and placeholders; the bound a constant.
		" LIMIT " + strconv.Itoa(tenant.MaxTopicsBatchRows+1) + ") AS counted"
	var n, top int64
	err = b.Search.Run.One(ctx, "the search", "the search cannot be counted", CatalogRead{SQL: text, Args: sq.Args}, func(row Row) error {
		return row.Scan(&n, &top)
	})
	return n, top, err
}

// page returns the ids of at most limit rows a compiled search matches past
// after and at most until, in order of id.
func (b TopicBatches[T]) page(ctx context.Context, q tenant.SearchQuery, after, until int64, limit int) ([]int64, error) {
	sq, _, err := b.Search.compiled(ctx, q)
	if err != nil {
		return nil, err
	}
	t, _ := search.Registry().Table(q.Level)
	key := sq.Alias + "." + t.Key
	d := b.Search.Dialect
	args := append(append([]any(nil), sq.Args...), after, until)
	text := "SELECT " + key + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + key + " > " + d.Placeholder(len(args)-1) + // #nosec G202 -- as in countAndTop.
		" AND " + key + " <= " + d.Placeholder(len(args)) + " ORDER BY " + key + " LIMIT " + strconv.Itoa(limit)
	return rows(ctx, b.Search.Run, "the search cannot be run", CatalogRead{SQL: text, Args: args}, func(row Row, id *int64) error { return row.Scan(id) })
}

// PreviewTopicsBatch implements tenant.TopicBatches.
func (b TopicBatches[T]) PreviewTopicsBatch(ctx context.Context, tb tenant.TopicsBatch) (tenant.TopicsBatchPreview, error) {
	if err := tb.Validate(); err != nil {
		return tenant.TopicsBatchPreview{}, err
	}
	q := topicsBatchQuery(tb.Level, tb.Condition, tb.Masked, tb.Now)
	q.Page, q.Count, q.CountRows = master.Page{Limit: tenant.MaxTopicsBatchPreview}, true, tenant.MaxTopicsBatchRows
	res, err := b.Search.Search(ctx, q)
	if err != nil {
		return tenant.TopicsBatchPreview{}, err
	}
	if res.AtLeast {
		return tenant.TopicsBatchPreview{}, tenant.TopicsBatchBoundError()
	}
	out := tenant.TopicsBatchPreview{Rows: res.Total}
	for _, p := range res.Patients {
		out.First = append(out.First, label.Path{Patient: p.Label})
	}
	for _, s := range res.Studies {
		out.First = append(out.First, label.Path{Patient: s.PatientLabel, Study: s.Label})
	}
	for _, s := range res.Series {
		out.First = append(out.First, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
	}
	return out, nil
}

// ChangeTopicsBySearch implements tenant.TopicBatches. The search is counted
// in a read of its own, not in the transaction that makes the job, as a
// batch delete's preview is: the job keeps the highest id it matched, so a
// row archived between the count and the job is never changed by it.
func (b TopicBatches[T]) ChangeTopicsBySearch(ctx context.Context, q tenant.TopicsBatchQueue, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	if err := q.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	n, top, err := b.countAndTop(ctx, topicsBatchQuery(q.Level, q.Condition, q.Masked, q.Now))
	if err != nil {
		return tenant.Job{}, err
	}
	if n > tenant.MaxTopicsBatchRows {
		return tenant.Job{}, tenant.TopicsBatchBoundError()
	}
	k := b.Sending
	keyID := q.By
	if keyID == tenant.TopicLocalOwner {
		keyID = ""
	}
	var out tenant.Job
	err = k.Host.Write(ctx, "the change of topics by search cannot be queued", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		if taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, q.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a job with this id exists")
		}
		// One at a time, as a batch delete runs: each job is bounded, so the
		// rows and events a tenant's changes of topics make at once are too
		// (OWASP API4:2023).
		busy, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE kind = 'topics_batch' AND `+k.D.NotEnded)
		if err != nil {
			return err
		}
		if busy {
			return tenant.Precondition("the tenant has a change of topics by search not ended; one runs at a time")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
			receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
			retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
			series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
			failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
			VALUES (?, 'topics_batch', '', '', '', '', '', '', NULL, 'queued', ?, '', ?, ?, NULL, ?, NULL, ?, '', '', '', ?, ?, ?, 0, '', '', 0,
			?, 0, ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
			q.ID, k.D.Bool(false), keyID, k.D.Time(q.Now), k.D.Time(q.Now), k.D.Time(q.Now), k.D.Bool(true), k.D.Bool(true), k.D.Bool(true),
			n, n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO topics_batch_jobs (job_id, level, query, add_names, remove_names, by_key, masked, after_id, until_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`, q.ID, q.Level, query.Print(q.Condition), strings.Join(q.Add, ","), strings.Join(q.Remove, ","),
			q.By, k.D.Bool(q.Masked), top); err != nil {
			return err
		}
		r, err := jobInTx(ctx, tx, q.ID, "")
		if err != nil {
			return err
		}
		e, err := tenant.JobStepEvent("", r.job, q.Now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, e); err != nil {
			return err
		}
		out = r.job
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.Job{}, err
	}
	return out, nil
}

// topicsBatchIn reads a change of topics by search's own part with the lock
// given, or NotFound.
func topicsBatchIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.TopicsBatchJob, error) {
	var out tenant.TopicsBatchJob
	var add, remove string
	found, err := tx.QueryRow(ctx, `SELECT level, query, add_names, remove_names, by_key, masked, after_id, until_id FROM topics_batch_jobs
		WHERE job_id = ?`+lock, []any{id}, &out.Level, &out.Condition, &add, &remove, &out.By, &out.Masked, &out.After, &out.Until)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no change of topics by search with this id")
	}
	if add != "" {
		out.Add = strings.Split(add, ",")
	}
	if remove != "" {
		out.Remove = strings.Split(remove, ",")
	}
	r, err := jobInTx(ctx, tx, id, lock)
	if err != nil {
		return out, err
	}
	out.Job = r.job
	return out, nil
}

// TopicsBatchJob implements tenant.TopicBatches.
func (b TopicBatches[T]) TopicsBatchJob(ctx context.Context, id string) (tenant.TopicsBatchJob, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.TopicsBatchJob{}, err
	}
	var out tenant.TopicsBatchJob
	err := b.Sending.Host.Read(ctx, "the change of topics by search cannot be read", func(tx SendingTx) error {
		var err error
		out, err = topicsBatchIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// RunTopicsBatch implements tenant.TopicBatches. The condition is compiled
// with the time the job was made, so a relative date means the same day at
// every step. The page is read first, by the catalog's runner, and changed in
// a transaction that takes the configuration lock first, as every change of
// a row's topics does, then the job's row, and checks the job still stands
// where the page was read from.
func (b TopicBatches[T]) RunTopicsBatch(ctx context.Context, id string, now time.Time) (tenant.TopicsBatchJob, error) {
	cur, err := b.TopicsBatchJob(ctx, id)
	if err != nil {
		return cur, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return cur, err
	}
	if cur.Job.State.Ended() {
		return cur, nil
	}
	var cond query.Node
	if cur.Condition != "" {
		if cond, err = query.Parse(cur.Condition); err != nil {
			return cur, fault.Wrap(fault.Internal, err, "the condition a change of topics by search kept does not read: "+err.Error())
		}
	}
	ids, err := b.page(ctx, topicsBatchQuery(cur.Level, cond, cur.Masked, cur.Job.Created), cur.After, cur.Until, tenant.TopicsBatchPage)
	if fault.KindOf(err) == fault.Invalid {
		// The search no longer compiles (an extra attribute it names was
		// removed): no later step can run it, so the job ends failed with
		// the reason instead of failing every step for ever.
		return b.failTopicsBatch(ctx, id, "its search no longer runs: "+err.Error(), now)
	}
	if err != nil {
		return cur, err
	}
	k := b.Sending
	var out tenant.TopicsBatchJob
	err = k.Host.Write(ctx, "the change of topics by search cannot take a step", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		bj, err := topicsBatchIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = bj
		if bj.Job.State.Ended() {
			return nil
		}
		if bj.After != cur.After {
			return tenant.Precondition("the change of topics by search stands at row " + strconv.FormatInt(bj.After, 10) +
				", not where its page was read from; another runner took the step")
		}
		var changed, unchanged, full int64
		for _, rowID := range ids {
			t, path, ok, err := topicTargetByID(ctx, tx, bj.Level, rowID, bj.Masked)
			if err != nil {
				return err
			}
			if !ok {
				// Deleted since the page was read: nothing to change.
				unchanged++
				continue
			}
			ch, err := k.changeTopicsIn(ctx, tx, t, tenant.TopicChange{Path: path, Add: bj.Add, Remove: bj.Remove, By: bj.By, Masked: bj.Masked, Now: now})
			switch {
			case fault.KindOf(err) == fault.Precondition:
				// The row would hold more topics than it may: left as it is,
				// as a change of that row alone would leave it.
				full++
			case err != nil:
				return err
			case len(ch.Added) > 0 || len(ch.Removed) > 0:
				changed++
			default:
				unchanged++
			}
		}
		done := len(ids) < tenant.TopicsBatchPage
		place := bj.Until
		if !done {
			place = ids[len(ids)-1]
		}
		if _, err := tx.Exec(ctx, `UPDATE topics_batch_jobs SET after_id = ? WHERE job_id = ?`, place, id); err != nil {
			return err
		}
		// A page reaches every row its search matches now up to the highest
		// id it matched when the job was made, so it may reach rows that did
		// not match then (given the topic since, a series received into a
		// study, a row a masked key may now see): the totals grow with the
		// counts, or the jobs table's checks would refuse every later step.
		reached, counted := int64(len(ids)), changed+unchanged+full
		if _, err := tx.Exec(ctx, `UPDATE jobs SET series_done = series_done + ?, sent = sent + ?, warned = warned + ?, refused = refused + ?,
			series = CASE WHEN series_done + ? > series THEN series_done + ? ELSE series END,
			instances = CASE WHEN sent + warned + refused + ? > instances THEN sent + warned + refused + ? ELSE instances END
			WHERE id = ?`, reached, changed, unchanged, full, reached, reached, counted, counted, id); err != nil {
			return err
		}
		events, err := k.batchProgressed(ctx, tx, bj.Job, now)
		if err != nil {
			return err
		}
		if done {
			// The rows the search matched when the job was made and no longer
			// does are not the job's: its counts are of the rows it reached.
			if _, err := tx.Exec(ctx, `UPDATE jobs SET instances = sent + warned + refused, series = series_done WHERE id = ?`, id); err != nil {
				return err
			}
			after, err := jobInTx(ctx, tx, id, "")
			if err != nil {
				return err
			}
			state, reason := tenant.EndState(after.job.Counts)
			_, more, err := k.endJob(ctx, tx, after.job, state, reason, now)
			if err != nil {
				return err
			}
			events = append(events, more...)
		}
		if err := tx.WriteEvents(ctx, events...); err != nil {
			return err
		}
		out, err = topicsBatchIn(ctx, tx, id, "")
		return err
	})
	if err != nil {
		return tenant.TopicsBatchJob{}, err
	}
	return out, nil
}

// topicTargetByID reads the row of a level with the id, as a change of its
// topics names it, and its labels; false when the catalog no longer holds it,
// or, for a masked caller, when it is archived as received (Hidden's rule, as
// topicTargetIn reads it), which the search that found it had already left
// out unless it changed since.
func topicTargetByID(ctx context.Context, tx SendingTx, level string, id int64, masked bool) (topicTarget, label.Path, bool, error) {
	t := topicTarget{level: level, id: id}
	var p label.Path
	var found, received bool
	var err error
	switch level {
	case tenant.TopicSeries:
		found, err = tx.QueryRow(ctx, `SELECT patient_label, study_label, label, patient_ref, study_ref, ref, as_received FROM series WHERE id = ?`,
			[]any{id}, &p.Patient, &p.Study, &p.Series, &t.ids.Patient, &t.ids.Study, &t.ids.Series, &received)
		t.ref = t.ids.Series
	case tenant.TopicStudy:
		found, err = tx.QueryRow(ctx, `SELECT patient_label, label, patient_ref, ref, as_received FROM studies WHERE id = ?`,
			[]any{id}, &p.Patient, &p.Study, &t.ids.Patient, &t.ids.Study, &received)
		t.ref = t.ids.Study
	default:
		found, err = tx.QueryRow(ctx, `SELECT label, ref FROM patients WHERE id = ?`, []any{id}, &p.Patient, &t.ids.Patient)
		t.ref = t.ids.Patient
		if err == nil && found && masked {
			var seen bool
			seen, err = exists(ctx, tx, `SELECT 1 FROM studies AS xh WHERE xh.patient_id = ? AND NOT xh.as_received`, id)
			received = !seen
		}
	}
	if err != nil || !found || (masked && received) {
		return topicTarget{}, label.Path{}, false, err
	}
	return t, p, true, nil
}

// failTopicsBatch ends the job failed with reason, with its event, under the
// configuration lock as a step takes it, and answers it; a job ended already
// is answered as it is.
func (b TopicBatches[T]) failTopicsBatch(ctx context.Context, id, reason string, now time.Time) (tenant.TopicsBatchJob, error) {
	k := b.Sending
	var out tenant.TopicsBatchJob
	err := k.Host.Write(ctx, "the change of topics by search cannot be ended", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		bj, err := topicsBatchIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = bj
		if bj.Job.State.Ended() {
			return nil
		}
		_, events, err := k.endJob(ctx, tx, bj.Job, tenant.JobFailed, reason, now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, events...); err != nil {
			return err
		}
		out, err = topicsBatchIn(ctx, tx, id, "")
		return err
	})
	if err != nil {
		return tenant.TopicsBatchJob{}, err
	}
	return out, nil
}
