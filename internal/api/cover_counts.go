// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// covered is what a hold or a job would reach, counted when asked.
type covered struct {
	// Series, Instances and Bytes are what is archived under the target now.
	Series, Instances, Bytes int64
}

// coveredBy counts what is archived under the path of labels target names
// (the patient, study or series, the deeper ones empty), or in the whole
// tenant when whole. A path is counted as a delete of it would be previewed,
// so a path the catalog does not hold, or holds only under a committed
// delete, is NotFound. The whole tenant's bytes are the sum of the bytes the
// catalog holds on each storage.
func (c *core) coveredBy(ctx context.Context, p tenant.Pipeline, st tenant.Store, target tenant.CorrectionTarget, whole bool) (covered, error) {
	if !whole {
		cs, ok := st.(tenant.Corrections)
		if !ok {
			return covered{}, fault.New(fault.Internal, "api: the tenant's store keeps no corrections")
		}
		prev, err := cs.PreviewDelete(ctx, target, c.now())
		if err != nil {
			return covered{}, err
		}
		return covered{Series: prev.Counts.Series, Instances: prev.Counts.Instances, Bytes: prev.Counts.Bytes}, nil
	}
	totals, err := p.CatalogTotals(ctx)
	if err != nil {
		return covered{}, err
	}
	out := covered{Series: totals.Series, Instances: totals.Instances}
	if feed, ok := st.(tenant.Events); ok {
		snap, err := feed.StatusSnapshot(ctx)
		if err != nil {
			return covered{}, err
		}
		for _, b := range snap.StorageBytes {
			out.Bytes += b
		}
	}
	return out, nil
}
