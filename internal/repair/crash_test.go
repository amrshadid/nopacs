// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package repair

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCrashRepairChild is the body of the process the crash test stops: it
// opens the tenant the parent made and runs the repair job queued there once,
// ending at the step named by the environment. Run alone it does nothing.
func TestCrashRepairChild(t *testing.T) {
	d, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashRepair starts")
	}
	f := reopenFixture(t, d)
	if _, err := f.runner(f.config()).Run(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// TestCrashRepair guards the repair of a missing object against a server that
// dies at each of its durable steps (the repair recorded; the object put; the
// repair ended): after a restart, once the dead claim's lease runs out, the
// job finishes without a second put of what was put, the object on the
// primary reads byte for byte as archived, its finding is cleared by the job
// and its instance unmarked, and the replica's copy was never touched. It
// fails when a crash point is removed, because the child then ends normally
// instead of with the interruption status.
func TestCrashRepair(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for _, step := range []string{"recorded", "put", "completed"} {
		t.Run(step, func(t *testing.T) {
			d := t.TempDir()
			f := newFixtureIn(t, d, synthetic(3, 4096))
			f.remove(f.primary.Store, f.keys[0])
			fd := f.find(0)
			job := f.manual(fd.ID)
			f.create(job)
			replicaSum := func() tenant.SHA256 {
				_, sum, ok := f.measure(f.replica.Store, f.keys[0])
				if !ok {
					t.Fatal("the replica lacks the object")
				}
				return sum
			}
			before := replicaSum()
			testkit.Crash(t, "TestCrashRepairChild", "repair:object:"+step, d)
			if got := f.job(job.ID); got.State == tenant.JobDone {
				t.Fatalf("the job reads done after a stop with its walk unfinished")
			}
			// The dead run's hold of the series stands until its lease and
			// the grace after it (tenant.RepairHoldGrace) have run out.
			f.clock.Add(10 * time.Minute)
			cfg := f.config()
			cfg.Owner = "repair-restarted"
			res, err := f.runner(cfg).Run(f.ctx)
			if err != nil || !res.Done {
				t.Fatalf("the run after the restart answered %+v, %v; want done", res, err)
			}
			f.wantGood(0)
			f.wantCleared(fd.ID, job.ID, 0)
			if got := f.job(job.ID); got.State != tenant.JobDone {
				t.Errorf("the job reads %s after the restart, want done", got.State)
			}
			if reps := f.repairsOf(fd.ID); len(reps) != 1 || !reps[0].Done() {
				t.Errorf("the repairs of the finding are %+v; want one, ended", reps)
			}
			if replicaSum() != before {
				t.Error("the replica's object changed")
			}
		})
	}
}
