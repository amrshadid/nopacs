// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARetryOfADuplicateLetGoEndsAsADuplicate guards a retry of a reception
// that was verified, let go the copy of a file it counted a duplicate by
// its content under another checksum, and failed before its end: the retry
// finds that copy gone, and it is no lost file. The retry ends done with the
// file counted a duplicate and nothing held, as the reception it runs again
// would have ended, rather than quarantined with the file held as lost.
func TestARetryOfADuplicateLetGoEndsAsADuplicate(t *testing.T) {
	var armed atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e := newEnv(t, envOptions{hook: func(point string) {
		if point == "verify.before-finish" && armed.Load() {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
	}})
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)

	// The same instance under another checksum: a duplicate by its content,
	// whose copy the verify step lets go before the finish, where the
	// reception is failed.
	armed.Store(true)
	e.sendBytes(withFileMeta(t, mr, "OTHER"), Received)
	e.waitFor("the second reception to reach its finish", 3*time.Second, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	var r tenant.Reception
	for _, got := range e.receptions() {
		if got.State == reception.Verified {
			r = got
		}
	}
	if r.ID == "" || r.Counts.FilesDuplicate != 1 {
		t.Fatalf("receptions %+v, want one verified with its file counted a duplicate", e.receptions())
	}
	if _, err := e.store.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Verified, Event: reception.Fail, At: e.p.now(),
		Failure: "the storage did not answer"}, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	e.settle(2)
	if n := e.incomingFiles(); n != 0 {
		t.Fatalf("%d incoming files, want the duplicate's copy let go", n)
	}

	_, retry, err := e.p.Retry(e.ctx, r.ID, "", "", e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.waitFor("the retry to end", 3*time.Second, func() bool {
		got, _, _ := e.store.Reception(e.ctx, retry.ID)
		return got.State.Ended()
	})
	got, _, err := e.store.Reception(e.ctx, retry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.State) != "done" || got.Counts.FilesReceived != 1 || got.Counts.FilesDuplicate != 1 ||
		got.Counts.FilesQuarantined != 0 || got.Counts.FilesArchived != 0 {
		t.Errorf("the retry ended %q with %+v, want done with its one file a duplicate", got.State, got.Counts)
	}
	if held := e.held(); len(held) != 0 {
		t.Errorf("held %+v, want nothing", held)
	}
}

// TestARetryOfARetryOfADuplicateLetGoEndsAsADuplicate guards the chain of
// retries: the reception that let the duplicate's copy go failed, its retry
// failed too before its archive step (counting nothing), and the retry of
// that retry still finds the copy let go by the first, two steps back, and
// ends done with the file counted a duplicate.
func TestARetryOfARetryOfADuplicateLetGoEndsAsADuplicate(t *testing.T) {
	var atFinish, atIdentify atomic.Bool
	entered, release := make(chan struct{}, 2), make(chan struct{}, 2)
	e := newEnv(t, envOptions{hook: func(point string) {
		if (point == "verify.before-finish" && atFinish.CompareAndSwap(true, false)) ||
			(point == "step.start:"+kindIdentify && atIdentify.CompareAndSwap(true, false)) {
			entered <- struct{}{}
			<-release
		}
	}})
	reached := func(what string) {
		e.waitFor(what, 3*time.Second, func() bool {
			select {
			case <-entered:
				return true
			default:
				return false
			}
		})
	}
	failAt := func(id string, from reception.State) {
		if _, err := e.store.StepReception(e.ctx, tenant.ReceptionStep{ID: id, From: from, Event: reception.Fail, At: e.p.now(),
			Failure: "the storage did not answer"}, nil); err != nil {
			t.Fatal(err)
		}
		release <- struct{}{}
	}
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)

	atFinish.Store(true)
	e.sendBytes(withFileMeta(t, mr, "OTHER"), Received)
	reached("the second reception to reach its finish")
	var first tenant.Reception
	for _, got := range e.receptions() {
		if got.State == reception.Verified {
			first = got
		}
	}
	if first.ID == "" || first.Counts.FilesDuplicate != 1 {
		t.Fatalf("receptions %+v, want one verified with its file counted a duplicate", e.receptions())
	}
	failAt(first.ID, reception.Verified)
	e.settle(2)

	atIdentify.Store(true)
	_, middle, err := e.p.Retry(e.ctx, first.ID, "", "", e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	reached("the first retry to reach its identify step")
	failAt(middle.ID, reception.Complete)
	e.waitFor("the first retry to fail", 3*time.Second, func() bool {
		got, _, _ := e.store.Reception(e.ctx, middle.ID)
		return got.State == reception.Failed && e.p.batch.idle()
	})

	_, last, err := e.p.Retry(e.ctx, middle.ID, "", "", e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.waitFor("the second retry to end", 3*time.Second, func() bool {
		got, _, _ := e.store.Reception(e.ctx, last.ID)
		return got.State.Ended()
	})
	got, _, err := e.store.Reception(e.ctx, last.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.State) != "done" || got.Counts.FilesDuplicate != 1 || got.Counts.FilesQuarantined != 0 {
		t.Errorf("the retry of the retry ended %q with %+v, want done with its one file a duplicate", got.State, got.Counts)
	}
	if held := e.held(); len(held) != 0 {
		t.Errorf("held %+v, want nothing", held)
	}
}
