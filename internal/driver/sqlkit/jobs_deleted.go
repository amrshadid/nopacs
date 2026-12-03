package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// hiddenSeriesOf fills the labels, storage and series of s, a job's series a
// delete hid whole, from its hidden row. A series hidden by no delete still
// held (its delete purged) keeps them empty: its unit then meets no
// instance, held or deleted, and ends, its instances not answered staying
// remaining.
func hiddenSeriesOf(ctx context.Context, tx SendingTx, s *jobSeriesRow) error {
	_, err := tx.QueryRow(ctx, hiddenSeriesSQL, []any{s.seriesID}, &s.series.Path.Patient, &s.series.Path.Study, &s.series.Path.Series,
		&s.series.Storage, &s.seriesUID)
	return err
}

// DeletedPage returns the statement and arguments of a page of the
// instances of a job's series' stream that a committed delete hid, after
// the SOP Instance UID after: the stream's bound (SendingDialect.stream)
// over hidden_instances, of the corrections that name the series, in the
// stream's order.
func (d SendingDialect) DeletedPage(j tenant.Job, bound time.Time, seriesID int64, patient, seriesUID, startAfter, after string,
	limit int) (string, []any) {
	cond := "h.series_id = ?"
	args := []any{label.Fold(patient), seriesUID, seriesID}
	if j.ReceptionID != "" {
		cond += " AND h.reception_id = ?"
		args = append(args, j.ReceptionID)
	} else {
		cond += " AND h.held_at <= ?"
		args = append(args, d.Time(bound))
	}
	cond += ` AND (h.sop_instance_uid > ? OR h.sop_instance_uid IN (SELECT sop_instance_uid FROM job_resends
		WHERE job_id = ? AND series_id = ?)) AND h.sop_instance_uid > ? ORDER BY h.sop_instance_uid LIMIT ?`
	return deletedStreamSQL + cond, append(args, startAfter, j.ID, seriesID, after, limit)
}

// DeletedJobInstances implements tenant.JobWork.
func (k Sending) DeletedJobInstances(ctx context.Context, fence tenant.WorkFence, after string, limit int) ([]tenant.SeriesInstance, error) {
	if err := fence.Validate(); err != nil {
		return nil, err
	}
	if after != "" {
		if err := tenant.ValidateInstanceUID(after); err != nil {
			return nil, err
		}
	}
	if limit < 1 || limit > tenant.MaxJobInstancePage {
		return nil, fault.New(fault.Invalid, "a page of a job's instances is 1 to 1000")
	}
	var out []tenant.SeriesInstance
	err := k.Host.Read(ctx, "the job's deleted instances cannot be read", func(tx SendingTx) error {
		out = nil
		s, found, err := jobSeriesOf(ctx, tx, fence.ID, "")
		if err != nil {
			return err
		}
		if !found {
			return errNotJobUnit()
		}
		if s.seriesUID == "" {
			return nil // hidden by a delete purged since: nothing left to list
		}
		r, err := jobInTx(ctx, tx, s.jobID, "")
		if err != nil {
			return err
		}
		query, args := k.D.DeletedPage(r.job, r.bound, s.seriesID, s.series.Path.Patient, s.seriesUID, s.startAfter, after, limit)
		return tx.Query(ctx, query, args, func(row Row) error {
			var in tenant.SeriesInstance
			var held DBTime
			err := row.Scan(&in.SOPInstanceUID, &in.ReceptionID, &in.Size, &held)
			in.Held = held.T
			out = append(out, in)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
