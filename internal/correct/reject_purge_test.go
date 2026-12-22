// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestHandPurgeOfAnInstanceDeleteBesideItsSeriesDelete guards a person's
// purge of one of a rejection's instance deletes (IHE RAD-66) whose series
// the same note's delete of the series' last instance hides: the series'
// delete is purged first, whole, then the one asked for, by a purge run now
// (PurgeNow) as by one started now and left to the background
// (StartPurge, then ContinuePurge), rather than a refusal that names the
// series' delete; and an instance's delete whose series shows is purged
// alone, the series' delete beside it left committed.
func TestHandPurgeOfAnInstanceDeleteBesideItsSeriesDelete(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
		ct := ctRefs(t)
		e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
		run := r.rejectRun()
		b := r.sendNote("notes", noteOf(t, "113001", ct[0], ct...))
		if busy := r.passes(e, run, 3); len(busy) > 0 {
			t.Fatalf("rejections %v still wait after three passes", busy)
		}
		var series, instances []string
		for _, id := range r.rejection(b.ID).Corrections {
			if r.state(id).Level == record.LevelSeries {
				series = append(series, id)
			} else {
				instances = append(instances, id)
			}
		}
		if len(series) != 1 || len(instances) != 4 {
			t.Fatalf("the note made deletes %v (series %v), want four of an instance and one of the series", instances, series)
		}

		got, err := e.PurgeNow(r.ctx, instances[0], r.audit(), nil)
		if err != nil {
			t.Fatalf("a person's purge of the note's first delete: %v", err)
		}
		if got.State != record.StatePurged || r.state(series[0]).State != record.StatePurged {
			t.Fatalf("after a person's purge of %s it is %s and the series' delete %s is %s, want both purged", instances[0], got.State,
				series[0], r.state(series[0]).State)
		}

		started, err := e.StartPurge(r.ctx, instances[1], r.audit(), nil)
		if err != nil {
			t.Fatalf("a person's start of the purge of an instance's delete, its series' delete purged: %v", err)
		}
		if started.State != record.StatePurging {
			t.Fatalf("the purge started is %s, want purging", started.State)
		}
		if got, err := e.ContinuePurge(r.ctx, instances[1]); err != nil || got.State != record.StatePurged {
			t.Fatalf("the purge left to the background ends %s (%v), want purged", got.State, err)
		}
		for _, id := range instances[2:] {
			if s := r.state(id).State; s != record.StateCommitted {
				t.Errorf("the delete %s no one asked to purge is %s, want committed", id, s)
			}
		}
	})
}

// TestPartialWithdrawalOfASeriesHiddenWhole pins what a withdrawal (CID 7010
// 131360) does to a series a note hid whole, one delete per instance, the
// last of them a delete of the series: one that names only an earlier
// instance cannot show it under a series still hidden, so its target ends
// not_found and the instance stays hidden; one that names every instance
// shows the series whole again.
func TestPartialWithdrawalOfASeriesHiddenWhole(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	series := r.seriesWith(5)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	n := r.sendNote("notes", noteOf(t, "113037", ct[0], ct...))
	r.passes(e, run, 1)
	if got := r.rejection(n.ID); got.Counts[tenant.RejectionTargetApplied] != 5 {
		t.Fatalf("the note naming the whole series is %s with %v, want 5 applied", got.State, got.Counts)
	}
	part := r.sendNote("notes", noteOf(t, "131360", ct[0], ct[0]))
	r.passes(e, run, 1)
	if got := r.rejection(part.ID); got.Counts[tenant.RejectionNotFound] != 1 {
		t.Errorf("a withdrawal of one instance of a series hidden whole is %s with %v, want its target not_found", got.State, got.Counts)
	}
	if shown := r.shownUIDs(series); len(shown) != 0 {
		t.Errorf("after a withdrawal of one instance of a series hidden whole, %d instances are shown, want none", len(shown))
	}
	whole := r.sendNote("notes", noteOf(t, "131360", ct[0], ct...))
	r.passes(e, run, 1)
	if got := r.rejection(whole.ID); got.Counts[tenant.RejectionTargetApplied] != 5 {
		t.Errorf("a withdrawal of every instance is %s with %v, want all five applied", got.State, got.Counts)
	}
	if got := r.rejection(n.ID); got.State != tenant.RejectionUndone {
		t.Errorf("the note wholly withdrawn is %s with %v, want undone", got.State, got.Counts)
	}
	if shown := r.shownUIDs(series); len(shown) != 5 {
		t.Errorf("after a withdrawal of every instance, %d instances are shown, want 5", len(shown))
	}
}

