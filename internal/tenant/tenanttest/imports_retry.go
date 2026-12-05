// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// importShape is the receiver's shape every retry test's jobs are made with.
const importShape = "shape-one"

// newShapedImport makes an import job of the path, at T0, with a map, a
// retention start a day before and a shape, so a retry has them to keep.
func (e *ienv) newShapedImport(id, path string) tenant.Job {
	e.Helper()
	m := tenant.ImportMap{KeyColumns: []string{"label"}, ValueColumn: "subject_label", KeyParts: []string{"study"}, Gives: "patient"}
	j, err := e.p.CreateImportJob(e.ctx, tenant.NewImportJob{ID: id, Receiver: importReceiver, Path: path, MapCSV: []byte("label,subject_label\nS1,P1\n"),
		Map: m, FailuresKept: tenant.MinFailuresKept, RetentionStart: T0.Add(-24 * time.Hour), Shape: importShape, Created: T0}, e.audit(), nil)
	e.ok("CreateImportJob", err)
	return j
}

// retryFolders returns the folders of the units of a job, in the order
// they are listed, with whether each is a listing unit and its state.
func (e *ienv) retryFolders(id string) (folders []string, listing []bool, states []tenant.ImportUnitState) {
	e.Helper()
	units := allPages(e.penv, 10, func(p master.Page) ([]tenant.ImportUnit, string, error) {
		return e.p.ListImportUnits(e.ctx, id, tenant.ImportUnitFilter{}, p)
	})
	for _, u := range units {
		folders, listing, states = append(folders, u.Folder), append(listing, u.Listing), append(states, u.State)
	}
	return folders, listing, states
}

// testImportRetry guards RetryImportJob: a job not ended, an unknown one,
// and one whose receiver's shape changed are refused; a job ended with
// units that failed or skipped a file too large makes a new job of exactly
// those units, with the original's path, map, map configuration,
// retention start and shape, retry_of set, no listing unit, and its walks
// still to do; a unit that skipped a file for not being DICOM is not
// among them; a second retry is answered as it stands; the retry's counts
// reconcile; a job with nothing to walk again, and one whose path overlaps
// a job in progress, are refused; a job whose listing unit failed retries
// that unit, as a listing unit.
func testImportRetry(e *ienv) {
	e.setupImport()
	e.newShapedImport("j", "p")
	lw := e.claimImport("w", at(1))
	e.start(lw, at(1))
	_, err := e.p.AddImportUnits(e.ctx, lw.Fence(), []string{"p/s1", "p/s2", "p/s3", "p/s4"}, at(2))
	e.ok("AddImportUnits", err)
	e.endWalk(lw, at(3))
	_, _, err = e.p.RetryImportJob(e.ctx, "j", "r0", importShape, at(4), e.audit(), nil)
	e.wantPrecondition("a retry of a job still running", err)
	_, _, err = e.p.RetryImportJob(e.ctx, "nope", "r0", importShape, at(4), e.audit(), nil)
	e.wantKind("a retry of a job the tenant does not have", err, fault.NotFound)

	units := e.claimUnits(4, at(5))
	e.skip(units["p/s1"], "p/s1/x", tenant.SkipTooLarge, tenant.ImportDetailMaxFileBytes)
	e.skip(units["p/s2"], "p/s2/x", tenant.SkipNotPart10, "")
	e.endWalk(units["p/s1"], at(6))
	e.endWalk(units["p/s2"], at(6))
	_, err = e.p.FailImportUnit(e.ctx, units["p/s3"].Fence(), tenant.ImportReasonRootUnavailable, at(6))
	e.ok("FailImportUnit", err)
	e.endWalk(units["p/s4"], at(6))
	if j := e.reconciled("ended", "j"); !j.State.Ended() {
		e.Fatalf("the job is %s, want it ended with its walks", j.State)
	}

	_, _, err = e.p.RetryImportJob(e.ctx, "j", "r1", "another-shape", at(10), e.audit(), nil)
	e.wantPrecondition("a retry after the receiver's shape changed", err)
	_, _, err = e.p.RetryImportJob(e.ctx, "j", "r1", "", at(10), e.audit(), nil)
	e.wantKind("a retry whose caller saw the job not ended and read no shape, the job having ended since", err, fault.Unavailable)
	ended, retry, err := e.p.RetryImportJob(e.ctx, "j", "r1", importShape, at(10), e.audit(), nil)
	e.ok("RetryImportJob", err)
	if ended.ID != "j" || ended.RetryJob != "r1" || retry.ID != "r1" || retry.RetryOf != "j" || retry.Kind != tenant.JobImport ||
		retry.State != tenant.JobQueued || retry.Receiver != importReceiver {
		e.Fatalf("RetryImportJob = %+v and %+v, want the ended job naming r1 and a queued import job retrying it", ended, retry)
	}
	full, err := e.p.ImportJob(e.ctx, "r1")
	e.ok("ImportJob", err)
	i := full.Import
	if i.Path != "p" || string(i.MapCSV) != "label,subject_label\nS1,P1\n" || i.Map.Gives != "patient" || !slices.Equal(i.Map.KeyParts, []string{"study"}) ||
		!i.RetentionStart.Equal(T0.Add(-24*time.Hour)) || i.Shape != importShape || !i.Listed || i.Counts.Units != 2 || i.FailuresKept != tenant.MinFailuresKept {
		e.Errorf("the retry's import is %+v, want the original's path, map, configuration, retention start and shape, listed, two units", i)
	}
	folders, listing, states := e.retryFolders("r1")
	if !slices.Equal(folders, []string{"p/s1", "p/s3"}) || slices.Contains(listing, true) ||
		!slices.Equal(states, []tenant.ImportUnitState{tenant.ImportUnitQueued, tenant.ImportUnitQueued}) {
		e.Errorf("the retry's units are %v (listing %v, %v), want p/s1 and p/s3 queued, none listing: the unit that failed and the one that skipped a file too large, not the one that skipped a file as not DICOM", folders, listing, states)
	}
	e.reconciled("a retry made", "r1")
	again, same, err := e.p.RetryImportJob(e.ctx, "j", "r2", importShape, at(11), e.audit(), nil)
	if err != nil || same.ID != "r1" || again.RetryJob != "r1" {
		e.Errorf("a second retry answered %q, %v; want r1 as it stands", same.ID, err)
	}
	_, _, err = e.p.RetryImportJob(e.ctx, "r1", "r3", importShape, at(12), e.audit(), nil)
	e.wantPrecondition("a retry of the retry while it is queued", err)

	// The retry's units walk and end the job; nothing is left to walk again.
	got := e.claimUnits(2, at(20))
	for _, w := range got {
		e.endWalk(w, at(21))
	}
	if j := e.reconciled("the retry walked", "r1"); j.State != tenant.JobDone {
		e.Errorf("the retry is %s, want done", j.State)
	}
	_, _, err = e.p.RetryImportJob(e.ctx, "r1", "r3", importShape, at(30), e.audit(), nil)
	e.wantPrecondition("a retry of a job with nothing to walk again", err)

	// A listing unit that failed is retried as a listing unit, and the job
	// is not yet listed; a job over the same path in progress refuses it.
	e.newShapedImport("k", "q")
	kw := e.claimImport("w", at(40))
	e.start(kw, at(40))
	_, err = e.p.FailImportUnit(e.ctx, kw.Fence(), tenant.ImportReasonRootUnavailable, at(41))
	e.ok("FailImportUnit of the listing unit", err)
	e.newShapedImport("k2", "q")
	_, _, err = e.p.RetryImportJob(e.ctx, "k", "kr", importShape, at(42), e.audit(), nil)
	e.wantPrecondition("a retry over a path a job in progress reads", err)
	if _, err := e.p.CancelJob(e.ctx, "k2", at(43), e.audit(), nil); err != nil {
		e.Fatalf("CancelJob: %v", err)
	}
	_, _, err = e.p.RetryImportJob(e.ctx, "k", "kr", importShape, at(44), e.audit(), nil)
	e.ok("RetryImportJob of a failed listing unit", err)
	folders, listing, _ = e.retryFolders("kr")
	if !slices.Equal(folders, []string{"q"}) || !slices.Equal(listing, []bool{true}) {
		e.Errorf("the retry's units are %v (listing %v), want the listing unit of q", folders, listing)
	}
	if full, err := e.p.ImportJob(e.ctx, "kr"); err != nil || full.Import.Listed {
		e.Errorf("a retry with a listing unit is %+v (%v), want it not yet listed", full.Import, err)
	}
}

