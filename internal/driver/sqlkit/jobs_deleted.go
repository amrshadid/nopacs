// SPDX-License-Identifier: Apache-2.0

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
// held (its delete purged) keeps them empty, and purgedSeriesOf reads them
// from the purge's record.
func hiddenSeriesOf(ctx context.Context, tx SendingTx, s *jobSeriesRow) error {
	_, err := tx.QueryRow(ctx, hiddenSeriesSQL, []any{s.seriesID}, &s.series.Path.Patient, &s.series.Path.Study, &s.series.Path.Series,
		&s.series.Storage, &s.seriesUID)
	return err
}

// purgedSeriesOf fills the labels, storage and series of s, a job's series a
// delete hid whole whose purge has since dropped the hidden rows, from the
// correction that deleted it: instance_revisions records, for each instance a
// purge removed, the id and Series Instance UID of the series it was held in,
// and the correction records the series' labels and storage. A series no
// purge of a delete recorded (one that never existed) keeps them empty, its
// unit meeting no instance.
func purgedSeriesOf(ctx context.Context, tx SendingTx, s *jobSeriesRow) error {
	_, err := tx.QueryRow(ctx, purgedSeriesSQL, []any{s.seriesID}, &s.series.Path.Patient, &s.series.Path.Study, &s.series.Path.Series,
		&s.series.Storage, &s.seriesUID)
	return err
}

// streamPlace is the condition a job puts on where a deleted instance was
// held, on the rows of the table aliased a: a forward job's own reception,
// any other job's bound on the held time.
func (d SendingDialect) streamPlace(a string, j tenant.Job, bound time.Time) (string, any) {
	if j.ReceptionID != "" {
		return a + ".reception_id = ?", j.ReceptionID
	}
	return a + ".held_at <= ?", d.Time(bound)
}

// firstPlace is the condition that keeps, of the rows of one instance under
// one series that table holds (one per delete), the first delete's among
// those the job's own condition passes: a row another arrival's delete
// wrote, which the job's condition refuses, never hides the job's own.
func (d SendingDialect) firstPlace(a, table string, j tenant.Job, bound time.Time) (string, []any) {
	place, arg := d.streamPlace("x", j, bound)
	return ` AND NOT EXISTS (SELECT 1 FROM ` + table + ` AS x WHERE x.sop_instance_uid = ` + a + `.sop_instance_uid
		AND x.series_id = ` + a + `.series_id AND x.correction_id < ` + a + `.correction_id AND ` + place + `)`, []any{arg}
}

// RevisedPage is DeletedPage over purged_instances: the statement and
// arguments of a page of the instances of a job's series' stream that a
// delete's purge removed, in the stream's order, whose hidden rows are gone.
// An instance deleted more than once under the series is listed once, by the
// first delete whose place the job's condition passes; one the catalog
// holds again is not listed.
func (d SendingDialect) RevisedPage(j tenant.Job, bound time.Time, seriesID int64, startAfter, after string, limit int) (string, []any) {
	place, arg := d.streamPlace("r", j, bound)
	first, firstArgs := d.firstPlace("r", "purged_instances", j, bound)
	cond := "r.series_id = ? AND " + place + first
	args := append([]any{seriesID, arg}, firstArgs...)
	cond += ` AND (r.sop_instance_uid > ? OR r.sop_instance_uid IN (SELECT sop_instance_uid FROM job_resends
		WHERE job_id = ? AND series_id = ?)) AND r.sop_instance_uid > ? ORDER BY r.sop_instance_uid LIMIT ?`
	return revisedStreamSQL + cond, append(args, startAfter, j.ID, seriesID, after, limit)
}

// DeletedPage returns the statement and arguments of a page of the
// instances of a job's series' stream that a committed delete hid, after
// the SOP Instance UID after: the stream's bound (SendingDialect.stream)
// over hidden_instances, of the corrections that name the series, in the
// stream's order. Of an instance two deletes hid under the series, the
// first delete's row the job's condition passes is the one.
func (d SendingDialect) DeletedPage(j tenant.Job, bound time.Time, seriesID int64, patient, seriesUID, startAfter, after string,
	limit int) (string, []any) {
	place, arg := d.streamPlace("h", j, bound)
	first, firstArgs := d.firstPlace("h", "hidden_instances", j, bound)
	cond := "h.series_id = ? AND " + place + first
	args := append([]any{label.Fold(patient), seriesUID, seriesID, arg}, firstArgs...)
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
		hidden, err := deletedRows(ctx, tx, query, args)
		if err != nil {
			return err
		}
		// A purge drops the hidden rows and records what they held in
		// instance_revisions: the purged instances follow the hidden ones of
		// any delete not yet purged, in one order by UID.
		query, args = k.D.RevisedPage(r.job, r.bound, s.seriesID, s.startAfter, after, limit)
		revised, err := deletedRows(ctx, tx, query, args)
		if err != nil {
			return err
		}
		out = mergeDeleted(hidden, revised, limit)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// deletedRows runs one page of the deleted instances' statement.
func deletedRows(ctx context.Context, tx SendingTx, query string, args []any) ([]tenant.SeriesInstance, error) {
	var out []tenant.SeriesInstance
	err := tx.Query(ctx, query, args, func(row Row) error {
		var in tenant.SeriesInstance
		var held DBTime
		err := row.Scan(&in.SOPInstanceUID, &in.ReceptionID, &in.Size, &held)
		in.Held = held.T
		out = append(out, in)
		return err
	})
	return out, err
}

// mergeDeleted merges two pages, each in order of SOP Instance UID, into the
// first limit instances in that order, an instance both hold listed once
// (the first page's).
func mergeDeleted(a, b []tenant.SeriesInstance, limit int) []tenant.SeriesInstance {
	out := make([]tenant.SeriesInstance, 0, min(limit, len(a)+len(b)))
	for len(out) < limit && (len(a) > 0 || len(b) > 0) {
		switch {
		case len(b) == 0 || (len(a) > 0 && a[0].SOPInstanceUID <= b[0].SOPInstanceUID):
			if len(b) > 0 && a[0].SOPInstanceUID == b[0].SOPInstanceUID {
				b = b[1:]
			}
			out = append(out, a[0])
			a = a[1:]
		default:
			out = append(out, b[0])
			b = b[1:]
		}
	}
	return out
}
