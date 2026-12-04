// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPassHandsALeftRelabelToTheBackgroundOnce guards the pass's hand-off
// of a relabel a cut left prepared: while the tenant's work lock is held (a
// slow copy) the pass returns at once however often it runs, queues the
// relabel once, and the relabel is committed once the lock is let go.
func TestPassHandsALeftRelabelToTheBackgroundOnce(t *testing.T) {
	r := newRig(t, false)
	r.archive(crashFiles...)
	patient := r.seriesWith(2).PatientLabel
	es := r.engines(24*time.Hour, 24*time.Hour, nil)
	r.use(es) // returns once the tenant's first Recover has succeeded.
	es.mu.Lock()
	run := es.runs["lab"]
	es.mu.Unlock()
	e := r.engine()
	e.SetCrashAt(crashAt("prepared"))
	c, err := e.Relabel(r.ctx, RelabelRequest{Target: tenant.CorrectionTarget{Patient: patient}, ToLabel: "renamed-1",
		Reason: "wrong patient id", Audit: r.audit()})
	if err == nil {
		t.Fatal("the relabel was not cut")
	}
	run.work.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 3 {
			es.abandonLeft("lab", run)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass did not return while the work lock was held")
	}
	es.mu.Lock()
	queued := len(run.continuing)
	es.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d relabels queued after three passes, want 1", queued)
	}
	if got := r.state(c.ID); got.State != record.StatePrepared {
		t.Fatalf("the relabel is %s while the work lock is held, want prepared", got.State)
	}
	run.work.Unlock()
	r.waitState(c.ID, record.StateCommitted)
	deadline := time.Now().Add(10 * time.Second)
	for {
		es.mu.Lock()
		left := len(run.continuing)
		es.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hand-off was not cleared once the relabel ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPassTakesUpARelabelACutLeftPrepared guards a relabel whose request
// was cut after its prepare committed (so no copy was ever queued for it):
// the pass of a running server takes it up like the start's Recover does,
// where it would stay prepared, holding its series, until the next restart.
func TestPassTakesUpARelabelACutLeftPrepared(t *testing.T) {
	r := newRig(t, false)
	r.archive(crashFiles...)
	patient := r.seriesWith(2).PatientLabel
	es := r.engines(50*time.Millisecond, 24*time.Hour, nil)
	if err := es.Start(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.use(es) // returns once the tenant's first Recover has succeeded.
	e := r.engine()
	e.SetCrashAt(crashAt("prepared"))
	c, err := e.Relabel(r.ctx, RelabelRequest{Target: tenant.CorrectionTarget{Patient: patient}, ToLabel: "renamed-1",
		Reason: "wrong patient id", Audit: r.audit()})
	if err == nil {
		t.Fatal("the relabel was not cut")
	}
	if got := r.state(c.ID); got.State != record.StatePrepared {
		t.Fatalf("the cut relabel is %s, want prepared", got.State)
	}
	got := r.waitState(c.ID, record.StateCommitted)
	if got.Kind != record.KindRelabel {
		t.Fatalf("the correction is a %s", got.Kind)
	}
	for _, s := range r.seriesList() {
		if s.PatientLabel == patient {
			t.Fatalf("a series is still under %s after the pass took the relabel up", patient)
		}
	}
}
