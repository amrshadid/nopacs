// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CreateSendJobs implements tenant.SendBatches: every job is made as
// CreateJob makes a send job, in one transaction, with the batch's one
// audit entry written last.
func (k Sending) CreateSendJobs(ctx context.Context, jobs []tenant.NewJob, audit master.AuditEntry, guard tenant.Guard) ([]tenant.Job, error) {
	if len(jobs) == 0 || len(jobs) > tenant.MaxSendBatch {
		return nil, fault.New(fault.Invalid, "a batch send makes 1 to "+strconv.Itoa(tenant.MaxSendBatch)+" jobs")
	}
	seen := make(map[string]bool, len(jobs))
	for i, j := range jobs {
		if err := j.Validate(); err != nil {
			return nil, err
		}
		if j.KindOrSend() != tenant.JobSend || j.Sender != jobs[0].Sender {
			return nil, fault.New(fault.Invalid, "every job of a batch send is a send job to the same sender")
		}
		if seen[j.ID] {
			return nil, fault.New(fault.Invalid, "job "+strconv.Itoa(i+1)+" of the batch repeats an id")
		}
		seen[j.ID] = true
	}
	if err := audit.Validate(); err != nil {
		return nil, err
	}
	var out []tenant.Job
	err := k.Host.Write(ctx, "the jobs cannot be made", func(tx SendingTx) error {
		out = make([]tenant.Job, 0, len(jobs))
		has, err := k.lockSender(ctx, tx, jobs[0].Sender)
		if err != nil {
			return err
		}
		if !has {
			return tenant.Precondition("the tenant has no sender named " + jobs[0].Sender)
		}
		events := make([]tenant.EventRecord, 0, len(jobs))
		for i, j := range jobs {
			taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, j.ID)
			if err != nil {
				return err
			}
			if taken {
				return fault.New(fault.Conflict, "a job with the id of job "+strconv.Itoa(i+1)+" of the batch exists")
			}
			if held, err := targetExists(ctx, tx, j.Target); err != nil || !held {
				if err != nil {
					return err
				}
				return notFound("target " + strconv.Itoa(i+1) + ": the tenant holds no " + targetLevel(j.Target) + " with these labels")
			}
			job, e, err := k.insertJob(ctx, tx, newJob{kind: tenant.JobSend, id: j.ID, sender: j.Sender, keyID: audit.KeyID,
				target: j.Target, created: j.Created, bound: j.Created, retryListed: true, masked: tenant.MaskedJob(audit)})
			if err != nil {
				return err
			}
			out = append(out, job)
			events = append(events, *e)
		}
		if err := tx.WriteEvents(ctx, events...); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// fillSendPaused gives a send job not ended whether a person paused it.
func fillSendPaused(ctx context.Context, tx SendingTx, j *tenant.Job) error {
	if j.State.Ended() {
		return nil
	}
	var one int
	found, err := tx.QueryRow(ctx, `SELECT 1 FROM send_job_pauses WHERE job_id = ?`, []any{j.ID}, &one)
	j.Paused = found
	return err
}

// sendJobUnits is the condition on work's id that names a send job's
// units not ended: its listing unit and the units of its series not ended.
const sendJobUnits = `(id = (SELECT list_work FROM jobs WHERE id = ?)
	OR id IN (SELECT work_id FROM job_series WHERE job_id = ? AND ended = ?))`

// PauseSendJob implements tenant.SendBatches. A pause moves the job's
// queued units past any claim (tenant.PausedUntil); a resume makes them due
// now. A unit leased when the pause lands sees it at its next record of
// progress and is given back (ReleaseJobUnit, which makes it due now when
// the job was resumed meanwhile).
func (k Sending) PauseSendJob(ctx context.Context, id string, paused bool, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the send job cannot be paused or resumed", func(tx SendingTx) error {
		r, err := jobInTx(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = r.job
		switch {
		case r.job.Kind != tenant.JobSend:
			return tenant.Precondition("only a send job or a batch delete job pauses in this version; this job is of kind " + string(r.job.Kind))
		case r.job.State.Ended():
			return tenant.Precondition("the job has ended " + string(r.job.State) + "; only a job queued or running is paused or resumed")
		}
		if r.job.Paused != paused {
			if paused {
				if _, err := tx.Exec(ctx, `INSERT INTO send_job_pauses (job_id, paused_at) VALUES (?, ?)`, id, k.D.Time(now)); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE work SET due = ?, updated = ? WHERE state = 'queued' AND `+sendJobUnits,
					k.D.Time(tenant.PausedUntil), k.D.Time(now), id, id, k.D.Bool(false)); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(ctx, `DELETE FROM send_job_pauses WHERE job_id = ?`, id); err != nil {
					return err
				}
				// Only the units the pause moved: one waiting out a
				// temporary failure keeps its wait.
				if _, err := tx.Exec(ctx, `UPDATE work SET due = ?, updated = ? WHERE state = 'queued' AND due >= ? AND `+sendJobUnits,
					k.D.Time(now), k.D.Time(now), k.D.Time(tenant.PausedUntil), id, id, k.D.Bool(false)); err != nil {
					return err
				}
				if tenant.MaskedJob(audit) && !r.job.Masked {
					// The data goes again because a masked key asked, so its
					// sender is held to the key's rule from here on, as a
					// retry's is.
					if _, err := tx.Exec(ctx, `UPDATE jobs SET masked = ? WHERE id = ?`, k.D.Bool(true), id); err != nil {
						return err
					}
					out.Masked = true
				}
			}
			out.Paused = paused
		}
		return tx.Audited(ctx, audit, guard)
	})
	return out, err
}
