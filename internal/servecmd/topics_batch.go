// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// topicsBatchInterval is how often a tenant's changes of topics by search
// not ended are looked for: a job queued starts within it, and one a
// restart left goes on within it from the place its row keeps.
const topicsBatchInterval = 5 * time.Second

// tenantTopicBatches runs one tenant's changes of topics by search: each job
// not ended is stepped page by page (tenant.TopicBatches.RunTopicsBatch)
// until it ends, so a restart goes on after the last page written.
type tenantTopicBatches struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced.
	st  tenantDB
	log *slog.Logger
	// wake rings when a job is made or resumed (tenantWork.WakeJobs).
	wake *bell
}

// run works the changes every topicsBatchInterval while one is not ended,
// less often while none is (idleLoop), until ctx ends.
func (t *tenantTopicBatches) run(ctx context.Context) {
	idleLoop{first: topicsBatchInterval, max: maxJobPoll, wake: t.wake}.run(ctx, t.once, func(err error) {
		t.log.Warn("topics by search: a pass could not finish; it goes on at the next", "kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	})
}

// once takes every change of topics by search not ended to its end, and
// reports whether there was one.
func (t *tenantTopicBatches) once(ctx context.Context) (bool, error) {
	var errs []error
	busy := false
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		jobs, next, err := t.st.ListJobs(ctx, tenant.JobFilter{InProgress: true, Kinds: []tenant.JobKind{tenant.JobTopicsBatch}}, page)
		if err != nil {
			return busy, err
		}
		for _, j := range jobs {
			busy = true
			errs = append(errs, t.work(ctx, j.ID))
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	return busy, errors.Join(errs...)
}

// work steps one job until it ends, ctx ends or a step fails; each step is
// one page written in one transaction, so stopping between two loses
// nothing.
func (t *tenantTopicBatches) work(ctx context.Context, id string) error {
	for ctx.Err() == nil {
		j, err := t.st.RunTopicsBatch(ctx, id, t.w.now())
		if err != nil {
			return err
		}
		if j.Job.State.Ended() {
			t.log.Info("topics by search: a change ended", "job", id, "state", string(j.Job.State))
			return nil
		}
	}
	return ctx.Err()
}
