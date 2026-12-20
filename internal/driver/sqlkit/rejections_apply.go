// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Applying a rejection: its job, the match of its targets against the
// catalog, the outcome of each, and its end. Each change is one write
// transaction that locks the rejection's row first.

// StartRejection implements tenant.Rejections. The job takes the
// rejection's id: one job per rejection, so a start run again finds it.
func (k Sending) StartRejection(ctx context.Context, id string, now time.Time) (tenant.Rejection, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Rejection{}, notFound("the tenant has no rejection with this id")
	}
	var out tenant.Rejection
	err := k.Host.Write(ctx, "the rejection cannot be started", func(tx SendingTx) error {
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = r
		if r.State != tenant.RejectionApplying || r.JobID != "" {
			return nil
		}
		// One at a time, as a batch delete runs: each note is bounded
		// (rejection.max-targets), so the deletes a caller's notes make at
		// once are too (OWASP API4:2023).
		busy, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE kind = 'rejection' AND `+k.D.NotEnded)
		if err != nil {
			return err
		}
		if busy {
			return tenant.Precondition("the tenant has a rejection's job not ended; one runs at a time")
		}
		total := r.Total()
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
			receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
			retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
			series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
			failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
			VALUES (?, 'rejection', '', '', ?, '', ?, ?, NULL, 'running', ?, '', '', ?, ?, ?, NULL, ?, '', '', '', ?, ?, ?, 0, '', '', 0,
			0, 0, ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
			r.ID, r.StudyLabel, r.ReceptionID, r.Receiver, k.D.Bool(false), k.D.Time(now), k.D.Time(now), k.D.Time(now), k.D.Time(now),
			k.D.Bool(true), k.D.Bool(true), k.D.Bool(true), total); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rejections SET job_id = ?, changed = ? WHERE id = ?`, r.ID, k.D.Time(now), r.ID); err != nil {
			return err
		}
		j, err := jobInTx(ctx, tx, r.ID, "")
		if err != nil {
			return err
		}
		e, err := tenant.JobStepEvent("", j.job, now)
		if err != nil {
			return err
		}
		out.JobID = r.ID
		return tx.WriteEvents(ctx, e)
	})
	return out, err
}

// MatchRejectionTargets implements tenant.Rejections. The receiver an
// instance arrived through is its reception's.
func (k Sending) MatchRejectionTargets(ctx context.Context, id string) ([]tenant.RejectionMatch, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return nil, notFound("the tenant has no rejection with this id")
	}
	var out []tenant.RejectionMatch
	err := k.Host.Read(ctx, "the rejection's targets cannot be matched", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT t.ord, t.study_uid, t.series_uid, t.instance_uid, t.outcome, coalesce(s.study_uid, ''),
			coalesce(s.series_uid, ''), coalesce(s.patient_label, ''), coalesce(s.study_label, ''), coalesce(s.label, ''),
			coalesce(s.instances, 0), coalesce(p.receiver, s.receiver, '')
			FROM rejection_targets AS t LEFT JOIN instances AS i ON i.sop_instance_uid = t.instance_uid
			LEFT JOIN series AS s ON s.id = i.series_id LEFT JOIN receptions AS p ON p.id = i.reception_id
			WHERE t.rejection_id = ? AND t.outcome IN ('', 'pending') AND t.correction_id = '' ORDER BY t.ord`, []any{id},
			func(r Row) error {
				var m tenant.RejectionMatch
				var o string
				err := r.Scan(&m.Target.Ord, &m.Target.Ref.StudyUID, &m.Target.Ref.SeriesUID, &m.Target.Ref.InstanceUID, &o,
					&m.StudyUID, &m.SeriesUID, &m.Path.Patient, &m.Path.Study, &m.Path.Series, &m.SeriesInstances, &m.Receiver)
				m.Target.Outcome, m.Found = tenant.RejectionOutcome(o), m.SeriesUID != ""
				out = append(out, m)
				return err
			})
	})
	return out, err
}

// jobCountsOf returns what an outcome adds to a rejection job's counts:
// sent for a target hidden, refused for one that could not be.
func jobCountsOf(o tenant.RejectionOutcome) (sent, refused int64) {
	switch {
	case o == tenant.RejectionTargetApplied:
		return 1, 0
	case o.Refused():
		return 0, 1
	}
	return 0, 0
}

// bumpRejectionJob adds to the counts of a rejection's job while it runs.
func (k Sending) bumpRejectionJob(ctx context.Context, tx SendingTx, jobID string, sent, refused int64) error {
	if jobID == "" || (sent == 0 && refused == 0) {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE jobs SET sent = sent + ?, refused = refused + ? WHERE id = ? AND ended = ?`, sent, refused, jobID,
		k.D.Bool(false))
	return err
}

