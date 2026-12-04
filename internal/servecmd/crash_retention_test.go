// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package servecmd

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// crashRetention returns a retention over the rig whose clock is three days
// ahead, with the corrections engines set and the holds found on storage
// adopted, as the first check after a start leaves it.
func crashRetention(t *testing.T, r *workRig) *tenantRetention {
	t.Helper()
	r.w.setEngines(retentionEngines(t, r))
	r.w.now = func() time.Time { return time.Now().Add(72 * time.Hour) }
	ret := &tenantRetention{w: r.w, name: "lab", st: r.db, log: r.w.log}
	if owed, mark, err := ret.adopted.Owed(r.ctx, r.db); err != nil || !owed {
		t.Fatalf("holds owed %v, %v; want them owed after a start", owed, err)
	} else if err := ret.adoptHolds(r.ctx); err != nil {
		t.Fatal(err)
	} else {
		ret.adopted.Done(mark)
	}
	return ret
}

// TestCrashRetentionDisposeChild is the body of the process the crash test
// stops: it opens the tenant the parent made, works the one dispose job the
// parent queued and ends at the step named by the environment. Run alone it
// does nothing.
func TestCrashRetentionDisposeChild(t *testing.T) {
	d, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashRetentionDispose starts")
	}
	r := newWorkRigIn(t, d, false)
	ret := crashRetention(t, r)
	jobs := disposeJobs(t, r)
	if len(jobs) != 1 {
		t.Fatalf("the tenant holds %d dispose jobs, want the one the parent queued", len(jobs))
	}
	if err := ret.workDisposal(r.ctx, r.w.engines.Load(), jobs[0].Job.ID); err != nil {
		t.Fatal(err)
	}
}

// TestCrashRetentionDispose guards a retention disposal against a server
// that dies at each of its durable steps: after the study's delete commits
// and before its outcome is recorded, after the outcome and before the job
// ends, and after the job ends. A restart works the job again: the study is
// deleted exactly once, never a second delete correction, its outcome is
// recorded once (a study found already deleted is skipped as deleted), the
// job ends, the delete's records are on the storage, and the catalog serves
// none of the study. It fails when a crash point is removed, because the
// child then ends normally instead of with the interruption status.
func TestCrashRetentionDispose(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for _, step := range []string{"deleted", "recorded", "ended"} {
		t.Run(step, func(t *testing.T) {
			d := t.TempDir()
			r := newWorkRigIn(t, d, true)
			p := r.pipeline()
			r.accept(p, workStudy...)
			r.waitFor("the study to be archived", time.Minute, func() bool { return r.archived(1) })
			for name, value := range map[string]string{"retention.shorten-notice": "1d", "retention.max-clock-step": "30d"} {
				if err := r.db.SetSetting(r.ctx, name, value, r.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.db.CreateRetentionRule(r.ctx, tenant.RetentionRule{Name: "trial7", DisposeAfter: tenant.RetentionPeriod{Days: 1},
				Action: tenant.RetentionDelete}, tenant.RetentionChange{Now: time.Now(), Notice: 24 * time.Hour}, r.audit(), nil); err != nil {
				t.Fatal(err)
			}
			// The pass queues the dispose job; it is not worked here, so the
			// child's disposal is the first.
			now := time.Now().Add(72 * time.Hour)
			r.w.now = func() time.Time { return now }
			if err := (&tenantRetention{w: r.w, name: "lab", st: r.db, log: r.w.log}).pass(r.ctx, now); err != nil {
				t.Fatalf("the pass: %v", err)
			}
			queued := disposeJobs(t, r)
			if len(queued) != 1 || len(queued[0].Studies) != 1 || queued[0].Studies[0].Outcome != tenant.DisposePending {
				t.Fatalf("the pass queued %+v, want one job listing the one study with no outcome", queued)
			}
			testkit.Crash(t, "TestCrashRetentionDisposeChild", "retention:dispose:"+step, d)

			// After the stop, as the database holds it.
			stopped := disposeJobs(t, r)[0]
			wantOutcome, wantState := tenant.DisposePending, tenant.JobRunning
			switch step {
			case "recorded":
				wantOutcome = tenant.DisposeDeleted
			case "ended":
				wantOutcome, wantState = tenant.DisposeDeleted, tenant.JobDone
			}
			if got := stopped.Studies[0].Outcome; got != wantOutcome || (step == "ended") != stopped.Job.State.Ended() {
				t.Fatalf("after the stop the job is %s and the study's outcome %q; want outcome %q and state %s", stopped.Job.State,
					got, wantOutcome, wantState)
			}
			if cs := deleteCorrections(t, r); len(cs) != 1 || cs[0].State != record.StateCommitted {
				t.Fatalf("after the stop the delete corrections are %+v, want the one committed", cs)
			}

			// A restart: the same stores opened again, the worker run again.
			r2 := newWorkRigIn(t, d, false)
			ret := crashRetention(t, r2)
			if err := ret.workDisposals(r2.ctx, r2.w.engines.Load()); err != nil {
				t.Fatalf("the worker after the restart: %v", err)
			}
			final := disposeJobs(t, r2)
			if len(final) != 1 || final[0].Job.State != tenant.JobDone || len(final[0].Studies) != 1 {
				t.Fatalf("after the restart the dispose jobs are %+v, want the one done", final)
			}
			s := final[0].Studies[0]
			cs := deleteCorrections(t, r2)
			if len(cs) != 1 || cs[0].State != record.StateCommitted || cs[0].Origin != tenant.OriginRetention || cs[0].RetentionRule != "trial7" {
				t.Fatalf("after the restart the delete corrections are %+v, want exactly the one retention delete", cs)
			}
			switch {
			case step == "deleted" && s.Outcome != tenant.DisposeSkippedDeleted:
				t.Errorf("the study's outcome is %q, want it found already deleted and skipped as such", s.Outcome)
			case step != "deleted" && (s.Outcome != tenant.DisposeDeleted || s.Correction != cs[0].ID):
				t.Errorf("the study's outcome is %q with correction %q, want deleted by %s", s.Outcome, s.Correction, cs[0].ID)
			}
			// Nothing leaves a storage without the delete's record there.
			if f := r2.files("main", "meta/.corrections/"+cs[0].ID); len(f) != 1 {
				t.Errorf("the delete's records on main are %v, want one", f)
			}
			series, err := r2.db.ListSeries(r2.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
			if err != nil || len(series.Items) != 0 {
				t.Errorf("the catalog serves %d series after the delete (%v), want none", len(series.Items), err)
			}
		})
	}
}

// deleteCorrections returns every delete correction of the rig's tenant.
func deleteCorrections(t *testing.T, r *workRig) []tenant.Correction {
	t.Helper()
	cs, _, err := r.db.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindDelete}}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return cs
}
