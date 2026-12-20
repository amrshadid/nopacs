// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// batchSetup is tenant t000 with one study of two series, and a hold and a
// retention minimum on the first series' preview.
func batchSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.SetBatchItem(func(it *v1.DeleteBatchItem) {
		if it.GetTarget().GetSeriesLabel() == "ser-1" {
			it.Holds = []string{"litigation"}
		}
		if it.GetTarget().GetSeriesLabel() == "ser-2" {
			it.StudiesUnderMinimum, it.KeepUntil, it.Replicas = 1, timestamp(24*30), []string{"copy"}
		}
	})
}

// markBoth opens the series of the first study and marks both for a batch.
func markBoth(r *rig) {
	r.key("enter", "enter", "c", "enter", "enter")
	r.expect("Series of pat-a/stu-1", "ser-1", "ser-2")
	r.key("space")
	r.expect("pat-a/stu-1/ser-1 marked (1 marked)")
	r.key("down", "space")
	r.expect("pat-a/stu-1/ser-2 marked (2 marked)")
}

// TestBatchDeleteFromMarkedRowsPreviewsThenFollowsItsJob guards the whole batch
// flow: rows marked in the catalog become the targets; the preview shows each with
// its hold, its retention minimum and its replicas; the confirmation needs the
// tenant's name; and the job the batch made is followed, with each target's
// outcome, and paused, resumed and canceled.
func TestBatchDeleteFromMarkedRowsPreviewsThenFollowsItsJob(t *testing.T) {
	r := newRig(t, 120, 40, batchSetup)
	markBoth(r)
	r.key("b")
	r.expect("Delete a batch in t000", "2 marked in the catalog")
	batches := r.calls("DeleteBatch")
	// No reason: refused before anything is sent.
	r.key("enter", "enter", "enter")
	r.expect("say why the data is deleted")
	if r.calls("DeleteBatch") != batches {
		t.Fatalf("a preview was asked for with no reason")
	}
	r.typeText("consent withdrawn")
	r.key("enter")
	if r.calls("DeleteBatch") != batches+1 {
		t.Fatalf("DeleteBatch was called %d times for the preview", r.calls("DeleteBatch")-batches)
	}
	r.expect("Delete 2 targets of t000", "─ What it deletes ")
	r.expectRow("Targets", "2")
	r.expectRow("Held (skipped)", "0")
	r.expectRow("Instances", "2")
	r.expectRow("Confirm token", "fake-batch.")
	r.expectWhole("─ Targets ", "HELD by litigation", "KEPT by a retention rule", "replicas copy")
	r.expectRow("pat-a/stu-1/ser-1", "1 instances")
	r.expectRow("pat-a/stu-1/ser-2", "1 instances")

	r.key("c")
	r.expect("deletes each target in turn")
	r.key("enter")
	r.expect("not done: type t000 exactly")
	if r.calls("DeleteBatch") != batches+1 {
		t.Fatalf("a batch was started with the tenant's name not typed")
	}
	r.typeText("t000")
	r.key("enter")
	if r.calls("DeleteBatch") != batches+2 {
		t.Fatalf("the batch was not started")
	}
	r.expect("Job job_1", "t targets", "pause")
	r.refuse("p resume")
	r.expectRow("Deletes", "2 targets, one at a time")
	r.expectRow("Delete reason", "consent withdrawn")

	// The targets, and what became of each.
	r.key("t")
	r.expect("Targets of job job_1", "pat-a/stu-1/ser-1", "pending", "pat-a/stu-1/ser-2")
	r.fake.SetBatchOutcome("t000", "job_1", 1, v1.DeleteBatchOutcome_DELETE_BATCH_OUTCOME_SKIPPED_HELD, "")
	r.fake.SetBatchOutcome("t000", "job_1", 2, v1.DeleteBatchOutcome_DELETE_BATCH_OUTCOME_DELETED, "cor_9")
	r.key("ctrl+r")
	r.expect("skipped-held", "deleted", "cor_9")
	r.key("esc")

	// Pause, resume and cancel.
	r.key("p")
	r.expectRow("Paused", "yes (job resume goes on)")
	r.expect("job job_1 is paused")
	if r.calls("PauseJob") != 1 {
		t.Fatalf("the pause was not sent")
	}
	r.expect("resume")
	r.key("p")
	r.refuse("yes (job resume goes on)")
	r.expectRow("Paused", "no")
	r.expect("job job_1 is running again")
	if r.calls("ResumeJob") != 1 {
		t.Fatalf("the resume was not sent")
	}
	r.key("c")
	r.typeText("job_1")
	r.key("enter")
	if r.calls("CancelJob") != 1 {
		t.Fatalf("the cancel was not sent")
	}
	// The marks were used up by the batch.
	if got := r.m.c.marked.marked("t000"); len(got) != 0 {
		t.Errorf("the marks stayed after the batch: %v", got)
	}
}

// markFirstPatient marks the first patient of the catalog (pat-a) and goes
// back to the tenant's screen, with the mark kept for the corrections' batch.
func markFirstPatient(r *rig) {
	r.key("enter", "enter", "c", "space")
	r.expect("pat-a marked (1 marked)")
	r.key("esc")
}

