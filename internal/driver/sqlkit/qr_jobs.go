// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The retrieves a tenant's DIMSE receivers answer
// (tenant.QueryRetrieveJobs), as SQL both drivers run: a row of jobs of
// kind qr_move or qr_get, made running, and its own row of qr_jobs. No unit
// of work is queued: the receiver sends while the requestor waits (PS3.4
// C.4.2, C.4.3), and writes what it sent here as it goes.

// StartQRJob implements tenant.QueryRetrieveJobs.
func (k Sending) StartQRJob(ctx context.Context, s tenant.QRJobStart) (tenant.Job, error) {
	if err := s.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the retrieve's job cannot be made", func(tx SendingTx) error {
		if taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, s.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a job with this id exists")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, sender, patient_label, study_label, series_label, reception_id,
			receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of,
			retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series,
			series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed,
			failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
			VALUES (?, ?, '', '', '', '', '', ?, NULL, 'running', ?, '', '', ?, ?, ?, NULL, ?, '', '', '', ?, ?, ?, 0, '', '', 0,
			0, 0, ?, ?, 0, 0, 0, 0, 0, 0, 0, 0, NULL, 0, '', '', 0)`,
			s.ID, string(s.Kind), s.Receiver, k.D.Bool(false), k.D.Time(s.Now), k.D.Time(s.Now), k.D.Time(s.Now), k.D.Time(s.Now),
			k.D.Bool(true), k.D.Bool(true), k.D.Bool(true), s.Instances, s.Bytes); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO qr_jobs (job_id, calling_ae, address, destination, level) VALUES (?, ?, ?, ?, ?)`,
			s.ID, s.CallingAE, s.Address, s.Destination, s.Level); err != nil {
			return err
		}
		r, err := jobInTx(ctx, tx, s.ID, "")
		if err != nil {
			return err
		}
		e, err := tenant.JobStepEvent("", r.job, s.Now)
		if err != nil {
			return err
		}
		out = r.job
		return tx.WriteEvents(ctx, e)
	})
	return out, err
}

// qrJobIn reads a retrieve's job with the lock given, or NotFound for none
// or for a job of another kind.
func qrJobIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.QRJob, error) {
	var out tenant.QRJob
	found, err := tx.QueryRow(ctx, `SELECT calling_ae, address, destination, level FROM qr_jobs WHERE job_id = ?`, []any{id},
		&out.CallingAE, &out.Address, &out.Destination, &out.Level)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no retrieve's job with this id")
	}
	r, err := jobInTx(ctx, tx, id, lock)
	if err != nil {
		return out, err
	}
	out.Job = r.job
	return out, nil
}