// testImportRetryListing guards the retry of a job whose listing unit failed
// after queuing folders, one done and one cut short: the folders whose units ended done in the ended job
// are not queued again by the retry's listing, so the retry's units are its
// listing unit and the folders the ended job never queued; a folder whose
// unit failed is among the retry's units from the start.
func testImportRetryListing(e *ienv) {
	e.setupImport()
	e.newShapedImport("j", "p")
	lw := e.claimImport("w", at(1))
	e.start(lw, at(1))
	_, err := e.p.AddImportUnits(e.ctx, lw.Fence(), []string{"p/s1", "p/s2"}, at(2))
	e.ok("AddImportUnits", err)
	units := e.claimUnits(1, at(3))
	e.endWalk(units["p/s1"], at(4))
	_, err = e.p.CancelJob(e.ctx, "j", at(4), e.audit(), nil)
	e.ok("CancelJob", err)
	e.endWalk(lw, at(5)) // the worker's walk of the listing unit ends canceled
	if j := e.reconciled("the job canceled", "j"); !j.State.Ended() {
		e.Fatalf("the job is %s, want it ended", j.State)
	}
	// p/s1 ended done; the listing unit and p/s2 were canceled with the job,
	// so the retry walks those two.
	_, retry, err := e.p.RetryImportJob(e.ctx, "j", "r", importShape, at(10), e.audit(), nil)
	e.ok("RetryImportJob", err)
	folders, listing, _ := e.retryFolders(retry.ID)
	if !slices.Equal(folders, []string{"p", "p/s2"}) || !slices.Equal(listing, []bool{true, false}) {
		e.Fatalf("the retry's units are %v (listing %v), want the listing unit of p and p/s2", folders, listing)
	}
	rw := e.claimImport("w", at(11))
	if u := e.start(rw, at(11)); !u.Listing {
		e.Fatalf("the first unit claimed is %q, want the listing unit", u.Folder)
	}
	if _, err := e.p.AddImportUnits(e.ctx, rw.Fence(), []string{"p/s1", "p/s2", "p/s3"}, at(12)); err != nil {
		e.Fatalf("AddImportUnits of the retry's listing: %v", err)
	}
	folders, listing, _ = e.retryFolders(retry.ID)
	if !slices.Equal(folders, []string{"p", "p/s2", "p/s3"}) || !slices.Equal(listing, []bool{true, false, false}) {
		e.Errorf("after the retry's listing the units are %v (listing %v), want p/s1, done in the ended job, left out: p, p/s2 and p/s3", folders, listing)
	}
	e.reconciled("the retry's listing", retry.ID)
}
