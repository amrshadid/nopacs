// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestMoveReadsTheTargetAgainBeforeDeleting guards the move's last check:
// copies that left the target's catalog after they were confirmed keep the
// source, whose delete would otherwise be the only loss of the data. The job
// ends partial with its reason and the delete is never asked.
func TestMoveReadsTheTargetAgainBeforeDeleting(t *testing.T) {
	r := newRig(t, true)
	r.tgt.afterProvenance = func() {
		// Called inside the confirmation, with the target's lock held: the
		// copies are lost once every instance is confirmed.
		clear(r.tgt.held)
	}
	id := r.queue("stu-1", true)
	tj := r.runUntilEnded(id)
	if tj.Job.State != tenant.JobPartial || tj.Job.Reason != reasonTargetChanged || tj.DeleteCorrection != "" ||
		r.deleter.previews.Load() != 0 || r.deleter.deletes.Load() != 0 {
		t.Fatalf("the move ended %+v (previews %d, deletes %d), want partial %q and no delete asked", tj, r.deleter.previews.Load(),
			r.deleter.deletes.Load(), reasonTargetChanged)
	}
}

// TestReceiverChangedMidCopyTakesNoMoreAsReceived guards what leaves the
// source when the target's receiver is changed while the job copies: once it
// archives as received, an instance the source archived as received is
// refused by the receiver itself (nothing lands) and failed as as_received;
// and the one copy made before the change, de-identified under a profile the
// receiver no longer names, is not confirmed either, so nothing of the
// source counts as in the target under a receiver that does not de-identify.
func TestReceiverChangedMidCopyTakesNoMoreAsReceived(t *testing.T) {
	r := newRig(t, true)
	r.cfg.Workers = 1
	r.src.archive("stu-3", true, seriesFiles{label: "ser-a", files: generated(t, 12)[8:11]})
	r.tgt.afterAccept = func(n int) {
		if n == 1 {
			// Called with the target's lock held, after the first file.
			r.tgt.rcv.Profile = tenant.ProfileRef{}
		}
	}
	id := r.queue("stu-3", false)
	tj := r.runUntilEnded(id)
	if n := r.tgt.timesAccepted(); n != 1 {
		t.Fatalf("the target took %d files, want only the one before the change", n)
	}
	if tj.Job.State != tenant.JobPartial || tj.Items.Confirmed != 0 || tj.Items.Failed != 3 {
		t.Fatalf("the job ended %+v, want partial with none confirmed and three failed", tj)
	}
	fails, _, err := r.src.ListJobFailures(r.src.ctx, id, true, master.Page{Limit: 10})
	if err != nil || len(fails) != 3 {
		t.Fatalf("failures: %+v, %v", fails, err)
	}
	asReceived, profile := 0, 0
	for _, f := range fails {
		switch {
		case f.Code == tenant.FailureAsReceived:
			asReceived++
		case f.Code == tenant.FailurePeerRefused && f.Detail == tenant.TransferDetailRcvProfile:
			profile++
		default:
			t.Errorf("a failure %+v, want as_received, or peer_refused for the receiver's profile", f)
		}
	}
	if asReceived != 2 || profile != 1 {
		t.Errorf("%d failed as received and %d for the profile, want two and one: %+v", asReceived, profile, fails)
	}
}

// TestStopAfterTheDeleteIsFoundByTheJobsReason guards a stop between a move's
// delete and its record: the next pass finds the source gone, finds the delete
// by the job named in its reason, records it and ends done; and a source
// deleted by something else ends partial.
func TestStopAfterTheDeleteIsFoundByTheJobsReason(t *testing.T) {
	r := newRig(t, false)
	r.src.failRecord.Store(true)
	id := r.queue("stu-1", true)
	run := r.runner()
	if _, err := run.Run(r.src.ctx, id); err == nil {
		t.Fatal("the first pass was not stopped at the record of the delete")
	}
	if r.deleter.deletes.Load() != 1 {
		t.Fatalf("the source was deleted %d times in the first pass, want once", r.deleter.deletes.Load())
	}
	tj := r.runUntilEnded(id)
	if tj.Job.State != tenant.JobDone || tj.DeleteCorrection == "" || r.deleter.deletes.Load() != 1 {
		t.Fatalf("after the stop the job ended %+v (deletes %d), want done, its delete recorded and no second", tj, r.deleter.deletes.Load())
	}

	other := newRig(t, false)
	oid := other.queue("stu-1", true)
	other.cfg.Deleter = nil
	// Everything is copied and confirmed; then the patient goes without the job.
	other.tgt.afterProvenance = func() { other.src.gone.Store(true) }
	other.cfg.Deleter = func(context.Context) (Deleter, func(), error) { return other.deleter, func() {}, nil }
	got := other.runUntilEnded(oid)
	if got.Job.State != tenant.JobPartial || got.Job.Reason != reasonSourceGone || other.deleter.deletes.Load() != 0 {
		t.Fatalf("a source deleted by someone else: the job ended %+v, want partial %q", got, reasonSourceGone)
	}
}

