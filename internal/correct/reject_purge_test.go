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
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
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

// TestPartialWithdrawalOfASeriesHiddenWhole guards what a withdrawal (CID
// 7010 131360) does to a series a note hid whole, one delete per instance,
// the last of them a delete of the series. One that names some instances
// but not the last shows exactly those again, in the catalog, its counts
// and the search, its targets applied: the series' delete is narrowed to
// its own instance in the store step that undoes the others' deletes, so
// the series shows again rather than leaving them hidden under it and the
// targets not_found, which is what the withdrawal ended as before; the
// entries in the log name the withdrawal. The same withdrawal sent again
// changes nothing; one that names every instance shows the series whole.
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
	var last string
	for _, id := range r.rejection(n.ID).Corrections {
		if r.state(id).Level == record.LevelSeries {
			last = id
		}
	}
	shownAre := func(what string, want ...int) {
		t.Helper()
		shown := r.shownUIDs(series)
		for _, i := range want {
			if !shown[ct[i].sop] {
				t.Errorf("%s: CT instance %d is hidden, want it shown", what, i)
			}
		}
		if len(shown) != len(want) {
			t.Errorf("%s: %d instances are shown, want %d", what, len(shown), len(want))
		}
		got, err := r.p.CatalogSeries(r.ctx, pathOf(series))
		if err != nil || got.Instances != int64(len(want)) {
			t.Errorf("%s: the series counts %d instances (%v), want %d", what, got.Instances, err, len(want))
		}
		if found := r.instancesFound(); found != len(want) {
			t.Errorf("%s: a search finds %d instances, want %d", what, found, len(want))
		}
	}

	part := r.sendNote("notes", noteOf(t, "131360", ct[0], ct[0], ct[2]))
	r.passes(e, run, 1)
	if got := r.rejection(part.ID); got.Counts[tenant.RejectionTargetApplied] != 2 || got.Counts[tenant.RejectionNotFound] != 0 {
		t.Errorf("a withdrawal of two instances of a series hidden whole is %s with %v, want both applied", got.State, got.Counts)
	}
	shownAre("after a withdrawal of two instances", 0, 2)
	if got := r.rejection(n.ID); got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionTargetUndone] != 2 ||
		got.Counts[tenant.RejectionTargetApplied] != 3 {
		t.Errorf("the note partly withdrawn is %s with %v, want applied with 2 undone and 3 applied", got.State, got.Counts)
	}
	if c := r.state(last); c.Level != record.LevelInstance || c.State != record.StateCommitted || c.Target.Instance != ct[4].sop {
		t.Errorf("the delete of the series' last instance is %s at level %s, want committed, of that instance alone", c.State, c.Level)
	}
	if rec := r.correctionRecord(last); rec.Level != record.LevelInstance || len(rec.Instances) != 1 || rec.Instances[0] != ct[4].sop {
		t.Errorf("the record of the narrowed delete is at level %s naming %v, want the one instance", rec.Level, rec.Instances)
	}
	entries, _, err := r.p.(tenant.Store).ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	narrowed, undone := 0, 0
	for _, a := range entries {
		if a.Details["withdrawal"] != part.ID {
			continue
		}
		switch {
		case a.Method == "correction.rejection_narrowed" && a.Details["narrowed_to"] == record.LevelInstance:
			narrowed++
		case a.Method == "correction.rejection_withdrawn" && a.Details["narrowed_to"] == "":
			undone++
		default:
			t.Errorf("the withdrawal wrote an entry of method %s with %v", a.Method, a.Details)
		}
	}
	if narrowed != 1 || undone != 2 {
		t.Errorf("the log holds %d entries of the series' delete narrowed and %d of deletes undone by the withdrawal, want 1 and 2",
			narrowed, undone)
	}

	again := r.sendNote("notes", noteOf(t, "131360", ct[0], ct[0], ct[2]))
	r.passes(e, run, 1)
	if got := r.rejection(again.ID); got.Counts[tenant.RejectionNotFound] != 2 || got.Counts[tenant.RejectionTargetApplied] != 0 {
		t.Errorf("the same withdrawal sent again is %s with %v, want both targets not_found, nothing left to withdraw", got.State, got.Counts)
	}
	shownAre("after the same withdrawal sent again", 0, 2)

	whole := r.sendNote("notes", noteOf(t, "131360", ct[0], ct...))
	r.passes(e, run, 1)
	if got := r.rejection(whole.ID); got.Counts[tenant.RejectionTargetApplied] != 3 {
		t.Errorf("a withdrawal of every instance is %s with %v, want the three still hidden applied", got.State, got.Counts)
	}
	if got := r.rejection(n.ID); got.State != tenant.RejectionUndone {
		t.Errorf("the note wholly withdrawn is %s with %v, want undone", got.State, got.Counts)
	}
	shownAre("after a withdrawal of every instance", 0, 1, 2, 3, 4)
}

// TestPartialWithdrawalGivesTheSeriesAShownFilesValues guards the series'
// search values after a withdrawal over a series hidden whole whose last
// delete hides a file with a lower UID than the one withdrawn: the series'
// row was read from that hidden file, and is read again from the file
// shown, so a search by the hidden file's slice location no longer finds
// the series and one by the shown file's does.
func TestPartialWithdrawalGivesTheSeriesAShownFilesValues(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	r.fill(e, r.addFilled("SliceLocation"))
	run := r.rejectRun()
	// The note's order makes ct[1] (slice location 6.2625) the last
	// instance the series shows, hidden by the delete of the series.
	r.sendNote("notes", noteOf(t, "113001", ct[0], ct[4], ct[0], ct[2], ct[3], ct[1]))
	r.passes(e, run, 1)
	part := r.sendNote("notes", noteOf(t, "131360", ct[0], ct[4]))
	r.passes(e, run, 1)
	if got := r.rejection(part.ID); got.Counts[tenant.RejectionTargetApplied] != 1 {
		t.Fatalf("the withdrawal of one instance is %s with %v, want it applied", got.State, got.Counts)
	}
	r.wantFound("after the withdrawal, by the hidden file's slice location", "SliceLocation == 6.2625", 0)
	r.wantFound("after the withdrawal, by the shown file's slice location", "SliceLocation == -1.2375", 1)
}

// TestWholeWithdrawalOfASeriesHiddenWhole guards a withdrawal that names
// every instance of a series a note hid whole: the series is shown whole
// again by the deletes' own undos, the delete of its last instance first,
// with no delete narrowed.
func TestWholeWithdrawalOfASeriesHiddenWhole(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	series := r.seriesWith(5)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	n := r.sendNote("notes", noteOf(t, "113001", ct[0], ct...))
	r.passes(e, run, 1)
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
	entries, _, err := r.p.(tenant.Store).ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range entries {
		if a.Details["narrowed_to"] != "" {
			t.Errorf("a withdrawal of every instance narrowed a delete: %+v", a)
		}
	}
}

// instancesFound counts the instances a search of the tenant's CT finds.
func (r *rig) instancesFound() int {
	r.t.Helper()
	node, err := query.Parse(`has series (Modality == "CT")`)
	if err != nil {
		r.t.Fatal(err)
	}
	res, err := r.p.(tenant.Searching).Search(r.ctx, tenant.SearchQuery{Level: query.LevelInstance, Condition: node,
		Page: master.Page{Limit: 100}, Now: time.Now()})
	if err != nil {
		r.t.Fatalf("Search of instances: %v", err)
	}
	return len(res.Instances)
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