// TestBatchDeleteTakesTheSelectionOrAFilterAndNotBoth guards the targets of a
// batch: the selection, or a catalog filter that selects the series, one of
// the two; nothing named, a selection that leaves a part out, a filter that
// selects no series or is not key=value, each says so before anything is
// asked of the server.
func TestBatchDeleteTakesTheSelectionOrAFilterAndNotBoth(t *testing.T) {
	r := newRig(t, 120, 40, batchSetup)
	r.key("enter", "enter", "x", "b")
	r.expect("Delete a batch in t000", "0 marked")
	batches := r.calls("DeleteBatch")
	r.fill("", "duplicates")
	r.key("enter")
	r.expect("mark rows in the catalog with space, or give a filter")
	r.key("shift+tab")
	r.typeText("color=red")
	r.key("enter", "enter")
	r.expect("is not a filter")
	// The refusal puts the cursor on the field that was wrong.
	r.key("ctrl+u")
	r.typeText("modality=PT")
	r.key("enter", "enter")
	r.expect("no series of the tenant matches the filter")
	if r.calls("DeleteBatch") != batches {
		t.Fatalf("a batch was previewed with no target")
	}
	r.key("shift+tab", "ctrl+u")
	r.typeText("modality=SR")
	r.key("enter", "enter")
	r.expect("Delete 1 targets of t000")
	r.expectRow("pat-a/stu-1/ser-2", "1 instances")
	if r.calls("DeleteBatch") != batches+1 {
		t.Fatalf("the filter's preview was not asked for")
	}

	// A selection and a filter together are refused.
	r = newRig(t, 120, 40, batchSetup)
	markFirstPatient(r)
	r.key("x", "b")
	r.expect("Delete a batch in t000", "1 marked")
	r.fill("modality=SR", "duplicates")
	r.key("enter")
	r.expect("the selection is not empty: clear it")

	// A part left out of a selected branch is written as the series that
	// remain, and only those are deleted.
	r = newRig(t, 120, 40, batchSetup)
	markFirstPatient(r)
	r.key("c", "enter", "enter", "space")
	r.expect("is left out of pat-a")
	r.key("esc", "esc", "esc", "x", "b")
	r.expect("Delete a batch in t000", "1 marked")
	r.fill("", "duplicates")
	r.key("enter")
	r.expect("Delete 1 targets of t000")
	r.expectRow("pat-a/stu-1/ser-2", "1 instances")
	r.refuse("pat-a/stu-1/ser-1")
	if got := r.m.c.marked.excludedRefs("t000"); len(got) != 0 {
		t.Errorf("the selection still leaves %v out after it was written as the references that remain", got)
	}
}

// TestBatchDeleteRefusedToAMaskedKeyShowsItsReason guards a masked key's batch:
// the server refuses it and the form shows why; the batch key is not offered
// to a key known to be masked.
func TestBatchDeleteRefusedToAMaskedKeyShowsItsReason(t *testing.T) {
	r := newRig(t, 120, 40, batchSetup)
	markFirstPatient(r)
	r.fake.SetCallerMasked(true)
	r.key("x", "b")
	r.fill("", "duplicates")
	r.key("enter")
	r.expect("a masked key may not delete in bulk; a person does", "Delete a batch in t000")
}

// TestBatchRefusalAtTheConfirmationShowsItsReasonCode guards a batch the server
// refuses at its confirmation for a reason of the contract's own: the code and the
// message show on the form.
func TestBatchRefusalAtTheConfirmationShowsItsReasonCode(t *testing.T) {
	r := newRig(t, 120, 40, batchSetup)
	markFirstPatient(r)
	r.key("x", "b")
	r.fill("", "duplicates")
	r.key("enter", "c")
	r.fake.FailWithReason(nopacsv1connect.CorrectionServiceDeleteBatchProcedure, fault.Precondition, "a retention rule keeps pat-a", fault.ReasonRetentionMinimum, 0)
	r.typeText("t000")
	r.key("enter")
	r.expect("RETENTION_MINIMUM: a retention rule keeps pat-a", "deletes each target in turn")
}

// TestBatchJobKeysFollowTheRole guards the keys of a batch job: an operator
// lists its targets and is offered no resume, which is the admin's, so a paused
// job offers an operator nothing to pause; an admin resumes it with the key that
// pauses it; a masked key does not; and a server that refuses a masked key's
// resume says why.
func TestBatchJobKeysFollowTheRole(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.AddJob("t000", &v1.Job{Id: "job_8", State: v1.JobState_JOB_STATE_RUNNING, Paused: true, CreateTime: timestamp(-1), StateTime: timestamp(-1),
			Kind: &v1.Job_DeleteBatch{DeleteBatch: &v1.DeleteBatchJob{Reason: "consent withdrawn", Targets: 3}}, Counts: &v1.JobCounts{Series: 3, Listed: true}})
	}
	open := func(r *rig) {
		r.key("w", "enter")
		r.expect("Job job_8")
		r.expectRow("Paused", "yes (job resume goes on)")
		helpOf(r, "Job job_8")
	}
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, setup)
	open(r)
	r.expect("targets")
	r.refuse("resume")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, setup)
	open(r)
	r.expect("targets", "resume")

	r = openKeyTenant(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(setup))
	open(r)
	r.expect("targets")
	r.refuse("resume")

	// A server refuses a masked key's resume though the screen offered it.
	r = newRig(t, 120, 40, setup)
	r.fake.SetCallerMasked(true)
	r.key("enter", "enter", "w", "enter")
	r.expect("Job job_8")
	r.key("p")
	r.expect("job resume: a masked key may not delete in bulk; a person does")
}