// DecideRejectionTargets implements tenant.Rejections.
func (k Sending) DecideRejectionTargets(ctx context.Context, id string, decisions []tenant.RejectionDecision, now time.Time) error {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return notFound("the tenant has no rejection with this id")
	}
	for _, d := range decisions {
		if d.Ord < 1 || d.Ord > tenant.MaxRejectionTargets || d.Outcome == tenant.RejectionUndecided || d.Outcome == tenant.RejectionTargetUndone {
			return tenant.Precondition("a rejection's target is decided by its place and an outcome")
		}
		if (d.Outcome == tenant.RejectionBlocked) != (d.Blocker != "") ||
			(d.Blocker != "" && tenant.ValidateCorrectionID(d.Blocker) != nil) {
			return tenant.Precondition("a blocked target, and only one, names the correction that blocked it")
		}
	}
	return k.Host.Write(ctx, "the rejection's targets cannot be decided", func(tx SendingTx) error {
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		var sent, refused int64
		for _, d := range decisions {
			var old string
			found, err := tx.QueryRow(ctx, `SELECT outcome FROM rejection_targets WHERE rejection_id = ? AND ord = ?`, []any{id, d.Ord}, &old)
			if err != nil {
				return err
			}
			if !found || (old != "" && old != string(tenant.RejectionPending)) || old == string(d.Outcome) {
				continue
			}
			// A blocked target names its blocker where an applied one names
			// its delete; it is never matched again (outcome decided), and
			// what reads correction_id as a delete of the rejection reads only
			// applied targets.
			q, args := `UPDATE rejection_targets SET outcome = ?, patient_label = ?, study_label = ?, series_label = ?
				WHERE rejection_id = ? AND ord = ?`, []any{string(d.Outcome), d.Path.Patient, d.Path.Study, d.Path.Series, id, d.Ord}
			if d.Outcome == tenant.RejectionBlocked {
				q, args = `UPDATE rejection_targets SET outcome = ?, correction_id = ?, patient_label = ?, study_label = ?, series_label = ?
					WHERE rejection_id = ? AND ord = ? AND correction_id = ''`, []any{string(d.Outcome), d.Blocker, d.Path.Patient, d.Path.Study,
					d.Path.Series, id, d.Ord}
			}
			if n, err := tx.Exec(ctx, q, args...); err != nil || n == 0 {
				if err != nil {
					return err
				}
				continue
			}
			s, f := jobCountsOf(d.Outcome)
			sent, refused = sent+s, refused+f
		}
		if _, err := tx.Exec(ctx, `UPDATE rejections SET changed = ? WHERE id = ?`, k.D.Time(now), id); err != nil {
			return err
		}
		return k.bumpRejectionJob(ctx, tx, r.JobID, sent, refused)
	})
}

