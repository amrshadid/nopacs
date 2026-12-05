// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestPausedJobSaysWhatTheCallerMayDoWithIt guards a paused job's screen: it
// says which of resume and cancel this caller has, so an operator who cannot
// resume a paused batch delete (an administrator's) is told so and pointed at
// cancel, and one who can resume a paused send is pointed at both.
func TestPausedJobSaysWhatTheCallerMayDoWithIt(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.AddJob("t000", &v1.Job{Id: "job_8", State: v1.JobState_JOB_STATE_RUNNING, Paused: true, CreateTime: timestamp(-1), StateTime: timestamp(-1),
			Kind: &v1.Job_DeleteBatch{DeleteBatch: &v1.DeleteBatchJob{Reason: "consent withdrawn", Targets: 3}}, Counts: &v1.JobCounts{Series: 3, Listed: true}})
		f.AddJob("t000", &v1.Job{Id: "job_9", State: v1.JobState_JOB_STATE_RUNNING, Paused: true, CreateTime: timestamp(-2), StateTime: timestamp(-2),
			Kind: &v1.Job_Send{Send: &v1.SendJob{}}, Counts: &v1.JobCounts{Series: 3, Listed: true}})
	}
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, setup)
	r.key("w", "enter")
	r.expect("Job job_8", "only an administrator resumes a batch delete;", "choose cancel to stop it")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, setup)
	r.key("w", "enter")
	r.expect("Job job_8", "choose resume to go on, or", "cancel to stop it")
}
