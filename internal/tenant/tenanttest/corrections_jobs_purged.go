// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// testJobMeetsMixedDeletes guards the deleted instances a job's unit lists
// when the deletes of one series are of every kind at once: four purged
// (read from what each purge recorded) around one not (read from its hidden
// rows), so page boundaries fall between the two sources; one instance
// deleted and purged, then received again before the job was made, which
// the unit sends and never lists as deleted; and the one not purged, an
// instance deleted and purged, received again, and deleted again after the
// job counted it, which both sources hold and which is listed once, with
// the reception and held time of the arrival the job counted.
// Read a page of one, two or three at a time the list is the same, and the
// unit that refuses those instances as deleted ends with the job's counts
// whole.
func testJobMeetsMixedDeletes(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	e.createSender("peer")
	a := e.archive("recv", 1, 1, 6, 0, at(0), "stu-1")
	e.finish(a)
	f := a.files
	series := "ser-" + uidOf(2, 100)
	del := func(i, s int, purge bool) {
		e.Helper()
		c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series, Instance: f[i].SOPInstanceUID}, s)
		e.commit(c.ID, s+2, nil)
		if purge {
			e.purgeNow(c.ID, s+4)
		}
	}
	// f[0] and f[2] deleted and purged, then received again: instance n of
	// a series is uidOf(3, base+n), so base i with one instance is f[i].
	del(0, 200, true)
	del(2, 210, true)
	again0 := e.archive("recv", 1, 1, 1, 0, at(300), "stu-1")
	e.finish(again0)
	again2 := e.archive("recv", 1, 1, 1, 2, at(310), "stu-1")
	e.finish(again2)
	if again0.files[0].SOPInstanceUID != f[0].SOPInstanceUID || again2.files[0].SOPInstanceUID != f[2].SOPInstanceUID {
		e.Fatal("the instances received again are not the ones deleted")
	}
	e.createJob("j1", "peer", tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}, at(900))
	if j := e.list("peer", at(901)); j.Counts.Instances != 6 {
		e.Fatalf("the job counts %d instances, want the series' 6", j.Counts.Instances)
	}
	// Another delete of the series is refused while one is not purged, so
	// the one left so is the last.
	del(1, 1000, true)
	del(3, 1010, true)
	del(4, 1020, true)
	del(5, 1030, true)
	del(2, 1040, false)

	w := e.claim("peer", "sender", at(1100))
	u, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(1100))
	e.ok("StartJobUnit", err)
	live := e.instances(w, u.Series.Cursor)
	if got, want := uidsOf(live), []string{f[0].SOPInstanceUID}; !slices.Equal(got, want) {
		e.Errorf("the stream shows %v, want %v, the instance received again", got, want)
	}
	wantGone := []string{f[1].SOPInstanceUID, f[2].SOPInstanceUID, f[3].SOPInstanceUID, f[4].SOPInstanceUID, f[5].SOPInstanceUID}
	var deleted []tenant.SeriesInstance
	for _, limit := range []int{1, 2, 3} {
		deleted = e.deletedStream(w, u.Series.Cursor, limit)
		if got := uidsOf(deleted); !slices.Equal(got, wantGone) {
			e.Errorf("read %d at a time the deleted instances listed are %v, want %v", limit, got, wantGone)
		}
	}
	// archive commits at its identify step's time, one minute before the
	// archive step its reception is left at.
	for _, d := range deleted {
		r, held := a.r.ID, a.r.StepTime.Add(-time.Minute)
		if d.SOPInstanceUID == f[2].SOPInstanceUID {
			r, held = again2.r.ID, again2.r.StepTime.Add(-time.Minute)
		}
		if d.ReceptionID != r || !d.Held.Equal(held) {
			e.Errorf("deleted instance %+v, want its reception %s and held time %v", d, r, held)
		}
	}
	merged := append(slices.Clone(live), deleted...)
	slices.SortFunc(merged, func(x, y tenant.SeriesInstance) int { return strings.Compare(x.SOPInstanceUID, y.SOPInstanceUID) })
	p := progress(w, u.Series.Cursor, merged, 0, func(_ int, in tenant.SeriesInstance) tenant.JobFailureCode {
		if slices.Contains(wantGone, in.SOPInstanceUID) {
			return tenant.FailureDeletedInArchive
		}
		return ""
	}, at(1101))
	_, err = e.p.RecordJobProgress(e.ctx, p)
	e.ok("RecordJobProgress", err)
	j, err := e.p.EndJobSeries(e.ctx, tenant.JobProgress{Fence: w.Fence(), From: p.To, To: p.To,
		FailuresKept: tenant.DefaultFailuresKept, Now: at(1102)})
	e.ok("EndJobSeries", err)
	if j.State != tenant.JobPartial || j.Counts.InstancesRemaining() != 0 {
		e.Errorf("the job ended %s with %d remaining, want partial with none", j.State, j.Counts.InstancesRemaining())
	}
}