// TestDeletePreviewMustCoverWhatWasCopied guards the move's delete against an
// instance archived between the source's check and the delete's own preview:
// the preview counts more than was copied, so nothing is deleted and the job
// ends partial.
func TestDeletePreviewMustCoverWhatWasCopied(t *testing.T) {
	r := newRig(t, false)
	id := r.queue("", true)
	r.deleter.beforePreview = func() {
		r.src.archive("stu-9", false, seriesFiles{label: "ser-c", files: [][]byte{generated(t, 7)[6]}})
	}
	tj := r.runUntilEnded(id)
	if tj.Job.State != tenant.JobPartial || tj.Job.Reason != reasonPreviewDiffer || r.deleter.deletes.Load() != 0 {
		t.Fatalf("the move ended %+v (deletes %d), want partial %q with nothing deleted", tj, r.deleter.deletes.Load(), reasonPreviewDiffer)
	}
}

// TestWaitingPastTransferWaitEndsTheJobFailed guards the bound on retrying:
// a target that refuses every file keeps the job waiting until transfer.wait
// has passed on the clock, and then the job ends failed, so its patient is
// free again.
func TestWaitingPastTransferWaitEndsTheJobFailed(t *testing.T) {
	r := newRig(t, false)
	r.tgt.busy.Store(true)
	r.cfg.Wait = func(context.Context) (time.Duration, error) { return 2 * time.Hour, nil }
	id := r.queue("stu-1", false)
	run := r.runner()
	res, err := run.Run(r.src.ctx, id)
	if err != nil || !res.Waiting || res.Ended {
		t.Fatalf("a pass against a busy target: %+v, %v, want waiting", res, err)
	}
	r.src.now.Add(int64(time.Hour / time.Microsecond))
	if res, err = run.Run(r.src.ctx, id); err != nil || !res.Waiting {
		t.Fatalf("a pass within transfer.wait: %+v, %v, want still waiting", res, err)
	}
	r.src.now.Add(int64(2 * time.Hour / time.Microsecond))
	res, err = run.Run(r.src.ctx, id)
	if err != nil || !res.Ended {
		t.Fatalf("a pass past transfer.wait: %+v, %v, want ended", res, err)
	}
	tj, _ := r.src.TransferJob(r.src.ctx, id)
	if tj.Job.State != tenant.JobFailed || tj.Job.Reason != reasonWaited {
		t.Fatalf("the job is %+v, want failed %q", tj.Job, reasonWaited)
	}
	// The patient is free: another transfer of it can be made.
	if _, err := r.src.QueueTransfer(r.src.ctx, tenant.TransferQueue{ID: r.src.id("job"), Target: tenant.JobTarget{PatientLabel: "pat-01"}, TargetTenant: "other",
		TargetTenantID: "T0000000000002", Receiver: "xfer", SourceTenant: "lab", Reason: "again", Now: r.src.clock()}, r.src.audit(), nil); err != nil {
		t.Fatalf("a transfer of the patient after the first failed: %v", err)
	}
}

// TestDeletingStepIsNotEndedByTransferWait guards a move at its last step:
// the corrections engine does not answer for longer than transfer.wait, and
// the job keeps waiting rather than end failed (which would record the source
// kept while its delete may be in the making); once the engine answers, the
// delete is made once and the job ends done.
func TestDeletingStepIsNotEndedByTransferWait(t *testing.T) {
	r := newRig(t, false)
	r.cfg.Wait = func(context.Context) (time.Duration, error) { return 2 * time.Hour, nil }
	var down atomic.Bool
	down.Store(true)
	r.cfg.Deleter = func(context.Context) (Deleter, func(), error) {
		if down.Load() {
			return nil, nil, fault.New(fault.Unavailable, "the corrections engine does not answer")
		}
		return r.deleter, func() {}, nil
	}
	id := r.queue("stu-1", true)
	run := r.runner()
	var res Result
	for range 20 {
		var err error
		if res, err = run.Run(r.src.ctx, id); err == nil && res.Ended {
			t.Fatalf("the move ended before its delete: %+v", res)
		}
		if res.Step == tenant.TransferDeleting && res.Waiting {
			break
		}
	}
	if res.Step != tenant.TransferDeleting || !res.Waiting {
		t.Fatalf("the move did not reach its delete: %+v", res)
	}
	r.src.now.Add(int64(3 * time.Hour / time.Microsecond))
	if res, _ = run.Run(r.src.ctx, id); res.Ended || !res.Waiting {
		t.Fatalf("a pass of the delete past transfer.wait: %+v, want still waiting", res)
	}
	r.src.now.Add(int64(3 * time.Hour / time.Microsecond))
	if res, _ = run.Run(r.src.ctx, id); res.Ended || !res.Waiting {
		t.Fatalf("a second pass of the delete past transfer.wait: %+v, want still waiting", res)
	}
	tj, err := r.src.TransferJob(r.src.ctx, id)
	if err != nil || tj.Job.State.Ended() || tj.Step != tenant.TransferDeleting {
		t.Fatalf("the job is %+v (%v), want running at its delete", tj, err)
	}
	down.Store(false)
	tj = r.runUntilEnded(id)
	if tj.Job.State != tenant.JobDone || tj.DeleteCorrection == "" || r.deleter.deletes.Load() != 1 {
		t.Fatalf("the move ended %+v (deletes %d), want done with its one delete recorded", tj, r.deleter.deletes.Load())
	}
}
