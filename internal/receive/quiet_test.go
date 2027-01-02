// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// quietEnv is a pipeline whose batcher and workers do not run, over a
// database that refuses on demand, for driving the quiet step and the
// batcher by hand.
func quietEnv(t *testing.T, hook func(string)) (*env, *faultyDB) {
	t.Helper()
	var db *faultyDB
	e := newEnv(t, envOptions{manual: true, hook: hook, db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &faultyDB{Pipeline: s}
		return db
	}})
	return e, db
}

// landChecked lands a corpus file and checks it, as Accept does before it
// hands the file to the batcher.
func (e *env) landChecked(name string) batchItem {
	e.t.Helper()
	f, err := e.p.area.Land(e.ctx, "dimse", bytesReader(corpus(e.t, name)), 1<<30)
	if err != nil {
		e.t.Fatal(err)
	}
	l := landed{file: f, receiver: "dimse"}
	d, err := e.p.check(e.ctx, l)
	if err != nil || d.received == nil {
		e.t.Fatalf("the file was not decided received: %v %+v", err, d)
	}
	return batchItem{l: l, d: d}
}

// openedWith writes the row of the first file of a study, so its reception
// is open with one file, moves the clock past the quiet period, and claims
// the reception's quiet unit.
func (e *env) openedWith(name string) (string, tenant.Work) {
	e.t.Helper()
	a := e.landChecked(name)
	if _, err := e.store.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{*a.d.received}, e.p.now(), nil); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	w, err := e.store.ClaimWork(e.ctx, kindQuiet, "test-worker", e.p.now(), 10*time.Minute)
	if err != nil {
		e.t.Fatal(err)
	}
	return a.d.received.ReceptionID, w
}

// stateOf returns the state of the reception id.
func (e *env) stateOf(id string) reception.State {
	e.t.Helper()
	r, _, err := e.store.Reception(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r.State
}

// TestQuietFailedStepTakesAFreshMark guards a quiet step whose step was
// refused by the database: its next run waits for a file of the reception
// handed to the batcher after the failed run, its sender answered and its
// row not yet written. Were the failed run's mark kept, the next run would
// close the reception over that file, which would then open a second
// reception and split the study.
func TestQuietFailedStepTakesAFreshMark(t *testing.T) {
	e, db := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	db.stepFails.Store(1)
	if err := e.p.quiet(e.ctx, w); err == nil {
		t.Fatal("the quiet run whose step the database refused did not fail")
	}
	b := e.landChecked(studyFiles[1])
	if b.d.received.ReceptionID != id {
		t.Fatalf("the study's second file was decided for %s, want %s", b.d.received.ReceptionID, id)
	}
	e.p.batch.submit(e.ctx, b)
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatalf("the quiet step run again: %v", err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) while a file of it handed over before the run had no row", s)
	}
	it := <-e.p.batch.in
	e.p.batch.flush(e.ctx, []batchItem{it})
	e.p.batch.done([]batchItem{it})
	if rs := e.receptions(); len(rs) != 1 || rs[0].Counts.FilesReceived != 2 {
		t.Fatalf("the study is in %d receptions, want one of 2 files: %+v", len(rs), rs)
	}
}

