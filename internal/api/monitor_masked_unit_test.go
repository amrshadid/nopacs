// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"
	"testing"
)

// TestAMaskedStreamKeepsABoundedNumberOfJobs guards the memory of a masked
// key's watch, which can stay open for weeks: the judgments it keeps of the
// jobs it met never pass maxJobsKnown, the two maps are dropped together,
// and a job judged again is kept.
func TestAMaskedStreamKeepsABoundedNumberOfJobs(t *testing.T) {
	m := &maskedTenant{jobs: map[string]bool{}, own: map[string]bool{}, keep: map[string]bool{}}
	for i := range 3 * maxJobsKnown {
		m.rememberJob("job"+strconv.Itoa(i), i%2 == 0, i%3 == 0)
		if len(m.jobs) > maxJobsKnown || len(m.own) != len(m.jobs) {
			t.Fatalf("after %d jobs: %d judged, %d with counts known, want at most %d and the same", i+1, len(m.jobs), len(m.own), maxJobsKnown)
		}
	}
	last := "job" + strconv.Itoa(3*maxJobsKnown-1)
	if hidden, ok := m.jobs[last]; !ok || hidden {
		t.Fatalf("the last job's judgment: %v %v, want kept and shown", hidden, ok)
	}
	// A job met again within the bound is updated in place, nothing dropped.
	n := len(m.jobs)
	m.rememberJob(last, true, false)
	if len(m.jobs) != n || !m.jobs[last] {
		t.Fatalf("a job judged again: %d kept (was %d), hidden %v", len(m.jobs), n, m.jobs[last])
	}
}
