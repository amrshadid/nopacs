// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// correctionWithholder is withholderFor for a request that answers
// corrections, which also withholds a correction's counts while the
// tenant's totals are withheld from the caller (maskedTotals): a count of
// a change to data archived as received tells how much of it there is.
func (c *core) correctionWithholder(ctx context.Context, d access.Decision, p catalogPlaces, st tenant.Store) *idWithholder {
	w := withholderFor(ctx, d, p)
	w.totals = c.maskedTotals(ctx, d, st)
	return w
}

// correctionCountsWithheld reports whether a correction's counts are
// withheld from the caller: when totals are withheld, a place it touched
// (its target, and the place a relabel or a move made) holds a series
// archived as received, or a read of one fails; and, failing closed, when
// the catalog holds none of those places any more (a delete, or a target
// relabeled away and back), so cannot vouch for what was there.
func (w *idWithholder) correctionCountsWithheld(c tenant.Correction) bool {
	if w == nil || !w.masked || !w.totals {
		return false
	}
	vouched := false
	for _, path := range touchedPlaces(c) {
		held, asReceived := w.placeMark(path)
		if asReceived {
			return true
		}
		vouched = vouched || held
	}
	return !vouched
}

// touchedPlaces is where a correction acted: its target (an instance's
// series for an instance), and for a relabel the target under its new
// label, for a move the study under its new patient or, for a merge, the
// patient it went into.
func touchedPlaces(c tenant.Correction) []label.Path {
	t := c.Target
	before := label.Path{Patient: t.Patient, Study: t.Study, Series: t.Series}
	out := []label.Path{before}
	if c.ToLabel == "" {
		return out
	}
	after := before
	switch {
	case c.Kind == record.KindMove:
		after.Patient = c.ToLabel
	case t.Series != "":
		after.Series = c.ToLabel
	case t.Study != "":
		after.Study = c.ToLabel
	default:
		after.Patient = c.ToLabel
	}
	return append(out, after)
}

// placeMark reads one place's mark: held when the catalog holds it now, and
// asReceived when it holds a series archived as received there, or when
// the read failed for any other reason than the place being gone (fail
// closed). A patient's mark is whether any of its studies holds one
// (holdsAsReceived).
func (w *idWithholder) placeMark(path label.Path) (held, asReceived bool) {
	var err error
	switch {
	case path.Series != "":
		var s tenant.CatalogSeries
		if s, err = w.reads.CatalogSeries(w.ctx, path); err == nil {
			return true, s.AsReceived
		}
	case path.Study != "":
		var s tenant.CatalogStudy
		if s, err = w.reads.CatalogStudy(w.ctx, path.Patient, path.Study); err == nil {
			return true, s.AsReceived
		}
	default:
		var got tenant.CatalogPage[tenant.CatalogStudy]
		if got, err = w.reads.ListStudies(w.ctx, tenant.StudyFilter{PatientLabel: path.Patient, Order: tenant.OrderLabel}, master.Page{Limit: 1}); err == nil {
			if len(got.Items) == 0 {
				return false, false
			}
			mixed, merr := holdsAsReceived(w.ctx, w.reads, path.Patient)
			return true, mixed || merr != nil
		}
	}
	return false, fault.KindOf(err) != fault.NotFound
}

// withholdCorrectionCounts clears every count of a correction as answered
// and marks it: its counts, the instances each peer was sent, and the
// objects each disposition hid.
func withholdCorrectionCounts(m *v1.Correction) {
	clearCounts(m.GetCounts().ProtoReflect())
	for _, s := range m.GetSentTo() {
		clearCounts(s.ProtoReflect())
	}
	for _, d := range m.GetDispositions() {
		clearCounts(d.ProtoReflect())
	}
	m.CountsWithheld = true
}