// SettleRejectionTargets implements tenant.Rejections. A delete undone by
// a person before its target was settled leaves the target undone.
func (k Sending) SettleRejectionTargets(ctx context.Context, id string, now time.Time) (int, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return 0, notFound("the tenant has no rejection with this id")
	}
	settled := 0
	err := k.Host.Write(ctx, "the rejection's targets cannot be settled", func(tx SendingTx) error {
		settled = 0
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		type waiting struct {
			ord   int
			path  label.Path
			state corr.State
		}
		var rows []waiting
		if err := tx.Query(ctx, `SELECT t.ord, c.patient_label, c.study_label, c.series_label, c.state FROM rejection_targets AS t
			JOIN corrections AS c ON c.id = t.correction_id WHERE t.rejection_id = ? AND t.correction_id <> '' AND t.outcome IN ('', 'pending')
			ORDER BY t.ord`, []any{id}, func(row Row) error {
			var w waiting
			var state string
			err := row.Scan(&w.ord, &w.path.Patient, &w.path.Study, &w.path.Series, &state)
			w.state = corr.State(state)
			rows = append(rows, w)
			return err
		}); err != nil {
			return err
		}
		var sent int64
		for _, w := range rows {
			var err error
			switch {
			case w.state.Published():
				_, err = tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'applied', patient_label = ?, study_label = ?,
					series_label = ? WHERE rejection_id = ? AND ord = ?`, w.path.Patient, w.path.Study, w.path.Series, id, w.ord)
				sent++
			case w.state == corr.StateUndone:
				_, err = tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'undone' WHERE rejection_id = ? AND ord = ?`, id, w.ord)
			case w.state == corr.StateAbandoned:
				_, err = tx.Exec(ctx, `UPDATE rejection_targets SET correction_id = '' WHERE rejection_id = ? AND ord = ?`, id, w.ord)
			default:
				continue
			}
			if err != nil {
				return err
			}
			settled++
		}
		if settled == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE rejections SET changed = ? WHERE id = ?`, k.D.Time(now), id); err != nil {
			return err
		}
		return k.bumpRejectionJob(ctx, tx, r.JobID, sent, 0)
	})
	return settled, err
}

// ExpireRejectionTargets implements tenant.Rejections.
func (k Sending) ExpireRejectionTargets(ctx context.Context, now time.Time) ([]tenant.Rejection, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return nil, err
	}
	var out []tenant.Rejection
	err := k.Host.Write(ctx, "the rejection's pending targets cannot be expired", func(tx SendingTx) error {
		out = nil
		var ids []string
		if err := tx.Query(ctx, `SELECT id FROM rejections WHERE state IN ('applying', 'applied') AND pending_until <= ? AND EXISTS
			(SELECT 1 FROM rejection_targets AS t WHERE t.rejection_id = rejections.id AND t.outcome = 'pending' AND t.correction_id = '')
			ORDER BY id LIMIT 100`, []any{k.D.Time(now)}, func(r Row) error {
			var id string
			err := r.Scan(&id)
			ids = append(ids, id)
			return err
		}); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := rejectionIn(ctx, tx, id, k.D.Lock)
			if err != nil {
				return err
			}
			n, err := tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'not_found' WHERE rejection_id = ? AND outcome = 'pending'
				AND correction_id = ''`, id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE rejections SET changed = ? WHERE id = ?`, k.D.Time(now), id); err != nil {
				return err
			}
			if err := k.bumpRejectionJob(ctx, tx, r.JobID, 0, n); err != nil {
				return err
			}
			if err := fillRejection(ctx, tx, &r); err != nil {
				return err
			}
			r.Changed = now
			e, err := tenant.NewRejectionEvent(tenant.EventRejectionExpired, r, now)
			if err != nil {
				return err
			}
			if err := tx.WriteEvents(ctx, e); err != nil {
				return err
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// FinishRejection implements tenant.Rejections. The job ends counting the
// targets decided: a pending one waits on past it, decided by an arrival
// or by its window's end.
func (k Sending) FinishRejection(ctx context.Context, id string, ignored string, now time.Time, audit *master.AuditEntry) (tenant.Rejection, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Rejection{}, notFound("the tenant has no rejection with this id")
	}
	if audit != nil {
		if err := audit.Validate(); err != nil {
			return tenant.Rejection{}, err
		}
	}
	var out tenant.Rejection
	err := k.Host.Write(ctx, "the rejection cannot be finished", func(tx SendingTx) error {
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = r
		if r.State != tenant.RejectionApplying {
			return nil
		}
		state, typ := tenant.RejectionApplied, tenant.EventRejectionApplied
		if ignored != "" {
			state, typ = tenant.RejectionIgnored, tenant.EventRejectionIgnored
		}
		if _, err := tx.Exec(ctx, `UPDATE rejections SET state = ?, ignored_reason = ?, changed = ? WHERE id = ?`, string(state), ignored,
			k.D.Time(now), id); err != nil {
			return err
		}
		var events []tenant.EventRecord
		if r.JobID != "" {
			j, err := jobInTx(ctx, tx, r.JobID, k.D.Lock)
			if err != nil {
				return err
			}
			if !j.job.State.Ended() {
				c := j.job.Counts
				if _, err := tx.Exec(ctx, `UPDATE jobs SET instances = ? WHERE id = ?`, c.InstancesSent+c.InstancesRefused, r.JobID); err != nil {
					return err
				}
				c.Instances = c.InstancesSent + c.InstancesRefused
				jobState, reason := tenant.EndState(c)
				if ignored != "" {
					jobState, reason = tenant.JobFailed, ignored
				}
				_, ev, err := k.endJob(ctx, tx, j.job, jobState, reason, now)
				if err != nil {
					return err
				}
				events = append(events, ev...)
			}
		}
		out.State, out.IgnoredReason, out.Changed = state, ignored, now
		e, err := tenant.NewRejectionEvent(typ, out, now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, append(events, e)...); err != nil {
			return err
		}
		if audit == nil {
			return nil
		}
		return tx.Audited(ctx, *audit, nil)
	})
	return out, err
}

// UndoneRejection implements tenant.Rejections.
func (k Sending) UndoneRejection(ctx context.Context, id string, now time.Time, audit *master.AuditEntry, guard tenant.Guard) (tenant.Rejection, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Rejection{}, notFound("the tenant has no rejection with this id")
	}
	if audit != nil {
		if err := audit.Validate(); err != nil {
			return tenant.Rejection{}, err
		}
	}
	var out tenant.Rejection
	err := k.Host.Write(ctx, "the rejection cannot be recorded undone", func(tx SendingTx) error {
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		audited := func() error {
			if audit == nil {
				return nil
			}
			return tx.Audited(ctx, *audit, guard)
		}
		out = r
		if r.State == tenant.RejectionUndone {
			return audited()
		}
		if r.State == tenant.RejectionIgnored {
			return tenant.Precondition("an ignored rejection hid nothing to undo")
		}
		standing, err := exists(ctx, tx, `SELECT 1 FROM corrections WHERE rejection_id = ? AND state NOT IN ('undone', 'abandoned')`, id)
		if err != nil {
			return err
		}
		if standing {
			return tenant.Precondition("a delete of the rejection is neither undone nor abandoned")
		}
		if out, err = k.undoneIn(ctx, tx, r, now); err != nil {
			return err
		}
		return audited()
	})
	return out, err
}

// UndoneRejectionTargets implements tenant.Rejections.
func (k Sending) UndoneRejectionTargets(ctx context.Context, id string, now time.Time) (tenant.Rejection, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Rejection{}, notFound("the tenant has no rejection with this id")
	}
	var out tenant.Rejection
	err := k.Host.Write(ctx, "the rejection's undone targets cannot be recorded", func(tx SendingTx) error {
		r, err := rejectionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = r
		if r.State != tenant.RejectionApplying && r.State != tenant.RejectionApplied {
			return nil
		}
		n, err := tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'undone' WHERE rejection_id = ? AND outcome = 'applied'
			AND correction_id IN (SELECT id FROM corrections WHERE rejection_id = ? AND state = 'undone')`, id, id)
		if err != nil {
			return err
		}
		standing, err := exists(ctx, tx, `SELECT 1 FROM corrections WHERE rejection_id = ? AND state NOT IN ('undone', 'abandoned')`, id)
		if err != nil {
			return err
		}
		if !standing {
			out, err = k.undoneIn(ctx, tx, r, now)
			return err
		}
		if n == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE rejections SET changed = ? WHERE id = ?`, k.D.Time(now), id); err != nil {
			return err
		}
		if err := fillRejection(ctx, tx, &out); err != nil {
			return err
		}
		out.Changed = now
		return nil
	})
	return out, err
}

// undoneIn records r, locked in tx with no delete of it standing, undone:
// each target a delete covered undone (a blocked one names its blocker, not
// a delete of r, and keeps its outcome), each still waiting not_found, its
// job canceled, with its event.
func (k Sending) undoneIn(ctx context.Context, tx SendingTx, r tenant.Rejection, now time.Time) (tenant.Rejection, error) {
	id, out := r.ID, r
	if _, err := tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'undone' WHERE rejection_id = ? AND correction_id <> ''
		AND outcome <> 'blocked'`, id); err != nil {
		return out, err
	}
	if _, err := tx.Exec(ctx, `UPDATE rejection_targets SET outcome = 'not_found' WHERE rejection_id = ? AND outcome IN ('', 'pending')`,
		id); err != nil {
		return out, err
	}
	if _, err := tx.Exec(ctx, `UPDATE rejections SET state = 'undone', changed = ? WHERE id = ?`, k.D.Time(now), id); err != nil {
		return out, err
	}
	var events []tenant.EventRecord
	if r.JobID != "" {
		j, err := jobInTx(ctx, tx, r.JobID, k.D.Lock)
		if err != nil {
			return out, err
		}
		if !j.job.State.Ended() {
			_, ev, err := k.endJob(ctx, tx, j.job, tenant.JobCanceled, tenant.JobReasonCanceled, now)
			if err != nil {
				return out, err
			}
			events = append(events, ev...)
		}
	}
	if err := fillRejection(ctx, tx, &out); err != nil {
		return out, err
	}
	out.State, out.Changed = tenant.RejectionUndone, now
	e, err := tenant.NewRejectionEvent(tenant.EventRejectionWithdrawn, out, now)
	if err != nil {
		return out, err
	}
	return out, tx.WriteEvents(ctx, append(events, e)...)
}
