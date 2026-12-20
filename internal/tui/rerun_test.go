// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// listedJobs are the jobs the fake holds for t000.
func listedJobs(t *testing.T, r *rig) []*v1.Job {
	t.Helper()
	res, err := r.m.c.client.Jobs.ListJobs(context.Background(), &v1.ListJobsRequest{Tenant: "t000"})
	if err != nil {
		t.Fatal(err)
	}
	return res.GetJobs()
}

// TestRerunIsPreviewedThenRunWithAReason guards the re-run: the profile and
// its version are picked, a summary of what the job reads comes first, a run
// is refused until a preview job was queued from that screen, and the run asks
// for a reason and the tenant's name typed before it sends the same fields the
// command sends.
func TestRerunIsPreviewedThenRunWithAReason(t *testing.T) {
	r := newRig(t, 120, 40, templateSetup)
	withResearch(t, r)
	r.key("enter", "enter", "p", "r", "tab", "tab", "enter")
	r.typeText("1")
	r.key("enter", "enter")
	r.expect("Re-run research", "What it reads")
	if n := len(listedJobs(t, r)); n != 0 {
		t.Fatalf("a job was made by the summary: %d", n)
	}
	// A run before a preview is refused and makes no job.
	r.key("r")
	r.expect("preview first")
	if n := len(listedJobs(t, r)); n != 0 {
		t.Fatalf("a run was made before any preview: %d", n)
	}
	r.key("p")
	r.expect("re-run preview job job_1 queued")
	jobs := listedJobs(t, r)
	if len(jobs) != 1 || jobs[0].GetDeid().GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW || jobs[0].GetDeid().GetProfile() != "research" || jobs[0].GetDeid().GetReason() != "" {
		t.Fatalf("the preview job made: %v", jobs)
	}
	// The run needs the tenant typed and a reason.
	r.key("r")
	r.expect("Run research@")
	r.key("enter", "enter")
	r.expect("not done: type t000 exactly")
	if len(listedJobs(t, r)) != 1 {
		t.Fatal("a run was sent with the tenant not typed")
	}
	r.key("up")
	r.typeText("t000")
	r.key("tab")
	r.key("enter")
	r.expect("say why the profile is re-run")
	r.typeText("the site now removes KVP")
	r.key("enter")
	r.expect("Job job_2", "re-run job job_2 queued")
	got := listedJobs(t, r)
	if len(got) != 2 || got[1].GetDeid().GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN || got[1].GetDeid().GetReason() != "the site now removes KVP" || got[1].GetDeid().GetProfile() != "research" {
		t.Fatalf("the run made: %v", got)
	}
}

// TestRerunIsOfferedToAnAdminWhoIsNotMasked guards the role of the re-run key
// of the profile list: an operator is offered the trial keys and not the
// re-run; an admin is offered all; a masked admin is not offered it.
func TestRerunIsOfferedToAnAdminWhoIsNotMasked(t *testing.T) {
	open := func(role v1.Role, masked bool) *rig {
		setup := deidSetup
		if masked {
			setup = maskedKeySetup(deidSetup)
		}
		grant := keyGrant{tenant: "t000", role: role}
		if masked {
			grant = keyGrant{role: role}
		}
		r := openKeyTenant(t, []keyGrant{grant}, setup)
		r.key("p")
		r.expect("Profiles of t000")
		helpOf(r, "Profiles of t000")
		return r
	}
	r := open(v1.Role_ROLE_OPERATOR, false)
	r.expect("try it on a sample", "explain a file by it", "compare two versions")
	r.refuse("re-run")
	r = open(v1.Role_ROLE_ADMIN, false)
	r.expect("try it on a sample", "re-run on archived data")
	r = open(v1.Role_ROLE_ADMIN, true)
	r.expect("try it on a sample")
	r.refuse("re-run")
}
