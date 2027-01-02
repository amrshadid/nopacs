// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testJobsHideUnmaskedTopics guards the job list's filter that leaves out
// the changes of topics by search an unmasked key made: with it, pages are
// cut from the jobs that remain, so every page but the last is full and no
// token leads to an empty page; without it every job is listed.
func testJobsHideUnmaskedTopics(e *cenv) {
	e.topicSetup()
	e.queueCoverage("cov-1", 10)
	e.runCoverage("cov-1", 11, []tenant.CoverageElement{coverageElement(0)})
	b := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`topic == "trial-x"`), Add: []string{"seen"}, Now: at(20)}
	_, err := e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-u", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch unmasked", err)
	e.runTopicsBatch("tb-u", 10)
	e.queueCoverage("cov-2", 30)
	b.Masked, b.Add, b.Now = true, []string{"masked-seen"}, at(40)
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-m", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch masked", err)

	list := func(f tenant.JobFilter, size int) (pages [][]string) {
		cursor := ""
		for range 10 {
			jobs, next, err := e.p.ListJobs(e.ctx, f, master.Page{Cursor: cursor, Limit: size})
			e.ok("ListJobs", err)
			var ids []string
			for _, j := range jobs {
				ids = append(ids, j.ID)
			}
			pages = append(pages, ids)
			if next == "" {
				return pages
			}
			cursor = next
		}
		e.Fatalf("ListJobs did not end in 10 pages")
		return nil
	}
	pages := list(tenant.JobFilter{HideUnmaskedTopicsBatch: true}, 2)
	want := [][]string{{"tb-m", "cov-2"}, {"cov-1"}}
	if len(pages) != 2 || !slices.Equal(pages[0], want[0]) || !slices.Equal(pages[1], want[1]) {
		e.Errorf("with the filter, pages of 2 are %v, want %v: full pages, the unmasked job absent", pages, want)
	}
	// A count is of the jobs the same filter lists, and of no other.
	for _, f := range []tenant.JobFilter{{}, {HideUnmaskedTopicsBatch: true}, {InProgress: true}, {InProgress: true, HideUnmaskedTopicsBatch: true},
		{Kinds: []tenant.JobKind{tenant.JobDeidCoverage}}, {States: []tenant.JobState{tenant.JobQueued, tenant.JobDone}},
		{InProgress: true, States: []tenant.JobState{tenant.JobDone}}} {
		jobs, _, err := e.p.ListJobs(e.ctx, f, master.Page{Limit: 100})
		e.ok("ListJobs", err)
		var listed []tenant.JobStateCount
		for _, s := range tenant.JobStates() {
			n := int64(0)
			for _, j := range jobs {
				if j.State == s {
					n++
				}
			}
			if n > 0 {
				listed = append(listed, tenant.JobStateCount{State: s, Jobs: n})
			}
		}
		counted, err := e.p.CountJobs(e.ctx, f)
		e.ok("CountJobs", err)
		if !slices.Equal(counted, listed) {
			e.Errorf("the jobs %+v keeps are counted as %v, want %v as they are listed", f, counted, listed)
		}
	}
	all := list(tenant.JobFilter{}, 2)
	if len(all) != 2 || !slices.Equal(all[1], []string{"tb-u", "cov-1"}) {
		e.Errorf("without the filter, pages of 2 are %v, want every job, tb-u among them", all)
	}
}
