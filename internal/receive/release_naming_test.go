// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// lostHoldAnswer is the tenant's database committing a hold and then, once
// armed, answering it unavailable, as a database whose answer to a commit
// is lost on the way does. From then on it refuses to read a receiver
// until blocked is cleared, with the clock moved past the pipeline's cache
// of receivers, so the batch's retry of the hold cannot check the file
// again before the test lets it.
type lostHoldAnswer struct {
	tenant.Pipeline
	armed, blocked *atomic.Bool
	// pastCache moves the clock past the pipeline's cache of receivers.
	pastCache func()
}

func (s lostHoldAnswer) HoldFiles(ctx context.Context, files []tenant.QuarantinedFile, fence *tenant.WorkFence) (int, error) {
	n, err := s.Pipeline.HoldFiles(ctx, files, fence)
	if err == nil && s.armed.CompareAndSwap(true, false) {
		s.blocked.Store(true)
		s.pastCache()
		return 0, fault.New(fault.Unavailable, "the test database lost the answer to a committed hold")
	}
	return n, err
}

func (s lostHoldAnswer) Receiver(ctx context.Context, name string) (tenant.Receiver, error) {
	if s.blocked.Load() {
		return tenant.Receiver{}, fault.New(fault.Unavailable, "the test database refuses to read a receiver for now")
	}
	return s.Pipeline.Receiver(ctx, name)
}

// retrying counts the files on the batcher's retry list.
func retrying(b *batcher) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.retry)
}

// recordedName returns the path on disk of the incoming file at path under
// its recorded name; its landed name is the same with ".new".
func (e *env) recordedName(path string) string {
	return filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))
}

// nameAtStore keeps the name the released file had on disk when the store
// had recorded the first release (release.after-store): the moment a crash
// leaves for the next start's Recover, which checks a landed file again
// and removes a recorded one whose only row is released.
type nameAtStore struct{ seen chan string }

// newNameAtStore returns a nameAtStore that has seen nothing.
func newNameAtStore() nameAtStore { return nameAtStore{seen: make(chan string, 1)} }

// see keeps the name the file of q has on disk now, the first time only.
func (n nameAtStore) see(e *env, q tenant.QuarantinedFile) {
	name := "no"
	if _, err := os.Stat(e.recordedName(q.Incoming)); err == nil {
		name = "its recorded"
	} else if _, err := os.Stat(e.recordedName(q.Incoming) + ".new"); err == nil {
		name = "its landed"
	}
	select {
	case n.seen <- name:
	default:
	}
}

// require fails the test unless the file had its landed name.
func (n nameAtStore) require(t *testing.T) {
	t.Helper()
	select {
	case name := <-n.seen:
		if name != "its landed" {
			t.Fatalf("when the store had recorded the release the file had %s name, want its landed name: "+
				"a crash then would leave it to the next start, which removes it as let go", name)
		}
	default:
		t.Fatal("the release never reached release.after-store")
	}
}

// requireHeldAgain checks what a release of the held record q leaves once
// done: the record released, its file checked again and held by one record
// naming q, and the file kept through two restarts. A file left under its
// recorded name with only the released row keeping it fails here, removed
// by the first restart's Recover.
func (e *env) requireHeldAgain(q tenant.QuarantinedFile) {
	e.t.Helper()
	heldAgain := func() int {
		n := 0
		for _, r := range e.held() {
			if r.ReleasedFrom == q.ID && r.State == tenant.QuarantineHeld && r.ContentKept && r.Incoming == q.Incoming {
				n++
			}
		}
		return n
	}
	e.waitFor("the check of the released file", time.Second, func() bool { return heldAgain() == 1 && e.p.batch.idle() })
	if got, err := e.store.QuarantinedFile(e.ctx, q.ID); err != nil || got.State != tenant.QuarantineReleased {
		e.t.Fatalf("the record after the release: %+v %v, want released", got, err)
	}
	if err := e.p.Stop(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	for restart := 1; restart <= 2; restart++ {
		e.start()
		e.waitFor("the start's check", time.Second, func() bool { return e.p.batch.idle() })
		if ok, err := e.p.area.Exists(q.Incoming); err != nil || !ok {
			e.t.Fatalf("after restart %d the released file is gone (%v)", restart, err)
		}
		if err := e.p.Stop(e.ctx); err != nil {
			e.t.Fatal(err)
		}
	}
	if n := heldAgain(); n != 1 {
		e.t.Fatalf("%d records hold the released file again, want 1: %+v", n, e.held())
	}
}

// TestAHoldRetriedAfterALostAnswerWaitsForARelease guards a release
// against the batch's retry of a hold whose commit the database answered
// as failed: the record is written, the file keeps its landed name, and
// the retry finds the record held and gives the file its recorded name. A
// retry that names the file between the release's landed name and its
// recorded release would leave the file recorded with only a released row
// keeping it, which a start removes. The retry is let check the file again
// only once the release has given the landed name; the release keeps it
// from naming the file until the store has answered: the file still has
// its landed name when the store has recorded the release, and is checked
// again and kept through two restarts.
func TestAHoldRetriedAfterALostAnswerWaitsForARelease(t *testing.T) {
	var armed, blocked, releasing atomic.Bool
	armed.Store(true)
	var e *env
	var q tenant.QuarantinedFile
	atStore := newNameAtStore()
	e = newEnv(t, envOptions{
		db: func(s tenant.Pipeline) tenant.Pipeline {
			return lostHoldAnswer{Pipeline: s, armed: &armed, blocked: &blocked,
				pastCache: func() { e.clock.Advance(2 * receiverTTL) }}
		},
		hook: func(point string) {
			if point == "release.after-store" {
				atStore.see(e, q)
			}
			if point != "release.before-store" || !releasing.CompareAndSwap(true, false) {
				return
			}
			// The release has given the landed name and not yet recorded
			// itself: the retry may check the file again now. A retry let
			// in names the file at once; one kept out leaves this wait at
			// its bound.
			blocked.Store(false)
			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if _, err := os.Stat(e.recordedName(q.Incoming)); err == nil {
					return
				}
			}
		},
	})
	e.sendBytes([]byte("not a DICOM file at all"), Received)
	e.waitFor("the hold whose answer is lost", time.Second, func() bool {
		return !armed.Load() && len(e.held()) == 1 && retrying(e.p.batch) == 1
	})
	q = e.held()[0]
	if _, err := os.Stat(e.recordedName(q.Incoming) + ".new"); err != nil {
		t.Fatalf("the file whose hold's answer was lost does not keep its landed name: %v", err)
	}
	releasing.Store(true)
	out, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil)
	if err != nil || out.State != tenant.QuarantineReleased {
		t.Fatalf("the release: %+v %v", out, err)
	}
	atStore.require(t)
	e.requireHeldAgain(q)
}

