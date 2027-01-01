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
		// The job's own screen opens over the list it came from, with the note.
		r.expect("Job job_1", "check job job_1 queued", "queued")
		r.key("esc")
		r.expect("Jobs of t000")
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
		r.expect("Job job_2", "dry-run job job_2 queued")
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

// TestRerunJobSaysWhatACorrectionHolds guards the explanation on a re-run
// job's screen: with the tally of files a still-undoable correction holds, the
// screen says they were not rewritten and how to purge the correction, and
// the arrows and enter open the tenant's corrections; a job without that
// tally shows neither, so a partial job is never blamed on a correction it
// does not have.
func TestRerunJobSaysWhatACorrectionHolds(t *testing.T) {
	r := newRig(t, 140, 40, func(f *fakeserver.Server) {
		sendTenant(f)
		f.AddJob("t000", &v1.Job{Id: "job_2", State: v1.JobState_JOB_STATE_PARTIAL, CreateTime: timestamp(-3), StateTime: timestamp(-3),
			Kind: &v1.Job_Deid{Deid: &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS}}, Counts: jobCounts(97, 3)})
		f.SetJobTallies("t000", "job_2", &v1.JobTally{Key: "hold|skipped|correction", Count: 3})
		f.AddCorrection("t000", &v1.Correction{Id: "cor_1", Kind: v1.CorrectionKind_CORRECTION_KIND_RELABEL, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
			CreateTime: timestamp(-2)})
	})
	r.key("enter", "enter", "w")
	r.expect("job_1", "job_2")
	// The list is newest first: job_1 is under the cursor, job_2 is next.
	r.key("down", "enter")
	r.expect("Job job_2", "─ Held by a correction ")
	r.expectWhole("3 file(s) were not rewritten", "holds them until it is purged", "grace period", "Run the re-run again after the purge", "corrections")
	r.key("down", "enter")
	r.expect("Corrections of t000", "cor_1")

	// A job without the tally says nothing of a correction.
	r.key("esc", "esc")
	r.key("up", "enter")
	r.expect("Job job_1")
	r.refuse("Held by a correction", "not rewritten")
}

// TestRerunJobSaysWhatItLeftUnjudged guards the explanation of the values a
// re-run could not judge: though each of its tallies is smaller than the
// eight the screen draws, the job's screen says how many files hold one, of
// which kind, what it means and what to do, and which files need their own
// version run first; a job without them says nothing of it.
func TestRerunJobSaysWhatItLeftUnjudged(t *testing.T) {
	r := newRig(t, 140, 60, func(f *fakeserver.Server) {
		sendTenant(f)
		f.AddJob("t000", &v1.Job{Id: "job_2", State: v1.JobState_JOB_STATE_PARTIAL, CreateTime: timestamp(-3), StateTime: timestamp(-3),
			Kind: &v1.Job_Deid{Deid: &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN, Profile: "research", ProfileVersion: 2}}, Counts: jobCounts(97, 3)})
		tallies := []*v1.JobTally{{Key: "rerun|undecidable|lookup", Count: 2}, {Key: "hold|deid_failed|rerun_run_own_version_first", Count: 1}}
		for _, tag := range []string{"00080080", "00080081", "00081010", "00081030", "0008103E", "00180060", "00181210", "00204000", "00400254"} {
			tallies = append(tallies, &v1.JobTally{Key: "rerun|element|" + tag + "|remove", Count: 50})
		}
		f.SetJobTallies("t000", "job_2", tallies...)
	})
	r.key("enter", "enter", "w")
	r.expect("job_1", "job_2")
	r.key("down", "enter")
	r.expect("Job job_2", "─ What the re-run left ", "and 3 more")
	r.expectWhole("2 file(s), lookup: a value the version looks up in a table", "so it was left as", "removes or empties the element",
		"1 file(s) were not rewritten", "version that archived them first")
	r.key("esc")
	r.key("up", "enter")
	r.expect("Job job_1")
	r.refuse("What the re-run left", "Not judged")
}
