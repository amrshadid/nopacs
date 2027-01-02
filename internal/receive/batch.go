// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// batchItem is one landed file and what its check decided.
type batchItem struct {
	l landed
	d decision
	// seq is the item's place in the order files were handed to the
	// batcher (batcher.track), 0 for a drop, which nothing waits for.
	seq uint64
	// since is when the file first went on the retry list, zero for a file
	// that never did: its wait is counted from then (batcher.awaiting).
	since time.Time
}

// batcher writes the rows of landed files in batches: received files with
// AddReceivedFiles and holds with HoldFiles, each batch one transaction,
// flushed when it reaches the batch size or after the batch interval, so the
// database takes a few writes a second however many files arrive. A file's
// sender was answered when the file was durable on disk; its row may come
// later, and a crash between the two leaves the file landed with no row,
// which Recover finds and checks again (incoming: the .new name).
//
// After a batch commits, each file's landed name becomes its recorded name
// (incoming.Area.Commit), so that from then on a restart that finds it with
// no row knows its row was written once: the file was let go, which the
// database then shows, or the database lost the row (Pipeline.unkept).
type batcher struct {
	p  *Pipeline
	in chan batchItem
	// queued counts the files handed to the batcher and not yet written
	// or put on the retry list.
	queued atomic.Int64

	mu    sync.Mutex
	retry []retryEntry // files whose row could not be written yet
	// seq numbers the files handed to the batcher, in order.
	seq uint64
	// open holds, by reception, the seq of each of its files handed to the
	// batcher and not yet written or put on the retry list, with the Study
	// Instance UID of its row; a reception with none has no entry.
	open map[string]map[uint64]string
	// holds holds, by seq, the Study Instance UID of each file decided held
	// whose record is not written yet. No reception waits for one; a prepared
	// study keeps its UID for it (Pipeline.MintedFiles).
	holds map[uint64]string
	// waiting holds, by reception, the seq of each of its files on the
	// retry list: decided for it, their senders answered, their rows not
	// written because the write failed. They are counted until checked
	// again, so the reception does not close without them.
	waiting map[string]map[uint64]heldMark
	// undecided holds, by receiver, the seq of each file on the retry list
	// that no reception was chosen for yet (its check could not decide). A
	// reception of the receiver waits for them too, since one may be a file
	// of its study.
	undecided map[string]map[uint64]heldMark
	// marks holds, by reception, the last seq handed out when the quiet
	// step, closing the reception for its max open time, first had to wait
	// for its rows (awaiting).
	marks map[string]uint64
}

// retryEntry is a file on the retry list. A file whose write failed keeps
// the reception it was decided for and its seq, and is counted against that
// reception (batcher.waiting) until it is checked again; one whose check
// could not decide has no reception, and is counted against its receiver
// (batcher.undecided) under a seq of its own. Either is counted for at most
// Config.RetryGrace from its first failure, so a file that never gets
// through cannot keep a reception receiving for ever.
type retryEntry struct {
	l         landed
	reception string
	seq       uint64
	since     time.Time
	undecided bool
}

func newBatcher(p *Pipeline) *batcher {
	return &batcher{
		p: p, in: make(chan batchItem, 4*p.cfg.BatchSize),
		open: map[string]map[uint64]string{}, holds: map[uint64]string{}, waiting: map[string]map[uint64]heldMark{},
		undecided: map[string]map[uint64]heldMark{}, marks: map[string]uint64{},
	}
}

// submit hands a checked file to the batcher. It waits while the batcher's
// queue is full, which slows the senders down to what the database takes;
// when ctx ends first, the file waits on the retry list instead, never
// dropped. The file is counted against its reception before submit returns,
// so before its sender is answered (Accept).
func (b *batcher) submit(ctx context.Context, it batchItem) {
	b.queued.Add(1)
	b.track(&it)
	select {
	case b.in <- it:
	case <-ctx.Done():
		b.queued.Add(-1)
		b.retryItem(it)
		b.done([]batchItem{it})
	}
}

// track gives a file its seq, unless it has one, and counts a received file
// among its reception's files not yet written, and a held one among the holds.
func (b *batcher) track(it *batchItem) {
	b.mu.Lock()
	b.trackLocked(it)
	b.mu.Unlock()
}

