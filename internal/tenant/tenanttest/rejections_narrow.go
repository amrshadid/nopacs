// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRejectionSeriesNarrowed guards the store step of a withdrawal over a
// series two rejections hid whole, one delete per instance, the last a
// delete of the series (NarrowSeriesDelete): a step that names no delete,
// or the series' delete among its undos, is Invalid; one whose series'
// delete is not a delete of a series, or whose undo is of another series,
// is a precondition failure; a guard that refuses the second undo leaves
// the whole step undone (the series hidden, every delete as it was, no entry
// in the log); the step taken shows the series with the two instances
// withdrawn and no other, its counts and the catalog's made again, the
// series' delete now of its own instance alone, what a re-send is matched
// by narrowed with it, each undo's entry and event written; taken again it
// changes nothing; and the narrowed delete undoes as an instance's does.
func testRejectionSeriesNarrowed(e *cenv) {
	w := e.shareWorld()
	d0 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 0)), []int{1}, 100)
	d1 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 1)), []int{2}, 110)
	d2 := e.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 2)), []int{1}, 120)
	series := e.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 3)), []int{2}, 140)
	if series.Level != record.LevelSeries {
		e.Fatalf("the delete of the last instance the series shows is at level %s, want a delete of the series", series.Level)
	}
	before := e.totals()
	step := func(s int, ids ...string) tenant.SeriesWithdrawal {
		w := tenant.SeriesWithdrawal{Series: series.ID, SeriesAudit: e.audit(), Reason: "withdrawn by rejection", Now: at(s)}
		for _, id := range ids {
			w.Undo = append(w.Undo, tenant.WithdrawnDelete{ID: id, Audit: e.audit()})
		}
		return w
	}

	_, err := e.rej().NarrowSeriesDelete(e.ctx, step(200))
	e.wantKind("a withdrawal over a series that undoes nothing", err, fault.Invalid)
	_, err = e.rej().NarrowSeriesDelete(e.ctx, step(200, d0.ID, series.ID))
	e.wantKind("a withdrawal over a series that undoes the series' delete", err, fault.Invalid)
	notSeries := step(200, d1.ID)
	notSeries.Series = d0.ID
	_, err = e.rej().NarrowSeriesDelete(e.ctx, notSeries)
	e.wantKind("a withdrawal whose series' delete is of one instance its series shows beside", err, fault.Precondition)

	stop := errors.New("the step was stopped between its undos")
	crashed := step(210, d0.ID, d1.ID)
	crashed.Undo[1].Guard = func(context.Context) error { return stop }
	_, err = e.rej().NarrowSeriesDelete(e.ctx, crashed)
	if !errors.Is(err, stop) {
		e.Fatalf("a withdrawal over a series stopped at its second undo: %v, want the stop", err)
	}
	if _, err := e.p.CatalogSeries(e.ctx, seriesPath(0)); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("after a step stopped part way the series is read as %v, want it hidden as it was", err)
	}
	if got := e.wantState(series.ID, record.StateCommitted); got.Level != record.LevelSeries {
		e.Fatalf("after a step stopped part way the series' delete is at level %s, want series", got.Level)
	}
	e.wantState(d0.ID, record.StateCommitted)
	e.wantState(d1.ID, record.StateCommitted)
	ids := e.auditIDs()
	for _, a := range append([]string{crashed.SeriesAudit.ID}, crashed.Undo[0].Audit.ID, crashed.Undo[1].Audit.ID) {
		if ids[a] {
			e.Fatalf("a step stopped part way left its entry %s in the log", a)
		}
	}
	if got := e.totals(); got != before {
		e.Fatalf("after a step stopped part way the catalog counts %+v, want %+v", got, before)
	}

	taken := step(220, d0.ID, d1.ID)
	out, err := e.rej().NarrowSeriesDelete(e.ctx, taken)
	e.ok("NarrowSeriesDelete", err)
	if out.Series.ID != series.ID || out.Series.Level != record.LevelInstance || out.Series.State != record.StateCommitted ||
		out.Series.Counts.Instances != 1 || out.Series.Counts.Series != 0 || len(out.Undone) != 2 ||
		out.Undone[0].State != record.StateUndone || out.Undone[1].State != record.StateUndone {
		e.Fatalf("the step answered %+v, want the series' delete of its instance alone and both deletes undone", out)
	}
	e.wantWithdrawnOver("after the step", d0, d1)
	if got := e.totals(); got.Series != before.Series+1 || got.Instances != before.Instances+2 || got.Studies != before.Studies ||
		got.Patients != before.Patients {
		e.Fatalf("after the step the catalog counts %+v, want one series and two instances more than %+v", got, before)
	}
	ids = e.auditIDs()
	for _, a := range []string{taken.SeriesAudit.ID, taken.Undo[0].Audit.ID, taken.Undo[1].Audit.ID} {
		if !ids[a] {
			e.Fatalf("the step left no entry %s in the log", a)
		}
	}
	undoneEvents := map[string]int{}
	all, _ := e.readAll("", 1000, tenant.EventCatalogChanged)
	for _, ev := range all {
		if p, ok := ev.Payload.(*tenant.CatalogChanged); ok && p.State == record.StateUndone {
			undoneEvents[p.Correction]++
		}
	}
	if undoneEvents[d0.ID] != 1 || undoneEvents[d1.ID] != 1 || undoneEvents[series.ID] != 0 {
		e.Fatalf("the undone events by correction are %v, want one for each delete undone and none for the series'", undoneEvents)
	}
	m := e.matches(tenant.DeletedProbe{Instances: []string{uidOf(3, 0), uidOf(3, 1), uidOf(3, 2), uidOf(3, 3)}, Series: []string{uidOf(2, 100)}})
	if len(m.Series) != 0 || len(m.Instances) != 2 || m.Instances[uidOf(3, 2)] != d2.ID || m.Instances[uidOf(3, 3)] != series.ID {
		e.Fatalf("a re-send after the step is matched by %+v, want the two instances still rejected, by their own deletes", m)
	}

	again, err := e.rej().NarrowSeriesDelete(e.ctx, step(230, d0.ID, d1.ID))
	e.ok("NarrowSeriesDelete taken again", err)
	if again.Series.Level != record.LevelInstance || again.Undone[0].State != record.StateUndone || again.Undone[1].State != record.StateUndone {
		e.Fatalf("the step taken again answered %+v, want what the first left", again)
	}
	e.wantWithdrawnOver("after the step taken again", d0, d1)

	_, err = e.p.UndoCorrection(e.ctx, series.ID, "the wrong series", at(240), e.audit(), nil)
	e.ok("UndoCorrection of the narrowed delete", err)
	if s, err := e.p.CatalogSeries(e.ctx, seriesPath(0)); err != nil || s.Instances != 3 {
		e.Fatalf("after the narrowed delete is undone the series shows %d instances (%v), want 3", s.Instances, err)
	}
}

