// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskJobsInProgress replaces, for a masked key, the counts of a tenant's
// jobs in progress in ts with those of the jobs it may read: a change of
// topics by search an unmasked key made is no job for it (jobHidden), so a
// count that held it would tell it the job exists. The jobs are counted
// from the job list as that key's ListJobs reads it
// (tenant.JobFilter.HideUnmaskedTopicsBatch), page after page, a read
// after the status's snapshot rather than in it. A list that fails, or
// does not end in maxWholeListPages pages, leaves the counts out, as a
// status leaves out any part it cannot read: the rule fails closed. A
// snapshot with no job in progress has nothing to hide and is kept as it
// is, with no read.
func (c *core) maskJobsInProgress(ctx context.Context, st tenant.Store, ts *v1.TenantStatus) {
	if ts.GetCounts() == nil || len(ts.Counts.JobsInProgress) == 0 {
		return
	}
	ts.Counts.JobsInProgress = nil
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return
	}
	counts := map[tenant.JobState]int64{}
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxWholeListPages {
			return
		}
		jobs, next, err := p.ListJobs(ctx, tenant.JobFilter{InProgress: true, HideUnmaskedTopicsBatch: true}, page)
		if err != nil {
			return
		}
		for _, j := range jobs {
			counts[j.State]++
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	for _, s := range tenant.JobStates() {
		if n := counts[s]; n > 0 {
			ts.Counts.JobsInProgress = append(ts.Counts.JobsInProgress,
				&v1.JobStateCount{State: enumOf[v1.JobState](v1.JobState_value, "JOB_STATE_", string(s)), Jobs: n})
		}
	}
}