// trackLocked is track for a caller that holds the lock.
func (b *batcher) trackLocked(it *batchItem) {
	if it.d.received == nil && it.d.hold == nil {
		return
	}
	if it.seq == 0 {
		b.seq++
		it.seq = b.seq
	}
	if it.d.hold != nil {
		b.holds[it.seq] = it.d.hold.StudyUID
		return
	}
	addMark(b.open, it.d.received.ReceptionID, it.seq, it.d.received.StudyUID)
}

// done ends the count of items track counted: their rows are written, or
// they went to the retry list (counted there by retryItem). The reception is
// the one each was counted against, even when the write moved the file to
// another.
func (b *batcher) done(items []batchItem) {
	b.mu.Lock()
	for _, it := range items {
		switch {
		case it.seq == 0:
		case it.d.hold != nil:
			delete(b.holds, it.seq)
		default:
			dropSeq(b.open, it.d.received.ReceptionID, it.seq)
		}
	}
	b.mu.Unlock()
}

// addMark adds seq, with its value, to the set of key in m.
func addMark[V any](m map[string]map[uint64]V, key string, seq uint64, v V) {
	set := m[key]
	if set == nil {
		set = map[uint64]V{}
		m[key] = set
	}
	set[seq] = v
}

// dropSeq takes seq out of the set of key id in m, and the set with it
// once empty.
func dropSeq[V any](m map[string]map[uint64]V, id string, seq uint64) {
	if set := m[id]; set != nil {
		delete(set, seq)
		if len(set) == 0 {
			delete(m, id)
		}
	}
}

// idle reports whether the batcher holds nothing: no file queued, none
// waiting on the retry list.
func (b *batcher) idle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.queued.Load() == 0 && len(b.retry) == 0
}

// awaiting reports whether the reception id, found complete by the quiet
// step, still has files decided for it whose senders were answered and
// whose rows are not written: handed to the batcher or waiting on the retry
// list, up to a mark. Files of other receptions never count.
//
// A reception found quiet within its max open time (kept false) waits for
// every such file handed over until now: the mark is taken afresh at each
// call, so a file answered before the step always joins the reception. Its
// own traffic holds it only while its rows are written: each one moves its
// last file time and makes it not complete.
//
// A reception past its max open time (kept true) may have a sender that
// never stops, so a fresh mark each call could wait for ever: its mark is
// taken at the first call and kept until forget, so the wait covers only
// the files handed over before then, and ends once the batches that write
// them have run, or once those on the retry list are written.
//
// A file on the retry list holds the reception for at most Config.RetryGrace
// from its first failure, however long the reception has been open: the
// reception then closes without it, and the file opens the study's next
// reception when it is written, nothing lost. receiver and study are the
// reception's; a file of the retry list that no reception was chosen for
// counts when it is of the same receiver and may be of the study
// (fileStudy.mayBe). deidentifies says whether the receiver de-identifies now,
// or may.
func (b *batcher) awaiting(id, receiver, study string, deidentifies, kept bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now, grace := b.p.now(), b.p.cfg.RetryGrace
	mark := b.seq
	if kept {
		if m, ok := b.marks[id]; ok {
			mark = m
		} else {
			b.marks[id] = mark
		}
	}
	for s := range b.open[id] {
		if s <= mark {
			return true
		}
	}
	for _, set := range []map[uint64]heldMark{b.waiting[id], b.undecided[receiver]} {
		for s, m := range set {
			if s <= mark && now.Sub(m.since) < grace && m.study.mayBe(study, deidentifies) {
				return true
			}
		}
	}
	return false
}

// forget drops the mark awaiting kept for the reception id: the quiet step
// closed it, found it not complete after all, or stopped on an error, so a
// later decision waits for the files handed over before it, not before an
// earlier one.
func (b *batcher) forget(id string) {
	b.mu.Lock()
	delete(b.marks, id)
	b.mu.Unlock()
}

// retryItem puts a decided file whose row could not be written on the retry
// list, counted against the reception it was decided for (waiting) until it
// is checked again, so that reception does not close without it. A held one
// has no reception and waits as one not decided (later). It is
// called before the item's count in open or holds ends (done), so the file is
// never uncounted in between.
func (b *batcher) retryItem(it batchItem) {
	if it.d.hold != nil {
		b.later(it.l, it.since)
		return
	}
	e := retryEntry{l: it.l, since: it.since}
	b.mu.Lock()
	if e.since.IsZero() {
		e.since = b.p.now()
	}
	if it.seq != 0 {
		e.reception, e.seq = it.d.received.ReceptionID, it.seq
		addMark(b.waiting, e.reception, e.seq, heldMark{since: e.since, study: fileStudy{asReceived: it.d.received.StudyUID}})
	}
	b.retry = append(b.retry, e)
	b.mu.Unlock()
}

