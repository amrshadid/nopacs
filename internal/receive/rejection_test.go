// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// runnerCalls records each call of a pipeline's Config.Rejections with how
// many of the tenant's receptions had ended at that moment: a rejection's
// delete is refused while a reception of its study is open, so only a call
// made once the reception ended wakes a pass that can hide what it brought.
type runnerCalls struct {
	env   atomic.Pointer[env]
	mu    sync.Mutex
	ended []int
}

// told is the pipeline's Config.Rejections.
func (c *runnerCalls) told() {
	e := c.env.Load()
	if e == nil {
		return
	}
	n := 0
	_ = e.p.eachReception(context.Background(), tenant.ReceptionFilter{}, func(r tenant.Reception) error {
		if r.State.Ended() {
			n++
		}
		return nil
	})
	c.mu.Lock()
	c.ended = append(c.ended, n)
	c.mu.Unlock()
}

// calls returns how many receptions had ended at each call so far.
func (c *runnerCalls) calls() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.ended)
}

// settled waits until n receptions have ended and no step runs, and
// answers the calls made by then: the database holds a reception's end a
// moment before the step that wrote it returns, and tells the runner.
func (c *runnerCalls) settled(e *env, n int) []int {
	e.t.Helper()
	e.settle(n)
	e.waitFor("the step that ended the reception to return", time.Second, func() bool { return e.running.Load() == 0 })
	return c.calls()
}

// newRunnerEnv makes an env whose pipeline tells calls of rejections.
func newRunnerEnv(t *testing.T) (*env, *runnerCalls) {
	t.Helper()
	calls := &runnerCalls{}
	e := newEnv(t, envOptions{rejections: calls.told})
	calls.env.Store(e)
	return e, calls
}

// TestAnInstanceAPendingTargetWaitsForWakesTheRunnerWhenItsReceptionEnds
// guards an instance archived while a rejection target waits for it: the
// rejection runner is told at the commit and again once the reception has
// ended, so the pass that call wakes can make the delete, which a reception
// of the study still open refuses; told only at the commit, the instance
// stayed shown until the runner's next interval.
func TestAnInstanceAPendingTargetWaitsForWakesTheRunnerWhenItsReceptionEnds(t *testing.T) {
	e, calls := newRunnerEnv(t)
	e.p.SetPendingRejections(1)
	e.send(studyFiles[0])
	got := calls.settled(e, 1)
	if len(got) == 0 || got[0] != 0 {
		t.Errorf("the runner was told with %v receptions ended at each call; want a first call at the commit, before the end", got)
	}
	if !slices.Contains(got, 1) {
		t.Errorf("the runner was told with %v receptions ended at each call; want a call once the reception had ended", got)
	}
}

// TestANoteToApplyWakesTheRunnerWhenItsReceptionEnds guards a rejection
// note naming an instance archived before it: the runner is told at the
// note's commit and again once the note's own reception (of the same study,
// which refuses the delete while it is open) has ended, though no target
// waits for its instance.
func TestANoteToApplyWakesTheRunnerWhenItsReceptionEnds(t *testing.T) {
	e, calls := newRunnerEnv(t)
	e.send(studyFiles[0])
	e.settle(1)
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", DIMSE: tenant.DIMSEReceiver{Rejections: &tenant.RejectionPolicy{
		Callers: []string{"SCANNER@192.0.2.0/24"}, Titles: []tenant.RejectionTitle{tenant.TitleQuality}, BeforeStorage: 20 * time.Second,
	}}}, []tenant.ReceiverField{tenant.FieldDIMSERejections}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
	study, series, instance := fileUIDs(t, corpus(t, studyFiles[0]))
	e.sendBytes(rejectionNoteOf(t, archivedSource{study: study, series: series, instance: instance}, "1.2.826.0.1.3680043.10.999.62", titleCode), Received)
	got := calls.settled(e, 2)
	list, err := e.store.(tenant.Rejections).RejectionsToApply(e.ctx, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("rejections to apply: %d (%v); want the note's, to be applied", len(list), err)
	}
	if !slices.Contains(got, 1) {
		t.Errorf("the runner was told with %v receptions ended at each call; want a call at the note's commit, its reception open", got)
	}
	if !slices.Contains(got, 2) {
		t.Errorf("the runner was told with %v receptions ended at each call; want a call once the note's reception had ended", got)
	}
}

// TestAReceptionEndsWithoutWakingTheRunnerWhenNothingWaits guards the
// reception path of a tenant with no rejection target waiting and no note:
// the runner is never told.
func TestAReceptionEndsWithoutWakingTheRunnerWhenNothingWaits(t *testing.T) {
	e, calls := newRunnerEnv(t)
	e.send(studyFiles[0])
	if got := calls.settled(e, 1); len(got) != 0 {
		t.Errorf("the runner was told %d times with nothing waiting; want never", len(got))
	}
}