// testRebuildHoldsSeriesWithdrawal guards the rebuild check of a withdrawal
// over a series hidden whole taken again once the series' delete is
// narrowed: while a rebuild is queued the step that would still undo a
// delete is refused, that delete left committed, as an undo is refused
// (UndoDelete); a step that has nothing left to change is answered.
func testRebuildHoldsSeriesWithdrawal(r *renv) {
	e := &cenv{senv: r.senv}
	w := e.shareWorld()
	d0 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 0)), []int{1}, 100)
	d1 := e.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 1)), []int{2}, 110)
	e.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 2)), []int{1}, 120)
	series := e.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 3)), []int{2}, 140)
	step := func(s int, ids ...string) tenant.SeriesWithdrawal {
		w := tenant.SeriesWithdrawal{Series: series.ID, SeriesAudit: e.audit(), Reason: "withdrawn by rejection", Now: at(s)}
		for _, id := range ids {
			w.Undo = append(w.Undo, tenant.WithdrawnDelete{ID: id, Audit: e.audit()})
		}
		return w
	}
	_, err := e.rej().NarrowSeriesDelete(e.ctx, step(200, d0.ID))
	e.ok("NarrowSeriesDelete", err)
	r.createRebuild("rb-1", tenant.RebuildReplace)
	_, err = e.rej().NarrowSeriesDelete(e.ctx, step(210, d0.ID, d1.ID))
	e.wantKind("a withdrawal over a narrowed series' delete with an undo to make while a rebuild is queued", err, fault.Precondition)
	e.wantState(d1.ID, record.StateCommitted)
	_, err = e.rej().NarrowSeriesDelete(e.ctx, step(220, d0.ID))
	e.ok("NarrowSeriesDelete with nothing left to change while a rebuild is queued", err)
}

// wantWithdrawnOver fails unless series 0 of the share world shows its
// instances 0 and 1 alone, its counts and its study's made from them.
func (e *cenv) wantWithdrawnOver(what string, d0, d1 tenant.Correction) {
	e.Helper()
	s, err := e.p.CatalogSeries(e.ctx, seriesPath(0))
	e.ok("CatalogSeries", err)
	ins, _, err := e.p.ListHeldInstances(e.ctx, seriesPath(0), master.Page{Limit: 10})
	e.ok("ListHeldInstances", err)
	shown := map[string]bool{}
	var bytes int64
	for _, i := range ins {
		shown[i.SOPInstanceUID] = true
		bytes += i.Size
	}
	if len(ins) != 2 || !shown[uidOf(3, 0)] || !shown[uidOf(3, 1)] || s.Instances != 2 || s.Bytes != bytes {
		e.Fatalf("%s the series shows %v and counts %d instances of %d bytes, want instances 0 and 1 alone (%d bytes)", what, shown,
			s.Instances, s.Bytes, bytes)
	}
	st, err := e.p.CatalogStudy(e.ctx, seriesPath(0).Patient, seriesPath(0).Study)
	e.ok("CatalogStudy", err)
	if st.Series != 3 || st.Instances != 10 {
		e.Fatalf("%s the study counts %d series of %d instances, want 3 of 10", what, st.Series, st.Instances)
	}
	e.wantState(d0.ID, record.StateUndone)
	e.wantState(d1.ID, record.StateUndone)
}