// run is the batcher's loop. It ends when stop is closed, after writing what
// it holds.
func (b *batcher) run(stop <-chan struct{}) {
	ctx := context.Background()
	var pending []batchItem
	var timer <-chan time.Time
	retryTick := b.p.cfg.Clock.After(b.p.cfg.RetryInterval)
	flush := func() {
		if len(pending) > 0 {
			b.flush(ctx, pending)
			// Each file's row is written, and the database counts it
			// against the tenant's quota from now on; the gate keeps
			// counting it in memory until its next read of the use
			// has seen the row (quota.go).
			for _, it := range pending {
				it.l.quota.written()
			}
			b.done(pending)
			b.queued.Add(-int64(len(pending)))
			pending = nil
		}
		timer = nil
	}
	for {
		select {
		case it := <-b.in:
			pending = append(pending, it)
			if timer == nil {
				timer = b.p.cfg.Clock.After(b.p.cfg.BatchInterval)
			}
			if len(pending) >= b.p.cfg.BatchSize {
				flush()
			}
		case <-timer:
			flush()
		case <-retryTick:
			for _, it := range b.recheck(ctx) {
				b.queued.Add(1)
				pending = append(pending, it)
				if len(pending) >= b.p.cfg.BatchSize {
					flush()
				}
			}
			flush()
			retryTick = b.p.cfg.Clock.After(b.p.cfg.RetryInterval)
		case <-stop:
			for {
				select {
				case it := <-b.in:
					pending = append(pending, it)
					if len(pending) >= b.p.cfg.BatchSize {
						flush()
					}
					continue
				default:
				}
				break
			}
			flush()
			return
		}
	}
}

// recheck checks again every file on the retry list and returns those it
// could decide, each counted against its reception (open); the rest stay on
// the list, still counted against the reception they were decided for, or by
// what is known of their study now (laterAgain). A
// file decided for the same reception again keeps its seq, so a mark taken
// meanwhile still covers it, and so does one not decided until now, which its
// reception waited for; one decided for another (its reception closed)
// is counted afresh against that one. Each moves from waiting or undecided to
// open, or to holds, under one hold of the lock, so it is never uncounted in
// between, nor counted twice.
func (b *batcher) recheck(ctx context.Context) []batchItem {
	b.mu.Lock()
	list := b.retry
	b.retry = nil
	b.mu.Unlock()
	var out []batchItem
	for _, e := range list {
		d, err := b.p.decide(ctx, &e.l)
		if err != nil {
			b.laterAgain(e)
			continue
		}
		it := batchItem{l: e.l, d: d, since: e.since}
		b.mu.Lock()
		if d.received != nil && (e.undecided || d.received.ReceptionID == e.reception) {
			it.seq = e.seq
		}
		b.trackLocked(&it)
		switch {
		case e.undecided:
			dropSeq(b.undecided, e.l.receiver, e.seq)
		case e.seq != 0:
			dropSeq(b.waiting, e.reception, e.seq)
		}
		b.mu.Unlock()
		out = append(out, it)
	}
	return out
}

// flush writes one batch: the files dropped, the holds, then the received
// files.
func (b *batcher) flush(ctx context.Context, items []batchItem) {
	var drops, holds, received []batchItem
	var unjudged []tenant.UnjudgedFile
	for i, it := range items {
		unjudged = append(unjudged, it.l.unjudged...)
		items[i].l.unjudged, it.l.unjudged = nil, nil
		switch {
		case it.d.drop != nil:
			drops = append(drops, it)
		case it.d.hold != nil:
			holds = append(holds, it)
		default:
			received = append(received, it)
		}
	}
	b.p.countUnjudged(ctx, unjudged)
	if len(drops) > 0 {
		b.writeDrops(ctx, drops)
	}
	if len(holds) > 0 {
		b.writeHolds(ctx, holds)
	}
	if len(received) > 0 {
		b.writeReceived(ctx, received)
	}
}

