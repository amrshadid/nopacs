// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/searchfill"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// searchBackfillAutomaticMethod is the audit method of the backfill of the
// instance rows the server queues by itself.
const searchBackfillAutomaticMethod = "search.backfill_automatic"

// searchFillInterval is how often a tenant's search backfill jobs not ended
// are looked for and taken as far as they go: a job made starts within it,
// and one a restart left goes on within it.
const searchFillInterval = 5 * time.Second

// tenantSearchFills runs one tenant's search backfill jobs: every
// searchFillInterval, each job not ended is taken from the place its row
// keeps (searchfill.Runner.Run), so a restart goes on after the last page
// written.
type tenantSearchFills struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced.
	st  tenantDB
	log *slog.Logger
	// wake rings when a job is made or resumed (tenantWork.WakeJobs).
	wake *bell
	// instanceRowsAsked is set once the instance rows were found ready or
	// their backfill was queued, so the server queues it at most once a
	// run: a backfill that failed stays a failed job to read, never one
	// queued again every pass.
	instanceRowsAsked bool
}

// run works the search backfills every searchFillInterval while a job is
// not ended, less often while none is (idleLoop), until ctx ends.
func (t *tenantSearchFills) run(ctx context.Context) {
	idleLoop{first: searchFillInterval, max: maxJobPoll, wake: t.wake}.run(ctx, t.once, func(err error) {
		t.log.Warn("search backfill: a pass could not finish; it goes on at the next", "kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	})
}

// once takes every search backfill job not ended as far as it goes, and
// reports whether there was one.
func (t *tenantSearchFills) once(ctx context.Context) (bool, error) {
	var errs []error
	busy, err := t.queueInstanceRows(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		jobs, next, err := t.st.ListJobs(ctx, tenant.JobFilter{InProgress: true, Kinds: []tenant.JobKind{tenant.JobSearchBackfill}}, page)
		if err != nil {
			return busy, err
		}
		for _, j := range jobs {
			busy = true
			errs = append(errs, t.work(ctx, j))
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	return busy, errors.Join(errs...)
}

// queueInstanceRows queues the backfill of the instance rows while they are
// still being built for the instances a tenant held before it kept them (a
// tenant archived by an earlier version, upgraded): until it runs, a search
// of instances is refused, and before, nothing but a person's "search
// backfill" queued it. It reports whether it queued one. A refusal for a
// reason that passes (a rebuild running, another backfill queued since) is
// tried again at the next pass.
func (t *tenantSearchFills) queueInstanceRows(ctx context.Context) (bool, error) {
	if t.instanceRowsAsked {
		return false, nil
	}
	s, err := t.st.SearchInstanceRows(ctx)
	if err != nil {
		return false, err
	}
	if s.Ready {
		t.instanceRowsAsked = true
		return false, nil
	}
	now := t.w.now().UTC().Truncate(time.Microsecond)
	id := randid.ID()
	_, err = t.st.QueueSearchBackfill(ctx, tenant.SearchBackfillQueue{ID: id, Field: search.InstanceRows, Now: now},
		serverAudit(t.name, searchBackfillAutomaticMethod, id, now), nil)
	switch {
	case fault.KindOf(err) == fault.Precondition:
		return false, nil
	case err != nil:
		return false, err
	}
	t.instanceRowsAsked = true
	t.log.Info("search backfill: the instance rows are being built for the instances already archived; a backfill was queued", "job", id)
	return true, nil
}

// work runs one pass of a search backfill job.
func (t *tenantSearchFills) work(ctx context.Context, j tenant.Job) error {
	w := t.w
	// The server's opener of storages, which opens beside what another
	// open cleaned up, and cleans up no unfinished upload of its own.
	opener := w.opener
	opener.StaleUploadAge = -1
	tenantID := func(ctx context.Context, name string) (string, error) { return w.tenantID(ctx, name) }
	runner, err := searchfill.New(searchfill.Config{
		Store: t.st,
		// Storages are opened for reading only: the job writes the tenant's
		// database, never a storage.
		Storages: func(context.Context) (searchfill.Storages, error) {
			return checkedread.NewStores(opener, tenantID, t.st, t.name), nil
		},
		HeaderLimit: w.values.HeaderLimit,
		Now:         w.now, Log: t.log,
	})
	if err != nil {
		return err
	}
	res, err := runner.Run(ctx, j.ID)
	if res.Ended {
		t.log.Info("search backfill: a backfill ended", "job", j.ID)
	}
	return err
}