// TestHandPurgeLeavesAnotherRejectionsDeleteInItsGrace guards a person's
// purge of one note's instance delete while the series is hidden by the
// delete of its last instance that another, retention, note (CID 7010
// 113039) made and that is still within its grace: that delete could still
// be undone or withdrawn, so it is never purged unasked. The purge is
// refused, naming it, by a purge run now as by one started now, and it is
// left committed. Once its grace has ended, it is purged first.
func TestHandPurgeLeavesAnotherRejectionsDeleteInItsGrace(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	a := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[0]))
	r.passes(e, run, 1)
	c := r.sendNote("notes", noteOf(t, "113037", ct[0], ct[1]))
	r.passes(e, run, 1)
	b := r.sendNote("notes", noteOf(t, "113039", ct[0], ct[2:]...))
	if busy := r.passes(e, run, 3); len(busy) > 0 {
		t.Fatalf("rejections %v still wait after three passes", busy)
	}
	// The retention note's deletes of a series: the CT series', made with
	// its last instance, and that of the note's own series.
	var series []string
	for _, id := range r.rejection(b.ID).Corrections {
		if r.state(id).Level == record.LevelSeries {
			series = append(series, id)
		}
	}
	first, third := r.rejection(a.ID).Corrections, r.rejection(c.ID).Corrections
	if len(series) != 2 || len(first) != 1 || len(third) != 1 {
		t.Fatalf("the notes made %v, %v and the series' deletes %v", first, third, series)
	}
	_, err := e.PurgeNow(r.ctx, first[0], r.audit(), nil)
	blockers := tenant.OverlapBlockers(err)
	if len(blockers) != 1 || !slices.Contains(series, blockers[0]) {
		t.Fatalf("a person's purge of the first note's delete, the retention note's series delete in its grace: %v, want a refusal naming one of %v",
			err, series)
	}
	hider := blockers[0]
	_, err = e.StartPurge(r.ctx, first[0], r.audit(), nil)
	var pf *PurgeFirstError
	if errors.As(err, &pf) || !slices.Contains(tenant.OverlapBlockers(err), hider) {
		t.Errorf("a person's start of that purge: %v, want a refusal naming %s and no purge started", err, hider)
	}
	for _, id := range []string{hider, first[0], third[0]} {
		if s := r.state(id).State; s != record.StateCommitted {
			t.Errorf("the delete %s is %s after refused purges, want committed", id, s)
		}
	}

	later := r.engineWith(func(cf *Config) { cf.Now = func() time.Time { return r.clock.Now().Add(48 * time.Hour) } })
	got, err := later.PurgeNow(r.ctx, first[0], r.audit(), nil)
	if err != nil || got.State != record.StatePurged || r.state(hider).State != record.StatePurged {
		t.Errorf("the purge once the series' delete's grace ended: %s (%v), the series' delete %s; want both purged", got.State, err,
			r.state(hider).State)
	}
}

