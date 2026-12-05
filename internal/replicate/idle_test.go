// SPDX-License-Identifier: Apache-2.0

package replicate

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// countingQueue counts the claims a worker makes.
type countingQueue struct {
	Queue
	claims atomic.Int64
}

func (q *countingQueue) ClaimReplicaSeries(ctx context.Context, owner string, now time.Time, lease time.Duration, limit int) ([]tenant.ReplicaClaim, error) {
	q.claims.Add(1)
	return q.Queue.ClaimReplicaSeries(ctx, owner, now, lease, limit)
}

// TestIdleWorkerBacksOff guards the files a tenant with nothing to copy
// holds open: a worker whose claims find nothing waits twice as long after
// each, so it leaves the tenant's database alone long enough for its idle
// connections to close, where waiting Idle each time would keep them; a
// Wake still makes it claim at once.
func TestIdleWorkerBacksOff(t *testing.T) {
	f := newFixture(t)
	q := &countingQueue{Queue: f.p}
	cfg := f.config()
	cfg.Queue = q
	const idle = 4 * time.Millisecond
	cfg.Idle = idle
	w := f.worker(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.Run(ctx)
	}()
	// Waits of 4, 8, 16, 32, 64, 128 and 256 ms: about 8 claims in half a
	// second, where a fixed wait of 4 ms would make over a hundred.
	time.Sleep(500 * time.Millisecond)
	n := q.claims.Load()
	if n < 3 || n > 12 {
		cancel()
		<-done
		t.Fatalf("%d claims in half a second by an idle worker, want about 8: its wait doubles", n)
	}
	w.Wake()
	deadline := time.Now().Add(5 * time.Second)
	for q.claims.Load() == n {
		if time.Now().After(deadline) {
			t.Fatal("a Wake did not make the idle worker claim")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}
