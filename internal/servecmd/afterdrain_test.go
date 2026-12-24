// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// orderRunner records, in steps, when it is started and stopped, and how
// long its stop was given.
type orderRunner struct {
	steps  *[]string
	budget time.Duration
}

// Start records the start.
func (o *orderRunner) Start(context.Context) error {
	*o.steps = append(*o.steps, "start")
	return nil
}

// Stop records the stop and its deadline.
func (o *orderRunner) Stop(ctx context.Context) error {
	*o.steps = append(*o.steps, "stop")
	if d, ok := ctx.Deadline(); ok {
		o.budget = time.Until(d)
	}
	return errors.New("still held")
}

// TestCorrectionsStopAfterTheDrainNotWithTheReception guards the order of
// the server's stop for the corrections' engines: started with the
// reception, they are not stopped with it (a request in flight still writes
// through their storages), but in the step after the drain, before the
// audit's last seal, within at most half of that step's time; a stop that
// fails still leaves the seal its turn.
func TestCorrectionsStopAfterTheDrainNotWithTheReception(t *testing.T) {
	var steps []string
	r := &orderRunner{steps: &steps}
	reception := runners{startOnly{r}}
	if err := reception.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := reception.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0] != "start" {
		t.Fatalf("with the reception: %v, want the start alone", steps)
	}
	after := stopThen(r, func(context.Context) error {
		steps = append(steps, "seal")
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*afterDrainStopShare)
	defer cancel()
	err := after(ctx)
	if len(steps) != 3 || steps[1] != "stop" || steps[2] != "seal" {
		t.Fatalf("after the drain: %v, want the stop then the seal", steps)
	}
	if err == nil {
		t.Error("the stop's failure was not answered")
	}
	if r.budget <= 0 || r.budget > afterDrainStopShare {
		t.Errorf("the stop was given %v, want at most %v", r.budget, afterDrainStopShare)
	}
}

// failingRunner is a runner whose stop fails, as one that did not end
// within its bound does.
type failingRunner struct{}

// Start does nothing.
func (failingRunner) Start(context.Context) error { return nil }

// Stop fails.
func (failingRunner) Stop(context.Context) error {
	return errors.New("the stop did not end within its bound")
}

// TestNoteStopNotesAFailedStop guards what keeps a server's storages'
// liveness records running when a step of its stop failed: noteStop sets
// its flag on a stop that returned an error, and not on one that ended.
func TestNoteStopNotesAFailedStop(t *testing.T) {
	failed := &atomic.Bool{}
	if err := (noteStop{r: runners{}, failed: failed}).Stop(context.Background()); err != nil || failed.Load() {
		t.Fatalf("a stop that ended: %v, noted failed %v", err, failed.Load())
	}
	if err := (noteStop{r: failingRunner{}, failed: failed}).Stop(context.Background()); err == nil || !failed.Load() {
		t.Fatalf("a stop that failed: %v, noted failed %v, want it noted", err, failed.Load())
	}
}
