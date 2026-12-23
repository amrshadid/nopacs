// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// listJobRevisionsCursor and listSentRevisionsCursor name the cursors of
// tenant.JobRevisions' two lists.
const (
	listJobRevisionsCursor  = "tenant-job-revisions"
	listSentRevisionsCursor = "tenant-sent-revisions"
)

// jobRevisionsPageSQL reads a page of a job's revisions from the lowest
// one asked: a range of the table's key.
const jobRevisionsPageSQL = `SELECT series_id, sop_instance_uid, revision FROM job_unit_revisions
	WHERE job_id = ? AND (series_id, sop_instance_uid) > (?, ?) AND revision >= ? ORDER BY series_id, sop_instance_uid LIMIT ?`

// recordRevisions keeps the revision each instance of a progress write was
// sent as, on the series the unit sends: a replaced revision always, a
// first revision only for an instance ever corrected (corrected_instances,
// read in the write's transaction), so the record of a job that sent no
// corrected instance stays empty. Called inside recordInTx, after the write
// was found to move the cursor or settle, so a write sent again records
// nothing twice; an instance recorded already takes the later answer.
func (k Sending) recordRevisions(ctx context.Context, tx SendingTx, s jobSeriesRow, revisions map[string]int) error {
	if len(revisions) == 0 {
		return nil
	}
	uids := make([]string, 0, len(revisions))
	var first []string
	for u, rev := range revisions {
		if rev >= tenant.MinReplacedRevision {
			uids = append(uids, u)
		} else {
			first = append(first, u)
		}
	}
	if len(first) > 0 {
		corrected, err := everCorrectedInTx(ctx, tx, first)
		if err != nil {
			return err
		}
		for _, u := range first {
			if corrected[u] != "" {
				uids = append(uids, u)
			}
		}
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
	return k.listRevisions(ctx, id, page, tenant.MinReplacedRevision, listJobRevisionsCursor)
}

// ListSentRevisions implements tenant.JobRevisions.
func (k Sending) ListSentRevisions(ctx context.Context, id string, page master.Page) ([]tenant.JobRevision, string, error) {
	return k.listRevisions(ctx, id, page, 1, listSentRevisionsCursor)
}

// listRevisions reads a page of a job's revisions, min or later, under
// cursors named name.
func (k Sending) listRevisions(ctx context.Context, id string, page master.Page, minRev int, name string) ([]tenant.JobRevision, string, error) {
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
		f, err := DecodeCursor(page.Cursor, name, binding, 2)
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
		return tx.Query(ctx, jobRevisionsPageSQL, []any{id, afterSeries, afterUID, minRev, page.Limit + 1}, func(r Row) error {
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
	return out, EncodeCursor(name, binding, strconv.FormatInt(last.series, 10), last.rev.SOPInstanceUID), nil
}
