// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestPixelRerunAsksWhyBeforeItWrites guards the pixel re-run from the
// de-identification job form: picked as the job, its summary counts what it
// reads and says it writes revisions; starting it asks for the tenant typed
// and a reason, and only then sends the pixel re-run of the target with that
// reason and no version, as "deid rerun --pixels" does.
func TestPixelRerunAsksWhyBeforeItWrites(t *testing.T) {
	r := newRig(t, 120, 40, deidJobSetup)
	r.key("enter", "enter", "w", "v")
	r.expect("De-identification job in t000")
	r.pick(lblDeidJob, deidPixelWords)
	wantCommand(r, "nopacs deid rerun t000 --pixels --reason TEXT")
	r.focus(lblDeidTarget)
	r.key("enter", "enter")
	wantCommand(r, "nopacs deid rerun t000 pat-a --pixels --reason TEXT")
	r.submitPicker()
	r.expect("Start: "+deidPixelWords, "becomes a new revision")
	if r.calls("CreateJob") != 1 {
		t.Fatalf("before the summary was confirmed: %d CreateJob calls, want the count alone", r.calls("CreateJob"))
	}
	r.key("s")
	r.expect("Blank the pixels again over pat-a")
	if r.calls("CreateJob") != 1 {
		t.Fatal("a job was made before the reason was asked")
	}
	r.typeText("t000")
	r.key("tab")
	r.key("enter")
	r.expect("say why the pixels are blanked again")
	r.typeText("the template now covers the date line")
	r.key("enter")
	r.expect("Job job_1", "re-run job job_1 queued")
	req, _ := r.fake.LastRequest("/nopacs.v1.JobService/CreateJob").(*v1.CreateJobRequest)
	dj := req.GetDeid()
	if req.GetValidateOnly() || dj.GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS || dj.GetPatientLabel() != "pat-a" ||
		dj.GetProfile() != "" || dj.GetReason() != "the template now covers the date line" {
		t.Fatalf("the pixel re-run asked for: %v", req)
	}
}
