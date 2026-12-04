// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// deidJobSetup is a tenant with a catalog and a profile of two versions.
func deidJobSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.AddProfileVersion("t000", "research")
	f.AddProfileVersion("t000", "research")
}

// TestDeidJobStartsAfterASummaryOfWhatItReads guards the start of a check and
// of a dry run: the target is picked from the catalog, the profile version
// after its profile, a summary counts what the job reads from the catalog
// (and says it was counted here) before any job exists, leaving it starts
// nothing, and the job the server is asked for carries the mode, target and
// version that were picked.
func TestDeidJobStartsAfterASummaryOfWhatItReads(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, deidJobSetup)
		r.key("enter", "enter", "w", "v")
		r.expect("De-identification job in t000")
		wantCommand(r, "nopacs deid check t000")

		// A check over one patient.
		r.focus(lblDeidTarget)
		r.key("enter", "enter")
		wantCommand(r, "nopacs deid check t000 pat-a")
		r.submitPicker()
		r.expect("Start: check against the version each instance records", "Series", "Instances", "2")
		r.refuse("counted by this program")
		// The one call so far is the server's count, asked with validate_only.
		first, _ := r.fake.LastRequest("/nopacs.v1.JobService/CreateJob").(*v1.CreateJobRequest)
		if r.calls("CreateJob") != 1 || !first.GetValidateOnly() {
			t.Fatalf("before the summary was confirmed: %d CreateJob calls, last %v; want one with validate_only", r.calls("CreateJob"), first)
		}
		r.key("x")
		r.expect("Jobs of t000")
		if r.calls("CreateJob") != 1 {
			t.Fatalf("a job was made by leaving the summary")
		}

		r.key("v")
		r.focus(lblDeidTarget)
		r.key("enter", "enter")
		r.submitPicker()
		r.key("s")
		r.expect("Jobs of t000", "check job job_1 queued")
		req, _ := r.fake.LastRequest("/nopacs.v1.JobService/CreateJob").(*v1.CreateJobRequest)
		if dj := req.GetDeid(); dj.GetMode() != v1.DeidJobMode_DEID_JOB_MODE_CHECK || dj.GetPatientLabel() != "pat-a" || dj.GetProfile() != "" {
			t.Fatalf("the check asked for: %v", req)
		}

		// A dry run of a version of a profile over the whole tenant.
		r.key("v")
		r.pick(lblDeidJob, deidDryWords)
		r.focus(lblDeidVersion)
		r.key("enter")
		r.expect("Pick a profile version", "2", "1")
		r.key("enter")
		wantCommand(r, "nopacs deid dry-run t000 research@2")
		r.key("enter")
		r.expect("Start: dry run of a profile version", "every archived instance of the tenant", "research@2")
		r.key("s")
		r.expect("Jobs of t000", "dry-run job job_2 queued")
		req, _ = r.fake.LastRequest("/nopacs.v1.JobService/CreateJob").(*v1.CreateJobRequest)
		if dj := req.GetDeid(); dj.GetMode() != v1.DeidJobMode_DEID_JOB_MODE_DRY_RUN || dj.GetProfile() != "research" || dj.GetProfileVersion() != 2 || dj.GetPatientLabel() != "" {
			t.Fatalf("the dry run asked for: %v", req)
		}
	})
}

// TestDeidJobIsOfferedToOperatorsOnly guards the key that starts a
// de-identification job: an operator has it on the jobs list and a reader has
// not.
func TestDeidJobIsOfferedToOperatorsOnly(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, deidJobSetup)
	r.key("w")
	r.expect("Jobs of t000")
	r.key("tab")
	r.expect("check de-identification")
	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, deidJobSetup)
	r.key("w")
	r.expect("Jobs of t000")
	r.refuse("v check de-identification")
}

// TestJobScreensShowTheirCommands guards the command of a job's screen, of its
// cancel and of its retry.
func TestJobScreensShowTheirCommands(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		sendTenant(f)
		f.AddJob("t000", &v1.Job{Id: "job_5", State: v1.JobState_JOB_STATE_FAILED, CreateTime: timestamp(-3), StateTime: timestamp(-3),
			Kind: &v1.Job_Send{Send: &v1.SendJob{Sender: "pacs", PatientLabel: "pat-0018"}}, Counts: jobCounts(90, 0)})
	})
	r.key("enter", "enter", "w", "down", "enter")
	r.expect("Job job_5")
	wantCommand(r, "nopacs job show t000 job_5")
	r.key("c")
	wantCommand(r, "nopacs job cancel t000 job_5")
	r.key("esc", "r")
	wantCommand(r, "nopacs job retry t000 job_5")
}
