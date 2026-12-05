// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package replicate

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCrashReplicaCopyChild is the body of the process the crash test stops:
// it opens the tenant the parent made and works the replica's queue once,
// ending at the step named by the environment. Run alone it does nothing.
func TestCrashReplicaCopyChild(t *testing.T) {
	d, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashReplicaCopy starts")
	}
	f := openFixture(t, d, false)
	w := f.worker(f.config())
	if _, err := w.RunOnce(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// TestCrashReplicaCopy guards the copy of a series to a replica against a
// server that dies at each of its durable steps (every object copied; the
// manifest put last; the row ended): after a restart, once the dead claim's
// lease runs out, a worker finishes the series in step with every key of the
// primary on the replica with the same bytes, and nothing on the replica the
// primary does not hold. It fails when a crash point is removed, because the
// child then ends normally instead of with the interruption status.
func TestCrashReplicaCopy(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for _, step := range []string{"objects", "manifest", "ended"} {
		t.Run(step, func(t *testing.T) {
			d := t.TempDir()
			f := openFixture(t, d, true)
			f.archive(1, "ser-a", synthetic(1, 1, 4, 1000))
			f.attach()
			testkit.Crash(t, "TestCrashReplicaCopyChild", "replica:copy:"+step, d)
			row := f.row("ser-a")
			switch step {
			case "ended":
				if row.State != tenant.ReplicaInStep {
					t.Fatalf("the row is %+v after a stop once it was ended, want in step", row)
				}
			default:
				if row.State != tenant.ReplicaCopying {
					t.Fatalf("the row is %+v after a stop before it ended, want copying under the dead claim's lease", row)
				}
			}
			f.clock.Add(2 * DefaultLease)
			cfg := f.config()
			cfg.Owner = "replicator-restarted"
			f.runOnce(f.worker(cfg))
			if r := f.row("ser-a"); r.State != tenant.ReplicaInStep {
				t.Fatalf("the row is %+v after the restart, want in step", r)
			}
			f.wantSameTrees()
		})
	}
}