// writeHolds records the holds, then gives each file its recorded name,
// under Pipeline.naming, so a release of a record it wrote waits for the
// name.
func (b *batcher) writeHolds(ctx context.Context, items []batchItem) {
	b.p.naming.Lock()
	defer b.p.naming.Unlock()
	records := make([]tenant.QuarantinedFile, len(items))
	for i, it := range items {
		records[i] = *it.d.hold
	}
	b.p.at("batch.before-hold")
	wctx, wcancel := context.WithTimeout(ctx, holdWriteLimit)
	written, err := b.p.store.HoldFiles(wctx, records, nil)
	wcancel()
	if err != nil {
		b.p.log.Warn("received files could not be held; they are kept and tried again", "files", len(items), "reason", safe(err))
		for _, it := range items {
			b.later(it.l, it.since)
		}
		return
	}
	b.p.at("batch.after-hold")
	b.p.wake()
	// The reads after the write get a budget of their own: a write that
	// used most of its time must not make a held file look skipped and
	// keep its landed name.
	ctx, cancel := context.WithTimeout(ctx, holdWriteLimit)
	defer cancel()
	for _, it := range items {
		if written < len(items) && !b.heldAsWritten(ctx, *it.d.hold, it.l.file.Path) {
			// The store skipped this record: its id was taken by a record
			// that does not keep this file (one released, say). Its bytes
			// are touched no further; they keep their landed name, which
			// the next start checks again.
			b.p.log.Error("a held file's record was not written, since its id is taken by another; the file keeps its landed name",
				"record", it.d.hold.ID)
			continue
		}
		b.p.stats.Held.Add(1)
		if !it.d.hold.ContentKept {
			// A record that keeps no bytes: they go now that it is
			// written. A crash first leaves the landed file with no
			// row keeping it; a restart checks it again, writes the
			// same record (its id is made from the file's), and
			// removes it.
			if err := b.p.area.Remove(it.l.file.Path); err != nil {
				b.p.log.Warn("the bytes of a file held without them could not be removed; a restart removes them", "reason", safe(err))
			}
			continue
		}
		b.commitName(it.l)
	}
}

// writeReceived records the received files. A batch is all or none in the
// store, so one whose reception closed meanwhile (ErrReceptionClosed) is
// split by reception: the others are written, and the files of the closed
// one are checked again, which finds them the study's next arrival. Before
// the write, the catalog is asked whether it already holds each file
// (CheckDuplicates): a file it holds under the same UID and checksum is
// still recorded, so its reception counts it received and its archive step
// counts it a duplicate, but its bytes are let go once its row is written,
// since nothing will ever be written from them.
func (b *batcher) writeReceived(ctx context.Context, items []batchItem) {
	early := b.earlyDuplicates(ctx, items)
	files := make([]tenant.ReceivedFile, len(items))
	for i, it := range items {
		files[i] = *it.d.received
	}
	b.p.at("batch.before-add")
	added, err := b.p.store.AddReceivedFiles(ctx, files, b.p.now(), nil)
	if errors.Is(err, tenant.ErrReceptionClosed) && len(items) > 1 {
		byReception := map[string][]batchItem{}
		var order []string
		for _, it := range items {
			id := it.d.received.ReceptionID
			if _, ok := byReception[id]; !ok {
				order = append(order, id)
			}
			byReception[id] = append(byReception[id], it)
		}
		if len(order) > 1 {
			for _, id := range order {
				b.writeReceived(ctx, byReception[id])
			}
			return
		}
	}
	if errors.Is(err, tenant.ErrReceptionClosed) {
		closed := items[0].d.received.ReceptionID
		b.p.receptions.drop(closed)
		var again []batchItem
		for _, it := range items {
			d, cerr := b.p.decide(ctx, &it.l)
			if cerr != nil || (d.received != nil && d.received.ReceptionID == closed) {
				// No open reception is known for it: the closed one
				// takes nothing more. Its first failure goes with it into
				// the study's next reception, whose grace is then shorter,
				// or over: a file holds receptions open for one grace in
				// all (awaiting), not for one in each.
				b.later(it.l, it.since)
				continue
			}
			// Counted against the reception it was decided for now while
			// it is written, so that reception's quiet step waits for it.
			a := batchItem{l: it.l, d: d, since: it.since}
			b.track(&a)
			again = append(again, a)
		}
		if len(again) > 0 {
			b.flush(ctx, again)
			b.done(again)
		}
		return
	}
	if fault.KindOf(err) == fault.Invalid {
		// The database refused the rows as they are, which no retry
		// changes: a batch is split so the others are written, and a file
		// refused alone is held, its bytes kept, rather than tried again
		// every retry interval for ever.
		if len(items) > 1 {
			for _, it := range items {
				b.writeReceived(ctx, []batchItem{it})
			}
			return
		}
		b.holdRefused(ctx, items[0], err)
		return
	}
	if err != nil {
		b.p.log.Warn("received files could not be recorded; they are kept and tried again", "files", len(items), "reason", safe(err))
		for _, it := range items {
			b.retryItem(it)
		}
		return
	}
	b.p.at("batch.after-add")
	var places []string
	if added < len(items) {
		places = b.placesOf(ctx, files)
	}
	for i, it := range items {
		if places != nil && places[i] != "" && places[i] != it.l.file.Path {
			// The store skipped it: its reception already has a received
			// file of this UID and checksum, a copy sent again before
			// the first was acknowledged.
			b.settleSecond(it.l, places[i], early[i])
			continue
		}
		b.p.stats.Recorded.Add(1)
		if early[i] {
			b.p.stats.EarlyDuplicates.Add(1)
			if err := b.p.area.Remove(it.l.file.Path); err != nil {
				b.p.log.Warn("the bytes of a file the catalog holds could not be removed; a restart removes them", "reason", safe(err))
				b.commitName(it.l)
			}
			continue
		}
		b.commitName(it.l)
	}
}

