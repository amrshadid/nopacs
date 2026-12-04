// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestCreateRebuildFromStorage guards a compare that names the one storage
// its shadow is built from: an operator makes it for a storage the tenant
// has, its audit entry naming the mode and the storage; the job answers and
// reads back with from_storage; a second rebuild while it is queued is a
// failed precondition.
func TestCreateRebuildFromStorage(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	compare := func(from string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_Rebuild{Rebuild: &v1.RebuildJob{
				Mode: v1.RebuildJobMode_REBUILD_JOB_MODE_COMPARE, FromStorage: from}}})
		}
	}
	var id string
	f.run(t, []tcase{
		{name: "a storage the tenant lacks", as: f.lab1Operator, call: compare("other"), code: connect.CodeFailedPrecondition, msg: "storage"},
		{name: "a compare from main", as: f.lab1Operator, call: compare("main"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"kind": "rebuild", "mode": "compare", "storage": "main"}},
			check: func(t *testing.T, o outcome) {
				j := o.res.(*v1.CreateJobResponse).GetJob()
				id = j.GetId()
				if j.GetRebuild().GetFromStorage() != "main" || j.GetRebuild().GetMode() != v1.RebuildJobMode_REBUILD_JOB_MODE_COMPARE {
					t.Errorf("the compare made reads %+v", j.GetRebuild())
				}
			}},
		{name: "a second rebuild while it is queued", as: f.lab1Operator, call: compare(""), code: connect.CodeFailedPrecondition},
	})
	got := mustCall[*v1.GetJobResponse](t, "get the compare", call(f.as(f.lab1Reader).jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: id}))
	if got.GetJob().GetRebuild().GetFromStorage() != "main" {
		t.Errorf("the compare read back is %+v, want it from main", got.GetJob().GetRebuild())
	}
}