// TestASecondReleaseRefusedLeavesTheFirstsName guards two releases of one
// record at once, the second refused by the store (it names a receiver
// that does not exist) while the first has given the landed name and not
// yet recorded itself. A refusal that gives the recorded name back then,
// with the first's release recorded after it, would leave the file
// recorded with only a released row keeping it, which a start removes.
// The second reads the record only once the first is answered: the file
// still has its landed name when the store has recorded the first's
// release, the store keeps that release, and the file is checked again and
// kept through two restarts.
func TestASecondReleaseRefusedLeavesTheFirstsName(t *testing.T) {
	var armed atomic.Bool
	var e *env
	var q tenant.QuarantinedFile
	second := make(chan error, 1)
	atStore := newNameAtStore()
	e = newEnv(t, envOptions{hook: func(point string) {
		if point == "release.after-store" {
			atStore.see(e, q)
		}
		if point != "release.before-store" || !armed.CompareAndSwap(true, false) {
			return
		}
		go func() {
			_, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, Receiver: "absent"}, e.audit(), nil)
			second <- err
		}()
		// A second release let in is refused at once; one kept out
		// leaves this wait at its bound.
		select {
		case err := <-second:
			second <- err
		case <-time.After(time.Second):
		}
	}})
	e.sendBytes([]byte("not a DICOM file at all"), Received)
	e.waitFor("the hold", time.Second, func() bool { return len(e.held()) == 1 && e.p.batch.idle() })
	q = e.held()[0]
	armed.Store(true)
	out, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil)
	if err != nil || out.State != tenant.QuarantineReleased {
		t.Fatalf("the first release: %+v %v", out, err)
	}
	select {
	case err := <-second:
		// Refused, or answered as the release already recorded: either
		// way the store keeps the first's.
		t.Logf("the second release: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("the second release did not return")
	}
	atStore.require(t)
	if got, err := e.store.QuarantinedFile(e.ctx, q.ID); err != nil || got.ReleaseReceiver == "absent" {
		t.Fatalf("the record after both releases: %+v %v, want the first's release", got, err)
	}
	e.requireHeldAgain(q)
}

// TestAReleaseWaitingForAHoldGivesUpWhenItsContextEnds guards a release
// request against a hold's writer that keeps Pipeline.naming (a database
// that is slow to answer): the request's own deadline ends the wait with an
// unavailable fault that says to try again, at once and not when the writer
// lets go, and the record is still held with its file under its recorded
// name, so nothing is lost; the same release succeeds once the writer is done.
func TestAReleaseWaitingForAHoldGivesUpWhenItsContextEnds(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.sendBytes([]byte("not a DICOM file at all"), Received)
	e.waitFor("the hold", time.Second, func() bool { return len(e.held()) == 1 && e.p.batch.idle() })
	q := e.held()[0]

	e.p.naming.Lock()
	ctx, cancel := context.WithTimeout(e.ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.p.Release(ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil)
	waited := time.Since(start)
	e.p.naming.Unlock()

	if fault.KindOf(err) != fault.Unavailable || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the release behind a hold: %v, want an unavailable fault wrapping the deadline", err)
	}
	if !strings.Contains(err.Error(), "try again") {
		t.Errorf("the release's error %q does not say to try again", err)
	}
	if waited > 5*time.Second {
		t.Errorf("the release waited %v behind the lock, want it to end with its context", waited)
	}
	got, gerr := e.store.QuarantinedFile(e.ctx, q.ID)
	if gerr != nil || got.State != tenant.QuarantineHeld {
		t.Fatalf("the record after the refused release: %+v %v, want still held", got, gerr)
	}
	if _, serr := os.Stat(e.recordedName(q.Incoming)); serr != nil {
		t.Fatalf("the file after the refused release lost its recorded name: %v", serr)
	}
	out, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil)
	if err != nil || out.State != tenant.QuarantineReleased {
		t.Fatalf("the release once the writer let go: %+v %v", out, err)
	}
}