// TestStartPurgeStartsTheSeriesDeleteFirst guards a person's start of the
// purge of an instance's delete that must wait for the series' delete its
// own note made (a quality note, IHE RAD-66, which only a person purges):
// the request starts that delete's purge, not its
// own, and answers a refusal naming it (PurgeFirstError), so no series'
// purge runs inside the request; once that one is purged, the asked one
// starts.
func TestStartPurgeStartsTheSeriesDeleteFirst(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	b := r.sendNote("notes", noteOf(t, "113001", ct[0], ct...))
	r.passes(e, run, 3)
	var series string
	var first []string
	for _, id := range r.rejection(b.ID).Corrections {
		if r.state(id).Level == record.LevelSeries {
			series = id
		} else {
			first = append(first, id)
		}
	}
	if series == "" || len(first) == 0 {
		t.Fatalf("the note made %v and the series' delete %q", first, series)
	}
	_, err := e.StartPurge(r.ctx, first[0], r.audit(), nil)
	var pf *PurgeFirstError
	if !errors.As(err, &pf) || pf.First != series || pf.ID != first[0] || fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a person's start of the purge: %v, want a Precondition naming %s first", err, series)
	}
	if !strings.Contains(fault.Message(err), series) {
		t.Errorf("the refusal's message %q does not name %s", fault.Message(err), series)
	}
	if s := r.state(series).State; s != record.StatePurging {
		t.Errorf("the series' delete is %s, want purging", s)
	}
	if s := r.state(first[0]).State; s != record.StateCommitted {
		t.Errorf("the delete asked for is %s before the series' delete is purged, want committed", s)
	}
	if got, err := e.ContinuePurge(r.ctx, series); err != nil || got.State != record.StatePurged {
		t.Fatalf("the series' delete's purge in the background ends %s (%v), want purged", got.State, err)
	}
	if got, err := e.StartPurge(r.ctx, first[0], r.audit(), nil); err != nil || got.State != record.StatePurging {
		t.Errorf("the purge asked for again, the series' delete purged: %s (%v), want purging", got.State, err)
	}
}

// TestHandPurgeLeavesAnotherNotesManualDelete guards a person's purge of one
// note's instance delete while the series is hidden by the delete of its
// last instance that another note made, a patient safety note (CID 7010
// 113037) whose deletes only a person purges: that delete waits for a
// person's decision on its own note, so it is never purged unasked, now or
// a day later. Both purges are refused, naming it and that person's purge
// rather than a grace period, and all stay committed.
func TestHandPurgeLeavesAnotherNotesManualDelete(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	run := r.rejectRun()
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	a := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[0]))
	r.passes(e, run, 1)
	b := r.sendNote("notes", noteOf(t, "113037", ct[0], ct[1:]...))
	if busy := r.passes(e, run, 3); len(busy) > 0 {
		t.Fatalf("rejections %v still wait after three passes", busy)
	}
	var series string
	for _, id := range r.rejection(b.ID).Corrections {
		if r.state(id).Level == record.LevelSeries {
			series = id
		}
	}
	first := r.rejection(a.ID).Corrections
	if series == "" || len(first) != 1 {
		t.Fatalf("the notes made %v and the series' delete %q", first, series)
	}
	later := r.engineWith(func(cf *Config) { cf.Now = func() time.Time { return r.clock.Now().Add(48 * time.Hour) } })
	for _, eng := range []*Engine{e, later} {
		_, err := eng.PurgeNow(r.ctx, first[0], r.audit(), nil)
		if !slices.Equal(tenant.OverlapBlockers(err), []string{series}) {
			t.Fatalf("a person's purge of the first note's delete, the patient safety note's series delete beside it: %v, want a refusal naming %s",
				err, series)
		}
		if m := fault.Message(err); !strings.Contains(m, "waits for a person's purge") || strings.Contains(m, "wait until its grace period ends") {
			t.Errorf("the refusal's message %q, want it to name the person's purge of %s and no grace period", m, series)
		}
		_, err = eng.StartPurge(r.ctx, first[0], r.audit(), nil)
		var pf *PurgeFirstError
		if errors.As(err, &pf) || !slices.Equal(tenant.OverlapBlockers(err), []string{series}) {
			t.Fatalf("a person's start of that purge: %v, want a refusal naming %s and no purge started", err, series)
		}
	}
	for _, id := range []string{series, first[0]} {
		if s := r.state(id).State; s != record.StateCommitted {
			t.Errorf("the delete %s is %s after refused purges, want committed", id, s)
		}
	}
}