// TestQuietPastMaxOpenTimeKeepsItsMarkWhenQuiet guards the wait of a
// reception past its max open time whose rows are written later than its
// quiet period after their files came, so the decision says quiet (quiet
// wins when both hold): its mark is still kept across runs, and files of it
// handed over after the first wait do not extend the wait. A fresh mark at
// each run would find a newer unwritten file each time, for as long as its
// sender sends.
func TestQuietPastMaxOpenTimeKeepsItsMarkWhenQuiet(t *testing.T) {
	e, _ := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	e.clock.Advance(2 * time.Minute) // past the max open time, 1 min
	submit := func(name string) {
		it := e.landChecked(name)
		if it.d.received.ReceptionID != id {
			t.Fatalf("%s was decided for %s, want %s", name, it.d.received.ReceptionID, id)
		}
		e.p.batch.submit(e.ctx, it)
	}
	writeNext := func() {
		it := <-e.p.batch.in
		e.p.batch.flush(e.ctx, []batchItem{it})
		e.p.batch.done([]batchItem{it})
	}
	submit(studyFiles[1])
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) over a file of it with no row", s)
	}
	// The file waited for is written a quiet period after it came; two
	// more came meanwhile, their rows not written.
	submit(studyFiles[2])
	writeNext()
	e.clock.Advance(6 * time.Second)
	submit(studyFiles[3])
	w, err := e.store.ClaimWork(e.ctx, kindQuiet, "test-worker", e.p.now().Add(time.Minute), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s == reception.Receiving {
		t.Fatal("the reception past its max open time is still receiving: files handed over after its first wait extended it")
	}
}

// TestQuietWaitsForRecheckedFiles guards a file whose reception closed
// before its row was written: checked again into the study's next
// reception, it is counted against that one while it is written, so that
// reception's quiet step waits for it instead of closing it empty and
// sending the file on to a third.
func TestQuietWaitsForRecheckedFiles(t *testing.T) {
	var (
		e        *env
		adds     atomic.Int64
		next     string
		awaiting atomic.Bool
	)
	e, _ = quietEnv(t, func(p string) {
		if p != "batch.before-add" || adds.Add(1) != 2 {
			return
		}
		// The second write: the file checked again, now of the next
		// reception.
		for _, r := range e.receptions() {
			if r.State == reception.Receiving {
				next = r.ID
			}
		}
		awaiting.Store(e.p.batch.awaiting(next, "dimse", "", false, false))
	})
	_, w := e.openedWith(studyFiles[0])
	b := e.landChecked(studyFiles[1]) // decided for the first reception
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	e.p.batch.track(&b)
	e.p.batch.flush(e.ctx, []batchItem{b})
	e.p.batch.done([]batchItem{b})
	if next == "" {
		t.Fatal("no next reception was open at the file's second write")
	}
	if !awaiting.Load() {
		t.Errorf("the next reception had a file being written with no count against it: its quiet step would not wait")
	}
	if rs := e.receptions(); len(rs) != 2 {
		t.Errorf("%d receptions, want 2", len(rs))
	}
}

