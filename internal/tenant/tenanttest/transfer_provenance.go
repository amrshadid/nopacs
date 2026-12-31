// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of how long the provenance of an instance that came in by a
// transfer lasts: as long as the copy it is about.

// cameFrom returns the provenance of the instance uid from the source tenant,
// recorded at when; the source's job is named after the tenant.
func cameFrom(source, uid string, when time.Time) tenant.TransferProvenance {
	return tenant.TransferProvenance{SOPInstanceUID: uid, SourceTenantID: source, Path: label.Path{Patient: "p-" + source, Study: "s", Series: "c"},
		Revision: 1, JobID: "job-" + source, Recorded: when}
}

// recordFrom records that the instance uid came from the source tenant.
func recordFrom(e *penv, source, uid string, when time.Time) {
	e.Helper()
	e.ok("RecordTransferProvenance", e.p.RecordTransferProvenance(e.ctx, []tenant.TransferProvenance{cameFrom(source, uid, when)}))
}

// wantFrom fails unless every read of the provenance of the instance uid
// names the source tenant, or none answers it when source is empty. It asks
// the list of each source in sources, so a row left under another one's job
// is seen as well.
func wantFrom(e *penv, when, uid, source string, sources ...string) {
	e.Helper()
	one, found, err := e.p.TransferProvenanceOf(e.ctx, uid)
	e.ok("TransferProvenanceOf", err)
	if found != (source != "") || one.SourceTenantID != source {
		e.Errorf("%s the instance came from %q (found %v), want %q", when, one.SourceTenantID, found, source)
	}
	read, err := e.p.ReadTransferProvenance(e.ctx, []string{uid})
	e.ok("ReadTransferProvenance", err)
	if p, ok := read[uid]; ok != (source != "") || p.SourceTenantID != source {
		e.Errorf("%s the batched read answers %q (found %v), want %q", when, p.SourceTenantID, ok, source)
	}
	for _, s := range sources {
		rows, _, err := e.p.ListTransferProvenance(e.ctx, "job-"+s, master.Page{Limit: 100})
		e.ok("ListTransferProvenance", err)
		listed := false
		for _, p := range rows {
			listed = listed || p.SOPInstanceUID == uid
		}
		if listed != (s == source) {
			e.Errorf("%s the list of the job of %q holds the instance: %v, want %v", when, s, listed, s == source)
		}
	}
}

// purgeStudy deletes the study stu-1 of pat-01 at second s and purges the
// delete at the end of its grace, which it returns.
func (e *cenv) purgeStudy(s int) time.Time {
	e.Helper()
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, s)
	c = e.commit(c.ID, s+100, nil)
	_, err := e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: c.PurgeAfter})
	e.ok("FinishPurge", err)
	return c.PurgeAfter
}

// testTransferProvenanceEndsWithThePurge guards what an instance is said to
// have come from once it is transferred again: a row stays through a
// delete's grace, so an undo finds it, and goes with the purge, so the same
// instance transferred from another tenant names that one; an instance of
// another study keeps its row. The first row is recorded by a clock ahead of
// the second arrival's, so no comparison of times tells it is out of date:
// only its removal by the purge does.
func testTransferProvenanceEndsWithThePurge(e *tenv) {
	e.transferSetup()
	uid, other := uidOf(3, 100), uidOf(3, 200)
	recordFrom(e.penv, "t-one", uid, at(300).Add(30*day))
	recordFrom(e.penv, "t-one", other, at(300))
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 500)
	e.commit(c.ID, 600, nil)
	wantFrom(e.penv, "in the delete's grace", uid, "t-one", "t-one")
	_, err := e.p.UndoCorrection(e.ctx, c.ID, "the wrong study", at(700), e.audit(), nil)
	e.ok("UndoCorrection", err)
	wantFrom(e.penv, "after the undo", uid, "t-one", "t-one")

	purged := e.purgeStudy(800)
	wantFrom(e.penv, "after the purge", uid, "", "t-one")
	wantFrom(e.penv, "after the purge of another study", other, "t-one", "t-one")
	e.archiveSeries("recv", 1, []int{100, 101}, 100, purged.Add(time.Hour), "stu-1", nil)
	wantFrom(e.penv, "received again", uid, "", "t-one")
	recordFrom(e.penv, "t-two", uid, purged.Add(2*time.Hour))
	wantFrom(e.penv, "transferred again from another tenant", uid, "t-two", "t-one", "t-two")
}

// testTransferProvenanceLeftBehind guards a row that outlived its instance's
// purge, as versions before the purge removed it left them: it is not
// answered while the instance is gone, nor once the instance was received
// again, and the next transfer of the instance writes its own source over
// it. The rows of a copy still held are never written over, one recorded by
// a clock set back since the copy was archived included.
func testTransferProvenanceLeftBehind(e *tenv) {
	e.transferSetup()
	uid := uidOf(3, 100)
	purged := e.purgeStudy(500)
	// The instance is gone, so the row is kept as the earlier versions left
	// it, with its own time.
	recordFrom(e.penv, "t-one", uid, at(300))
	wantFrom(e.penv, "a row left by a purge", uid, "", "t-one")
	again := purged.Add(time.Hour)
	e.archiveSeries("recv", 1, []int{100, 101}, 100, again, "stu-1", nil)
	wantFrom(e.penv, "a row left by a purge, the instance received again", uid, "", "t-one")
	// The clock is set back between the archive and the confirmation.
	recordFrom(e.penv, "t-two", uid, purged)
	wantFrom(e.penv, "transferred again from another tenant", uid, "t-two", "t-one", "t-two")
	recordFrom(e.penv, "t-three", uid, again.Add(day))
	wantFrom(e.penv, "found held by a third transfer", uid, "t-two", "t-one", "t-two", "t-three")
}

// testRebuildDropsGoneProvenance guards a rebuild's activation: an instance
// the new catalog does not hold (its file was not found) loses its
// provenance, one it holds keeps it, and so does one a delete hides, whose
// undo is still possible.
func testRebuildDropsGoneProvenance(e *renv) {
	e.rebuildSetup()
	c := &cenv{senv: e.senv}
	hidden := uidOf(3, 500)
	del := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 1)
	c.commit(del.ID, 3, nil)
	live := e.liveSeries()
	if len(live) != 2 {
		e.Fatalf("%d series shown, want the 2 of stu-1", len(live))
	}
	kept, gone := live[0].instances[0].SOPInstanceUID, live[1].instances[0].SOPInstanceUID
	for _, uid := range []string{kept, gone, hidden} {
		recordFrom(e.penv, "t-one", uid, at(5))
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, live[:1], 1000)
	wantFrom(e.penv, "before the activation", gone, "t-one", "t-one")
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	wantFrom(e.penv, "after the activation", kept, "t-one", "t-one")
	wantFrom(e.penv, "after the activation", hidden, "t-one", "t-one")
	wantFrom(e.penv, "after the activation", gone, "", "t-one")
	// Earlier versions left the row there: it is not answered either.
	recordFrom(e.penv, "t-one", gone, at(5))
	wantFrom(e.penv, "a row left by an activation", gone, "", "t-one")
}
