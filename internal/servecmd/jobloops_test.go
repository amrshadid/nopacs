// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestEachJobLoopWorksItsOwnKind guards the kind each loop of the server
// asks the jobs for: with a change of topics by search, a coverage job and a
// batch delete not ended together, each loop takes its own job to its end.
// A loop that named another kind would never work its job.
func TestEachJobLoopWorksItsOwnKind(t *testing.T) {
	r := newWorkRig(t)
	r.start()
	r.accept(r.pipeline(), workStudy...)
	r.waitFor("the reception to be archived", time.Minute, func() bool { return r.archived(1) })
	// The loops r.start began look for the same jobs, and on a slow machine
	// one of them takes a job before the loop under test does.
	stop, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	if err := r.w.Stop(stop); err != nil {
		t.Fatal(err)
	}
	r.w.setEngines(retentionEngines(t, r))

	series, err := r.db.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 10})
	if err != nil || len(series.Items) == 0 {
		t.Fatalf("the series archived: %v", err)
	}
	target := tenant.CorrectionTarget{Patient: series.Items[0].PatientLabel}
	now := time.Now()
	preview, err := r.db.PreviewDeleteBatch(r.ctx, []tenant.CorrectionTarget{target}, "consent withdrawn", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.ChangeTopicsBySearch(r.ctx, tenant.TopicsBatchQueue{ID: "tb-1", By: tenant.TopicLocalOwner,
		TopicsBatch: tenant.TopicsBatch{Level: tenant.TopicStudy, Add: []string{"cohort"}, Now: now}}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.QueueDeidCoverage(r.ctx, tenant.DeidCoverageQueue{ID: "dc-1", Now: now}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, made, err := r.db.QueueDeleteBatch(r.ctx, tenant.DeleteBatchQueue{ID: "db-1", Targets: []tenant.CorrectionTarget{target},
		Reason: "consent withdrawn", Confirm: preview.Confirm, Max: tenant.MaxDeleteBatchTargets, Now: now},
		r.audit(), nil); err != nil || !made {
		t.Fatalf("QueueDeleteBatch: made %v, %v", made, err)
	}

	log := slog.New(slog.DiscardHandler)
	for _, c := range []struct {
		id   string
		once func(context.Context) (bool, error)
	}{
		{"tb-1", (&tenantTopicBatches{w: r.w, name: "lab", st: r.db, log: log}).once},
		{"dc-1", (&tenantDeidCoverages{w: r.w, name: "lab", st: r.db, log: log}).once},
		{"db-1", (&tenantBatches{w: r.w, name: "lab", st: r.db, base: r.db, log: log}).once},
	} {
		busy, err := c.once(r.ctx)
		if err != nil || !busy {
			t.Errorf("the loop of job %s: busy %v, %v; want its job found", c.id, busy, err)
		}
		j, err := r.db.Job(r.ctx, c.id)
		if err != nil || j.State != tenant.JobDone {
			t.Errorf("job %s is %s (%v), want done", c.id, j.State, err)
		}
	}
}
