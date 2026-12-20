// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestReplicaAndCareJobsAreNamed guards the KIND and what it acts on of "job list":
// a repair, a copy to a replica and a disposal were once listed as "send"
// with nothing beside it.
func TestReplicaAndCareJobsAreNamed(t *testing.T) {
	for _, c := range []struct {
		job      *v1.Job
		by, what string
	}{
		{&v1.Job{Kind: &v1.Job_Replicate{Replicate: &v1.ReplicateJob{Primary: "main", Replica: "rep"}}}, "replicate", "main to rep"},
		{&v1.Job{Kind: &v1.Job_Repair{Repair: &v1.RepairJob{Storage: "main"}}}, "repair", "storage main"},
		{&v1.Job{Kind: &v1.Job_Dispose{Dispose: &v1.DisposeJob{Rule: "old"}}}, "dispose", "rule old"},
		{&v1.Job{Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: "pacs", Studies: 2}}}, "retrieve pacs", "2 studies"},
		{&v1.Job{Kind: &v1.Job_Rejection{Rejection: &v1.RejectionJob{RejectionId: "rej1"}}}, "rejection", "note rej1"},
		{&v1.Job{Kind: &v1.Job_Transfer{Transfer: &v1.TransferJob{}}}, "transfer", "another tenant"},
		{&v1.Job{}, "other", "-"},
	} {
		if by, what := jobKindText(c.job); by != c.by || what != c.what {
			t.Errorf("jobKindText = %q, %q, want %q, %q", by, what, c.by, c.what)
		}
	}
}
