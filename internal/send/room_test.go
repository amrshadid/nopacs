// SPDX-License-Identifier: Apache-2.0

package send

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAWorkerRefusedAnAssociationLooksOnceOneEnds guards a job made while the
// associations open are at their bound: the sender's worker, refused one,
// takes the job as soon as an association ends. Taken for a worker that found
// no work, it waited its poll's time instead, and the job stayed queued with
// nothing sending.
func TestAWorkerRefusedAnAssociationLooksOnceOneEnds(t *testing.T) {
	for _, bound := range []string{"tenant", "installation"} {
		t.Run(bound, func(t *testing.T) {
			f := newFixture(t)
			addr := startPeer(t, &dimsePeer{})
			f.archive("stu-1", seriesFiles{"mr", generated(t, 2, 256)})
			f.addDIMSE("peer", addr)
			cfg := f.config()
			// Longer than the test waits: only the association's end may wake
			// the worker.
			cfg.PollInterval = 5 * time.Minute
			s := f.start(cfg)
			limit := s.inst
			if bound == "tenant" {
				waitFor(t, 30*time.Second, "the tenant's run", func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					run := s.tenants["lab"]
					if run == nil || run.pipeline() == nil {
						return false
					}
					limit = run.limit
					return true
				})
			}
			taken := 0
			waitFor(t, 30*time.Second, "every association's taking", func() bool {
				for limit.take() {
					taken++
				}
				limit.mu.Lock()
				defer limit.mu.Unlock()
				return taken > 0 && limit.used >= limit.max && taken == limit.used
			})
			job := f.createJob("peer", "stu-1")
			s.Poke("lab")
			waitFor(t, 30*time.Second, "a worker's refusal", func() bool {
				limit.mu.Lock()
				defer limit.mu.Unlock()
				return limit.room != nil
			})
			if j, err := f.p.Job(f.ctx, job.ID); err != nil || j.State != tenant.JobQueued {
				t.Fatalf("with every association taken the job is %s, %v; want it queued", j.State, err)
			}
			for range taken {
				limit.give()
			}
			// No supervisor is named: the wait would wake the workers itself.
			f.waitJob(nil, job.ID, 30*time.Second, func(j tenant.Job) bool { return j.State == tenant.JobDone })
		})
	}
}