// holdRefused holds a decided file whose row the database refused for good
// (QuarantineRecordRefused), with the UIDs its decision read, its bytes
// kept for a person to release once what refused it is mended, or reject.
func (b *batcher) holdRefused(ctx context.Context, it batchItem, err error) {
	b.p.log.Error("a received file's record was refused by the database; the file is held", "reason", safe(err))
	d := b.p.holdAtReceive(it.l, tenant.QuarantineRecordRefused, nil, nil)
	f := it.d.received
	d.hold.SOPInstanceUID, d.hold.SOPClassUID, d.hold.StudyUID, d.hold.SeriesUID = f.SOPInstanceUID, f.SOPClassUID, f.StudyUID, f.SeriesUID
	d.hold.TransferSyntaxUID, d.hold.ReceptionID = f.TransferSyntaxUID, f.ReceptionID
	b.writeHolds(ctx, []batchItem{{l: it.l, d: d, since: it.since}})
}

// earlyDuplicates asks the catalog about each file and returns, by index,
// those it holds under the same UID, study, series and checksum, but those
// whose instance a scrub marked damaged. A failure to ask answers none: the
// claim is the authority, and decides them later.
func (b *batcher) earlyDuplicates(ctx context.Context, items []batchItem) []bool {
	out := make([]bool, len(items))
	qs := make([]tenant.DuplicateQuery, len(items))
	for i, it := range items {
		f := it.d.received
		qs[i] = tenant.DuplicateQuery{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256}
	}
	ds, err := b.p.store.CheckDuplicates(ctx, qs)
	if err != nil || len(ds) != len(items) {
		return out
	}
	var same []string
	for i, d := range ds {
		out[i] = d.Kind == tenant.SameFile
		if out[i] {
			same = append(same, qs[i].SOPInstanceUID)
		}
	}
	if len(same) == 0 {
		return out
	}
	// The same file as an instance a scrub marked damaged keeps its bytes:
	// the archive step holds it as one that repairs the instance. A failure
	// to ask keeps every one: the archive step decides.
	marks, err := b.p.store.DamagedInstances(ctx, same)
	for i := range out {
		if _, marked := marks[qs[i].SOPInstanceUID]; out[i] && (err != nil || marked) {
			out[i] = false
		}
	}
	return out
}

// commitName gives a file whose row has committed its recorded name. A
// failure leaves the landed name, which a restart commits.
func (b *batcher) commitName(l landed) {
	if err := b.p.area.Commit(l.file.Path); err != nil {
		b.p.log.Warn("a recorded file keeps its landed name until a restart", "reason", safe(err))
	}
}

// heldAsWritten reports whether the store holds the record rec as this
// batch wrote it, for the bytes at path: held, keeping its bytes (and at
// path) when rec does. A record the store skipped as already held is the
// same record when it is, since its id is made from the file's, and another
// one when its id was taken by a record in another state.
func (b *batcher) heldAsWritten(ctx context.Context, rec tenant.QuarantinedFile, path string) bool {
	q, err := b.p.store.QuarantinedFile(ctx, rec.ID)
	if err != nil {
		return false
	}
	if q.State != tenant.QuarantineHeld || q.ContentKept != rec.ContentKept {
		return false
	}
	return !rec.ContentKept || q.Incoming == path
}