// TestQuietWaitsForFilesOnTheRetryList guards a file whose row the database
// refused: on the retry list it is still counted against the reception it
// was decided for, so that reception stays open until the file is checked
// again and written, and the study stays in one reception.
func TestQuietWaitsForFilesOnTheRetryList(t *testing.T) {
	e, db := quietEnv(t, nil)
	id, w := e.openedWith(studyFiles[0])
	b := e.landChecked(studyFiles[1])
	e.p.batch.track(&b)
	db.addFails.Store(1)
	e.p.batch.flush(e.ctx, []batchItem{b})
	e.p.batch.done([]batchItem{b})
	if e.p.batch.idle() {
		t.Fatal("the file whose row was refused is not on the retry list")
	}
	if err := e.p.quiet(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := e.stateOf(id); s != reception.Receiving {
		t.Fatalf("the reception was closed (%s) while a file of it waited on the retry list", s)
	}
	again := e.p.batch.recheck(e.ctx)
	if len(again) != 1 || again[0].d.received.ReceptionID != id {
		t.Fatalf("checked again: %+v, want the file, of its reception", again)
	}
	e.p.batch.flush(e.ctx, again)
	e.p.batch.done(again)
	if rs := e.receptions(); len(rs) != 1 || rs[0].Counts.FilesReceived != 2 {
		t.Fatalf("the study is in %d receptions, want one of 2 files: %+v", len(rs), rs)
	}
}

// slowMachine is the least real time a test gives a reception to close while
// files keep coming: the clock it moves runs fifty times faster than the
// machine's, and a slow one needs longer than that for the work itself. A
// reception held by the traffic is still held when it is over.
const slowMachine = 2 * time.Minute

// TestQuietNotHeldByOtherStudiesTraffic guards the quiet step's wait for
// rows not yet written: it covers only the files of the reception being
// closed that were handed to the batcher before the decision. Were it to
// wait while the batcher held any file at all, one sender that keeps
// sending would keep every other reception of the tenant receiving, past
// its quiet period and its max open time, so nothing would be archived.
// The helper waitFor moves the clock only while no file waits for its row,
// which is why this test moves it itself while other files keep coming.
func TestQuietNotHeldByOtherStudiesTraffic(t *testing.T) {
	e := newEnv(t, envOptions{})
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	// 200 ms of real time, as the default batch interval (the fake clock's
	// waits are scaled down a thousand times).
	e.cfg.BatchInterval = 200 * time.Second
	e.start()
	e.send(studyFiles[0])
	ct := corpus(t, studyFiles[0])
	h, err := header.Read(bytesReader(ct), int64(len(ct)))
	if err != nil {
		t.Fatal(err)
	}
	ctStudy, _ := h.UID(header.StudyUID)
	stateOfCT := func() reception.State {
		for _, r := range e.receptions() {
			if r.StudyUID == ctStudy {
				return r.State
			}
		}
		t.Fatal("no reception of the CT study")
		return ""
	}

	mr := corpus(t, "MR_small.dcm")
	var stop atomic.Bool
	var wg sync.WaitGroup
	var sent atomic.Int64
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytesReader(mr)})
				sent.Add(1)
			}
		}()
	}
	defer func() {
		stop.Store(true)
		wg.Wait()
	}()
	// Ten fake minutes (quiet period 5 s, max open time 1 min) in steps of
	// one second, while the other study keeps arriving; the CT study's
	// reception must be past receiving well before the end.
	state := reception.Receiving
	begun := time.Now()
	for i := 0; state == reception.Receiving && (i < 600 || time.Since(begun) < slowMachine); i++ {
		e.clock.Advance(time.Second)
		time.Sleep(20 * time.Millisecond)
		if i%10 == 9 {
			state = stateOfCT()
		}
	}
	if state == reception.Receiving {
		t.Fatalf("the CT study's reception is still %s at least ten fake minutes after its only file, while %d files of another study came: held by their traffic",
			state, sent.Load())
	}
}

// TestQuietMaxOpenTimeUnderSteadyTraffic guards the max open time of a
// reception whose own sender never stops: the quiet step waits only for the
// files handed to the batcher before it found the reception complete, and
// keeps that point across its retries, so the files that keep coming do not
// extend the wait. A wait that took in every file not yet written, or
// started again from each retry, would keep the reception receiving for as
// long as its sender sends.
func TestQuietMaxOpenTimeUnderSteadyTraffic(t *testing.T) {
	e := newEnv(t, envOptions{})
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.cfg.BatchInterval = 200 * time.Second
	e.start()
	g := newGenerator(t)
	first, _ := g.File(0, 64)
	e.sendReader(first)
	var stop atomic.Bool
	var wg sync.WaitGroup
	var next atomic.Int64
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				r, _ := g.File(int(next.Add(1)%9000), 64)
				e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: r})
			}
		}()
	}
	defer func() {
		stop.Store(true)
		wg.Wait()
	}()
	// The study's files keep coming far more often than its quiet period
	// (5 s), so only its max open time (1 min) can close the first
	// reception; ten fake minutes leave room for the batch interval.
	closed := false
	begun := time.Now()
	for i := 0; !closed && (i < 600 || time.Since(begun) < slowMachine); i++ {
		e.clock.Advance(time.Second)
		time.Sleep(20 * time.Millisecond)
		if i%10 == 9 {
			for _, r := range e.receptions() {
				if r.State != reception.Receiving {
					closed = true
				}
			}
		}
	}
	if !closed {
		t.Fatalf("no reception was closed at least ten fake minutes into a study whose files kept coming (max open time 1 min, %d files sent)", next.Load())
	}
}