// testForwardsMeetTwoPurgedDeletes guards where an instance deleted twice
// was held, each delete purged: an instance received, deleted and purged,
// received again through another receiver, then deleted and purged again.
// Each arrival's forward counted it before its delete; each forward's unit,
// started after both purges, lists the instance as deleted with its own
// arrival's reception, so neither ends with an instance remaining.
func testForwardsMeetTwoPurgedDeletes(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	e.createReceiver("recv2", "store", 11114)
	e.createSender("peer1")
	e.createSender("peer2")
	for name, to := range map[string]string{"recv": "peer1", "recv2": "peer2"} {
		_, err := e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: name, ForwardTo: []string{to}},
			[]tenant.ReceiverField{tenant.FieldForwardTo}, T0, e.audit(), nil)
		e.ok("UpdateReceiver forward_to", err)
	}
	a := e.archive("recv", 1, 1, 2, 0, at(0), "stu-1")
	e.finish(a)
	if j := e.list("peer1", at(1000)); j.Counts.Instances != 2 {
		e.Fatalf("the first forward counts %d instances, want 2", j.Counts.Instances)
	}
	x := a.files[0].SOPInstanceUID
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: x}
	first := e.prepareDelete(target, 2000)
	e.commit(first.ID, 2002, nil)
	e.purgeNow(first.ID, 2004)
	again := e.archive("recv2", 1, 1, 1, 0, at(3000), "stu-1")
	e.finish(again)
	if again.files[0].SOPInstanceUID != x {
		e.Fatal("the instance received again is not the one deleted")
	}
	if j := e.list("peer2", at(4000)); j.Counts.Instances != 1 {
		e.Fatalf("the second forward counts %d instances, want 1", j.Counts.Instances)
	}
	second := e.prepareDelete(target, 5000)
	e.commit(second.ID, 5002, nil)
	e.purgeNow(second.ID, 5004)
	for sender, r := range map[string]string{"peer1": a.r.ID, "peer2": again.r.ID} {
		w := e.claim(sender, "sender", at(6000))
		u, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(6000))
		e.ok("StartJobUnit", err)
		deleted := e.deletedStream(w, u.Series.Cursor, 10)
		if len(deleted) != 1 || deleted[0].SOPInstanceUID != x || deleted[0].ReceptionID != r {
			e.Errorf("%s's forward lists as deleted %+v, want %s with its reception %s", sender, deleted, x, r)
		}
	}
}

// testEditAfterPurgedDelete guards the history of an instance deleted,
// purged, received again and then edited: the edit supersedes the revision
// a purged delete recorded as deleted, and the revision's row becomes the
// edit's superseded one with no place of a deleted one (series, reception,
// held time), which the schema refuses for a superseded revision; the
// publish is taken, and the revision resolves as superseded by the edit.
func testEditAfterPurgedDelete(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 1, 2, 0, at(0), "stu-1")
	e.finish(a)
	x := a.files[0].SOPInstanceUID
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: x}
	d := e.prepareDelete(target, 2000)
	e.commit(d.ID, 202, nil)
	e.purgeNow(d.ID, 204)
	e.finish(e.archive("recv", 1, 1, 1, 0, at(300), "stu-1"))
	c, targets, err := e.prepareEdit(target, 500)
	e.ok("PrepareCorrection of an edit of an instance received again", err)
	if len(targets) != 1 || targets[0].Revision != 1 {
		e.Fatalf("the edit's targets are %+v, want the instance at revision 1", targets)
	}
	e.commitEdit(c, targets, 502)
	got, err := e.p.ResolveInstances(e.ctx, []tenant.InstanceRef{{UID: x, Revision: 1}})
	e.ok("ResolveInstances", err)
	if len(got) != 1 || got[0].Disposition != tenant.ResolvedSuperseded || got[0].Correction != c.ID {
		e.Errorf("revision 1 of the instance resolves as %+v, want superseded by the edit %s", got, c.ID)
	}
}
