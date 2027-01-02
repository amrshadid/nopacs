// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// claimQuiet claims the next quiet unit of a reception, moving the clock to
// when it is due.
func (e *env) claimQuiet() tenant.Work {
	e.t.Helper()
	w, err := e.store.ClaimWork(e.ctx, kindQuiet, "test-worker", e.p.now().Add(time.Hour), 10*time.Minute)
	if err != nil {
		e.t.Fatal(err)
	}
	return w
}

// TestQuietWaitsForFilesWhoseCheckCannotDecide guards a file the check
// could not decide for yet (the database down at that moment): it has no
// reception, but a reception of its receiver stays open for it, so when the
// check is made again the file joins the study's reception instead of
// opening a second one.
func TestQuietWaitsForFilesWhoseCheckCannotDecide(t *testing.T) {
	e, _ := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	b := e.landChecked(studyFiles[1])
	e.p.batch.later(b.l, time.Time{})
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) while a file of its receiver waited undecided", s)
	}
	again := e.p.batch.recheck(e.ctx)
	if len(again) != 1 || again[0].d.received == nil || again[0].d.received.ReceptionID != id {
		t.Fatalf("checked again: %+v, want the file, of the open reception", again)
	}
	e.p.batch.flush(e.ctx, again)
	e.p.batch.done(again)
	if rs := e.receptions(); len(rs) != 1 || rs[0].Counts.FilesReceived != 2 {
		t.Fatalf("the study is in %d receptions, want one of 2 files: %+v", len(rs), rs)
	}
}

// TestQuietStopsWaitingForAnUndecidedFileAfterTheGrace guards the bound on
// that wait: a file whose check never decides (its header unreadable for
// good) must not keep every reception of its receiver open for ever; past
// the retry grace the reception closes without it.
func TestQuietStopsWaitingForAnUndecidedFileAfterTheGrace(t *testing.T) {
	e, _ := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	b := e.landChecked(studyFiles[1])
	e.p.batch.later(b.l, time.Time{})
	e.clock.Advance(2 * time.Minute) // past the max open time, 1 min
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) inside the grace", s)
	}
	e.clock.Advance(DefaultRetryGrace)
	if err := e.p.quiet(e.ctx, e.claimQuiet()); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s == reception.Receiving {
		t.Fatal("the reception is still receiving long past the retry grace, held by a file that never decides")
	}
}

// TestQuietStopsWaitingForAFileWhoseRowIsRefusedForGood guards a decided
// file whose row the database keeps refusing: its reception waited for it
// even past its max open time, for ever. It waits for the retry grace at
// most; the file stays on the retry list.
func TestQuietStopsWaitingForAFileWhoseRowIsRefusedForGood(t *testing.T) {
	e, db := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	b := e.landChecked(studyFiles[1])
	e.p.batch.track(&b)
	db.addFails.Store(1 << 30)
	e.p.batch.flush(e.ctx, []batchItem{b})
	e.p.batch.done([]batchItem{b})
	e.clock.Advance(2 * time.Minute)
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) inside the grace", s)
	}
	// Checked again meanwhile and refused again: the wait is counted from
	// the first refusal, not from the latest.
	e.clock.Advance(DefaultRetryGrace / 2)
	for _, it := range e.p.batch.recheck(e.ctx) {
		e.p.batch.flush(e.ctx, []batchItem{it})
		e.p.batch.done([]batchItem{it})
	}
	e.clock.Advance(DefaultRetryGrace / 2)
	if err := e.p.quiet(e.ctx, e.claimQuiet()); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s == reception.Receiving {
		t.Fatal("the reception is still receiving past the retry grace, held by a file whose row is refused for good")
	}
	if e.p.batch.idle() {
		t.Fatal("the file was dropped; it stays on the retry list")
	}
}
