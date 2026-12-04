// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// refuseOriginals returns the refusal of a masked key reading what the query
// names when a series the read will go through holds an instance archived as
// received, from the catalog's flags alone and before the first message: the
// instances are refused one at a time as the stream meets them, which for a
// patient that holds de-identified studies before the one as received would
// end the stream with a refusal after it had sent files. Any other caller
// reads whatever the query names.
func (q readQuery) refuseOriginals(ctx context.Context, p tenant.Pipeline, d access.Decision) error {
	if !d.Masked() {
		return nil
	}
	switch {
	case q.instance != "":
		in, err := p.HeldInstance(ctx, label.Path{Patient: q.patient, Study: q.study, Series: q.series}, q.instance)
		if err != nil {
			return err
		}
		return refuseAsReceived(d, in)
	case q.series != "":
		series, err := lookupSeries(ctx, p, label.Path{Patient: q.patient, Study: q.study, Series: q.series})
		if err != nil {
			return err
		}
		if series.AsReceived {
			return d.RefuseOriginals()
		}
		return nil
	case q.study != "":
		return q.refuseStudy(ctx, p, d, q.study)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := p.ListStudies(ctx, tenant.StudyFilter{PatientLabel: q.patient, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, se := range got.Items {
			if q.after != nil && label.Fold(se.Label) < q.after.study {
				continue
			}
			if !se.AsReceived {
				continue
			}
			if err := q.refuseStudy(ctx, p, d, se.Label); err != nil {
				return err
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}

// refuseStudy returns the refusal of a masked key reading the series of a
// study from the position the query resumes after, when one holds an
// instance archived as received.
func (q readQuery) refuseStudy(ctx context.Context, p tenant.Pipeline, d access.Decision, study string) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := p.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: q.patient, StudyLabel: study, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, sc := range got.Items {
			if a := q.after; a != nil && label.Fold(sc.StudyLabel) == a.study && label.Fold(sc.Label) < a.series {
				continue
			}
			if sc.AsReceived {
				return d.RefuseOriginals()
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}
