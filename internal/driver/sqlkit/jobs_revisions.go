// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// listJobRevisionsCursor names the cursors of tenant.JobRevisions' pages.
const listJobRevisionsCursor = "tenant-job-revisions"

// jobRevisionsPageSQL reads a page of a job's revisions: a range of the
// table's key.
const jobRevisionsPageSQL = `SELECT series_id, sop_instance_uid, revision FROM job_unit_revisions
	WHERE job_id = ? AND (series_id, sop_instance_uid) > (?, ?) ORDER BY series_id, sop_instance_uid LIMIT ?`

// recordRevisions keeps the revision each replaced instance of a progress
// write was sent as, on the series the unit sends. Called inside
// recordInTx, after the write was found to move the cursor or settle, so a
// write sent again records nothing twice; an instance recorded already
// takes the later revision.
func (k Sending) recordRevisions(ctx context.Context, tx SendingTx, s jobSeriesRow, revisions map[string]int) error {
	if len(revisions) == 0 {
		return nil
	}
	uids := make([]string, 0, len(revisions))
	for u := range revisions {
		uids = append(uids, u)
	}
	slices.Sort(uids) // one order of row locks for every writer
	for _, u := range uids {
		if _, err := tx.Exec(ctx, `INSERT INTO job_unit_revisions (job_id, series_id, sop_instance_uid, revision) VALUES (?, ?, ?, ?)
			ON CONFLICT (job_id, series_id, sop_instance_uid) DO UPDATE SET revision = excluded.revision`,
			s.jobID, s.seriesID, u, revisions[u]); err != nil {
			return err
		}
	}
	return nil
}

// ListJobRevisions implements tenant.JobRevisions.
func (k Sending) ListJobRevisions(ctx context.Context, id string, page master.Page) ([]tenant.JobRevision, string, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	binding := k.Host.Binding(id)
	var afterSeries int64
	afterUID := ""
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, listJobRevisionsCursor, binding, 2)
		if err != nil {
			return nil, "", err
		}
		n, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			return nil, "", errBadCursor()
		}
		afterSeries, afterUID = n, f[1]
	}
	type row struct {
		series int64
		rev    tenant.JobRevision
	}
	var rows []row
	err := k.Host.Read(ctx, "the job's revisions cannot be listed", func(tx SendingTx) error {
		rows = nil
		if has, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, id); err != nil || !has {
			if err != nil {
				return err
			}
			return notFound("the tenant has no job with this id")
		}
		return tx.Query(ctx, jobRevisionsPageSQL, []any{id, afterSeries, afterUID, page.Limit + 1}, func(r Row) error {
			var x row
			err := r.Scan(&x.series, &x.rev.SOPInstanceUID, &x.rev.Revision)
			rows = append(rows, x)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	rows, last, more := Cut(rows, page.Limit)
	out := make([]tenant.JobRevision, len(rows))
	for i, x := range rows {
		out[i] = x.rev
	}
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(listJobRevisionsCursor, binding, strconv.FormatInt(last.series, 10), last.rev.SOPInstanceUID), nil
}
