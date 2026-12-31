// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"hash"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sourceCoverage is what the source holds of the job's target, compared with
// what the job copied.
type sourceCoverage struct {
	// same says the source holds exactly the instances the job listed, each
	// with the archived checksum it had.
	same bool
	// settled says no series of the target changed while they were compared:
	// what was read first still held when the last was read.
	settled bool
	// instances and series count what the job copied, when same.
	instances, seriesList int64
}

// coverage reads the source's catalog over the job's target against the
// confirmed items: no instance arrived, none was replaced or deleted since.
// A patient or study no longer there is NotFound.
//
// The two are compared series by series, each side read in order of SOP
// Instance UID a page at a time, so what is held in memory is a page of each
// whatever the size of the source. An instance of the source with no item,
// and an item of the series with no instance, are seen in the merge; the
// items of a series the source no longer holds under its labels are seen by
// the count, which then falls short of the job's. The items do not change at
// this step (nothing is listed after the listing, and a confirmed item stays
// so), but the catalog may, in a series already compared: a digest of every
// series' row, which each change of its instances moves, is taken as they
// are compared and again after the last.
func (r *Runner) coverage(ctx context.Context, tj tenant.TransferJob) (sourceCoverage, error) {
	cur, err := r.cfg.Source.TransferJob(ctx, tj.Job.ID)
	if err != nil {
		return sourceCoverage{}, err
	}
	var out sourceCoverage
	changed := false
	before := sha256.New()
	err = EachSeries(ctx, r.cfg.Source, tj.Job.Target, func(path label.Path, sc tenant.CatalogSeries) error {
		if err := addSeriesRow(before, path, sc); err != nil {
			return err
		}
		n, same, err := r.compareSeries(ctx, tj.Job.ID, path, sc.Instances)
		if err != nil {
			return err
		}
		changed = changed || !same
		out.instances += n
		if n > 0 {
			out.seriesList++
		}
		return nil
	})
	if err != nil {
		return sourceCoverage{}, err
	}
	after := sha256.New()
	err = EachSeries(ctx, r.cfg.Source, tj.Job.Target, func(path label.Path, sc tenant.CatalogSeries) error {
		return addSeriesRow(after, path, sc)
	})
	if err != nil {
		return sourceCoverage{}, err
	}
	out.same = !changed && out.instances == cur.Items.Confirmed
	out.settled = [sha256.Size]byte(before.Sum(nil)) == [sha256.Size]byte(after.Sum(nil))
	return out, nil
}

// addSeriesRow adds to h what a series' row says of its instances: its
// labels and UID, its counts, when a file was last archived into it and the
// checksum of its manifest, which names each instance with its own.
func addSeriesRow(h hash.Hash, path label.Path, sc tenant.CatalogSeries) error {
	return json.NewEncoder(h).Encode([]any{path, sc.SeriesUID, sc.Instances, sc.Bytes, sc.Updated.UnixMicro(), sc.ManifestSHA256[:]})
}

// compareSeries compares the instances the source holds in the series at path
// with the job's confirmed items of it, and returns how many agree and
// whether all of both sides do. count is how many instances the series' row
// says it holds, which sizes the pages of items.
func (r *Runner) compareSeries(ctx context.Context, jobID string, path label.Path, count int64) (int64, bool, error) {
	items := seriesItems{src: r.cfg.Source, job: jobID, after: tenant.TransferItemKey{Path: path}, path: path,
		// One past the series, so its end is seen with its last page and no
		// more of the next series is read than that.
		limit: int(min(max(count, 0)+1, pageSize))}
	var agree int64
	same := true
	page := master.Page{Limit: tenant.MaxTransferItemBatch}
	for {
		held, next, err := r.cfg.Source.ListHeldInstances(ctx, path, page)
		if err != nil {
			return 0, false, err
		}
		for _, in := range held {
			if !same {
				// The series differs already; its pages are still read, so a
				// source deleted meanwhile is answered as gone.
				break
			}
			it, ok, err := items.next(ctx)
			if err != nil {
				return 0, false, err
			}
			// Both sides are in order of UID and hold each once, so the first
			// place they part is an instance one of them does not have.
			if !ok || it.SOPInstanceUID != in.SOPInstanceUID || it.SHA256 != in.ArchivedSHA256 {
				same = false
				break
			}
			agree++
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	if same {
		_, more, err := items.next(ctx)
		if err != nil {
			return 0, false, err
		}
		same = !more
	}
	return agree, same, nil
}

// seriesItems reads a job's confirmed items of one series in order of SOP
// Instance UID, holding one page of them.
type seriesItems struct {
	src   Source
	job   string
	path  label.Path
	after tenant.TransferItemKey
	limit int
	page  []tenant.TransferItem
}

// next returns the next item of the series, or false after its last.
func (s *seriesItems) next(ctx context.Context) (tenant.TransferItem, bool, error) {
	if len(s.page) == 0 {
		page, err := s.src.TransferItems(ctx, s.job, tenant.TransferItemConfirmed, s.after, s.limit)
		if err != nil || len(page) == 0 {
			return tenant.TransferItem{}, false, err
		}
		s.page, s.after = page, page[len(page)-1].Key()
	}
	it := s.page[0]
	if it.Path != s.path {
		// The items are in order of their labels first: the series has ended,
		// and the item is left where it is.
		return tenant.TransferItem{}, false, nil
	}
	s.page = s.page[1:]
	return it, true, nil
}