// QRJob implements tenant.QueryRetrieveJobs.
func (k Sending) QRJob(ctx context.Context, id string) (tenant.QRJob, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.QRJob{}, err
	}
	var out tenant.QRJob
	err := k.Host.Read(ctx, "the retrieve's job cannot be read", func(tx SendingTx) error {
		var err error
		out, err = qrJobIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// RecordQRJob implements tenant.QueryRetrieveJobs.
func (k Sending) RecordQRJob(ctx context.Context, p tenant.QRJobProgress) (tenant.Job, error) {
	if err := p.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the retrieve's progress cannot be written", func(tx SendingTx) error {
		qj, err := qrJobIn(ctx, tx, p.ID, k.D.Lock)
		if err != nil {
			return err
		}
		if qj.Job.State.Ended() {
			return tenant.Precondition("the retrieve's job has ended " + string(qj.Job.State) + "; it writes nothing more")
		}
		r, err := jobInTx(ctx, tx, p.ID, "")
		if err != nil {
			return err
		}
		listed, notListed := r.listed, int64(0)
		for _, f := range p.Failures {
			if listed >= int64(p.Kept) {
				notListed++
				continue
			}
			var seriesID int64
			if _, err := tx.QueryRow(ctx, `SELECT id FROM series WHERE patient_label = ? AND study_label = ? AND label = ?`,
				[]any{f.Path.Patient, f.Path.Study, f.Path.Series}, &seriesID); err != nil {
				return err
			}
			// An instance fails once in a retrieve; a second row of it is
			// the same failure, so it is kept once.
			n, err := tx.Exec(ctx, `INSERT INTO job_failures (job_id, patient_label, study_label, series_label, sop_instance_uid,
				series_id, warning, code, peer_status, sop_class_uid, transfer_syntax_uid, detail, at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, p.ID, f.Path.Patient, f.Path.Study, f.Path.Series,
				f.SOPInstanceUID, seriesID, k.D.Bool(!f.Code.Refused()), string(f.Code), f.PeerStatus, f.SOPClassUID,
				f.TransferSyntaxUID, f.Detail, k.D.Time(f.Time))
			if err != nil {
				return err
			}
			listed += n
		}
		c := qj.Job.Counts
		sent, warned, refused := c.InstancesSent+p.Sent, c.InstancesWarned+p.Warned, c.InstancesRefused+p.Refused
		sentBytes, warnedBytes, refusedBytes := c.BytesSent+p.SentBytes, c.BytesWarned+p.WarnedBytes, c.BytesRefused+p.RefusedBytes
		// What a retrieve sends is what it planned; an instance counted past
		// it (one the catalog gained between the plan and its send) grows the
		// totals rather than refuse the write.
		instances := max(c.Instances, sent+warned+refused)
		bytes := max(c.Bytes, sentBytes+warnedBytes+refusedBytes)
		if _, err := tx.Exec(ctx, `UPDATE jobs SET sent = ?, sent_bytes = ?, warned = ?, warned_bytes = ?, refused = ?, refused_bytes = ?,
			instances = ?, bytes = ?, failures_listed = ?, failures_not_listed = failures_not_listed + ? WHERE id = ?`,
			sent, sentBytes, warned, warnedBytes, refused, refusedBytes, instances, bytes, listed, notListed, p.ID); err != nil {
			return err
		}
		events, err := k.batchProgressed(ctx, tx, qj.Job, p.Now)
		if err != nil {
			return err
		}
		after, err := jobInTx(ctx, tx, p.ID, "")
		if err != nil {
			return err
		}
		out = after.job
		return tx.WriteEvents(ctx, events...)
	})
	return out, err
}

// EndQRJob implements tenant.QueryRetrieveJobs.
func (k Sending) EndQRJob(ctx context.Context, e tenant.QRJobEnd, audit master.AuditEntry) (tenant.Job, error) {
	if err := e.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the retrieve's job cannot be ended", func(tx SendingTx) error {
		qj, err := qrJobIn(ctx, tx, e.ID, k.D.Lock)
		if err != nil {
			return err
		}
		out = qj.Job
		if qj.Job.State.Ended() {
			// Failed by FailQRJobs while it ran: the end stays, and the
			// retrieve's own entry, which says what it sent, is kept.
			return tx.Audited(ctx, audit, nil)
		}
		ended, events, err := k.endJob(ctx, tx, qj.Job, e.State, e.Reason, e.Now)
		if err != nil {
			return err
		}
		out = ended
		if err := tx.WriteEvents(ctx, events...); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	return out, err
}

// FailQRJobs implements tenant.QueryRetrieveJobs.
func (k Sending) FailQRJobs(ctx context.Context, receiver, reason string, now time.Time, entry func(tenant.QRJob) master.AuditEntry) (int64, error) {
	if err := tenant.ValidateName("receiver", receiver); err != nil {
		return 0, err
	}
	if entry == nil {
		return 0, fault.New(fault.Internal, "the retrieves of a receiver are failed without their audit entries")
	}
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	var failed int64
	err := k.Host.Write(ctx, "the receiver's retrieves cannot be failed", func(tx SendingTx) error {
		failed = 0
		var ids []string
		if err := tx.Query(ctx, `SELECT id FROM jobs WHERE kind IN ('qr_move', 'qr_get') AND receiver = ? AND `+k.D.NotEnded+` ORDER BY id`,
			[]any{receiver}, func(r Row) error {
				var id string
				err := r.Scan(&id)
				ids = append(ids, id)
				return err
			}); err != nil {
			return err
		}
		var events []tenant.EventRecord
		for _, id := range ids {
			qj, err := qrJobIn(ctx, tx, id, k.D.Lock)
			if err != nil {
				return err
			}
			if qj.Job.State.Ended() {
				continue
			}
			ended, e, err := k.endJob(ctx, tx, qj.Job, tenant.JobFailed, reason, now)
			if err != nil {
				return err
			}
			qj.Job = ended
			a := entry(qj)
			if err := a.Validate(); err != nil {
				return err
			}
			if err := tx.Audited(ctx, a, nil); err != nil {
				return err
			}
			events = append(events, e...)
			failed++
		}
		return tx.WriteEvents(ctx, events...)
	})
	return failed, err
}

// QRJobReceivers implements tenant.QueryRetrieveJobs.
func (k Sending) QRJobReceivers(ctx context.Context) ([]string, error) {
	var out []string
	err := k.Host.Read(ctx, "the receivers of the running retrieves cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT DISTINCT receiver FROM jobs WHERE kind IN ('qr_move', 'qr_get') AND `+k.D.NotEnded+` ORDER BY receiver`,
			nil, func(r Row) error {
				var name string
				err := r.Scan(&name)
				out = append(out, name)
				return err
			})
	})
	return out, err
}
