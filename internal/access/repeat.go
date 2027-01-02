// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"crypto/sha256"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// RepeatWindow is how long a read of the same request, from a caller that
// marked it repeated (Request.RepeatedReads) or given by a service that says
// it may be one (RecordRepeatTo), is folded after the one written: a screen
// that reads a status every few seconds writes one entry an hour for it, with
// the count of the reads folded since.
const RepeatWindow = time.Hour

// PollWindow is RepeatWindow for the polls of a key request's status
// (foldPoll). It stays a minute: a poll comes from a caller that holds no
// key yet, whose every state an administrator may be watching while
// deciding, and a request lives hours at most, so an hour's fold would
// leave little of it in the log and save little.
const PollWindow = time.Minute

// RepeatGap is how long a run of identical reads may pause and still be one
// run. A read that comes later is a new first read with its own entry, so the
// log tells two sittings at a screen apart; and a run with no read for this
// long is over, and its last read is written with the count. It is several
// times the minute between two reads of a screen nobody touches, so such a
// screen stays one run.
const RepeatGap = 5 * time.Minute

// DetailRepeated is the detail an entry carries when reads were folded into
// it: how many identical reads the caller made since the last entry of that
// read was written, not counting this one.
const DetailRepeated = "repeated_reads"

// maxRepeatFolds bounds the reads remembered for folding. Past it the runs
// read longest ago are ended early, each written with its count, and their
// next read is written in full: a bound on memory costs only entries, never
// a read unrecorded.
const maxRepeatFolds = 4096

// maxEndedRuns bounds the entries of ended runs that wait for the writer, which
// takes them at its next round. They are this many only while a log does not
// answer; then no more runs are ended to make room, and a read that needs room
// is written in full.
const maxEndedRuns = maxRepeatFolds

// repeatFolds is the reads folded so far, by what makes two reads the same:
// the caller, the address it called from, the whole request message (its
// digest, RepeatOf) and all its entry says. The entry alone would not do: it
// leaves values out on purpose (a search's patient, the instances of a
// fetch), and two reads that differ in them are two reads. So a folded entry
// hides only how often the same thing was read, which its count tells. The
// counts are kept in memory, as the counts of failed calls are: a run's is
// written when the run ends and when the server stops in order (Close), and
// lost when the server is killed.
//
// Reads are never lost between the two: every read folded here is in the
// entry of a run, in a run's count, or, when no log took its entry, in
// AuditStats.
type repeatFolds struct {
	mu sync.Mutex
	// reads is keyed by a digest, so a read is held in memory once, as its
	// entry, and not a second time as the key, and no request's value is.
	reads map[repeatKey]*repeatRun
	// over holds the entries that ended runs, until the writer takes them.
	// They do not go through the queue of the request that came upon them,
	// which another caller may have made.
	over []auditItem
	// inFull counts, by a tenant's id, the callers that have that tenant's
	// reads written and none folded now (WriteRepeatsInFull).
	inFull map[string]int
	// closed is set once the writer has taken the last runs: nothing would
	// write a read folded after that, so none is.
	closed bool
}

// repeatRun is a run of one read being folded.
type repeatRun struct {
	// tenant is the id of the tenant whose log the run is written to, empty
	// for the installation's.
	tenant string
	// written is when the run's last entry was written, last when it was
	// last read.
	written, last time.Time
	// folded is how many reads no entry holds yet. The last of them is held
	// whole, to be the entry that ends the run.
	folded uint64
	held   auditItem
	// due says an entry of the run found no room, so the next read is
	// written whatever the window.
	due bool
}

// over reports whether the run has ended by now. A clock set back ends it
// too: how long ago it was read is then unknown.
func (r *repeatRun) over(now time.Time) bool {
	return now.Before(r.last) || now.Sub(r.last) >= RepeatGap
}

// foldMarks is what the copies of a marked request's Decision share: the
// digest of the request, whether it read several messages or its handler
// asked for its entry (WriteInFull), and what became of its entries.
type foldMarks struct {
	request         atomic.Pointer[[sha256.Size]byte]
	several, inFull atomic.Bool
	folded, written atomic.Bool
}

// RepeatOf gives a request marked repeated the digest of its message, which
// must cover everything the request asks for: two requests with one digest
// are taken as the same read, whatever their entries leave out. Without it
// nothing is folded, and neither is a request given two, which read more than
// one message. The digest stays in memory: no entry, log line or answer holds
// it. On any other request it does nothing.
func (d Decision) RepeatOf(digest [sha256.Size]byte) {
	if d.repeats != nil && !d.repeats.request.CompareAndSwap(nil, &digest) {
		d.repeats.several.Store(true)
	}
}

// WriteInFull says the request's answer holds what every reading of must show
// in the log, such as names, so it is never counted instead of written,
// though its method may be. A handler says it before it puts such a value in
// its answer, and so before it records the request. It cannot be taken back,
// and holds for every copy of d.
func (d Decision) WriteInFull() {
	if d.repeats != nil {
		d.repeats.inFull.Store(true)
	}
}

// RepeatsReads reports whether the request is marked repeated, so a server
// takes the digest of no other.
func (d Decision) RepeatsReads() bool { return d.repeats != nil }

// Folded reports whether the request was a repeated read that succeeded and
// was only counted, with no entry of its own written: the server then says
// it in its own log no louder. The zero Decision, and any request not marked
// repeated, reports false.
func (d Decision) Folded() bool {
	return d.repeats != nil && d.repeats.folded.Load() && !d.repeats.written.Load()
}

// fold hands the entry of it to the writer, unless the request d marked its
// reads repeated, succeeded (Record and RecordTo are not given changes) and
// is folded into the run of that read, in which case it is counted.
func (a *Access) fold(d Decision, it auditItem) {
	if d.repeats == nil {
		a.enqueueRecord(it.sink, it.entry, d.done)
		return
	}
	request := d.repeats.request.Load()
	if request == nil || d.repeats.several.Load() || d.repeats.inFull.Load() || it.entry.Outcome != master.OutcomeDone {
		d.repeats.written.Store(true)
		a.enqueueRecord(it.sink, it.entry, d.done)
		return
	}
	if a.foldInto(it, request[:], RepeatWindow, d.done) {
		d.repeats.folded.Store(true)
	} else {
		d.repeats.written.Store(true)
	}
}

// foldPoll is fold for an entry that is folded whatever its outcome: the
// polls of a key request's status, which a waiting client makes every few
// seconds for hours, answered the same each time (a state, or slow_down).
// Only a change of what is answered writes an entry before PollWindow ends. A
// poll asks for nothing but the request its entry names, so its entry is all
// of what it read.
func (a *Access) foldPoll(e master.AuditEntry) {
	a.foldInto(auditItem{sink: a.store, entry: e}, nil, PollWindow, nil)
}

// foldInto counts it in its run, or hands it to the writer with the run's
// count, and reports whether it was only counted. An entry the writer has no
// room for goes back into its run, to be written with the next read or at the
// run's end; it is dropped, and counted with the reads it stands for, only
// when the run is gone.
func (a *Access) foldInto(it auditItem, request []byte, window time.Duration, done <-chan struct{}) bool {
	w, folded := a.repeats.add(a.clock, it, request, window)
	if folded {
		return true
	}
	if !a.offer(w.it, done) && !a.repeats.putBack(w) {
		a.auditAcct.add(auditDroppedRecords, readsOf(w.it.entry))
	}
	return false
}

// toWrite is an entry add gave out to be written, and the run it was given
// out of; no run for one that is not folded at all.
type toWrite struct {
	it  auditItem
	key repeatKey
	run *repeatRun
}

// add counts the read it in its run, and returns it to be written, with the
// run's count, when it was not only counted. A first read is written, and
// one that comes window after the run's last entry, or after an entry that
// found no room. The clock is read under the lock, so two requests
// at once cannot be counted in an order that looks like a clock set back.
func (f *repeatFolds) add(clock func() time.Time, it auditItem, request []byte, window time.Duration) (w toWrite, folded bool) {
	if len(it.entry.Details) >= master.MaxAuditDetails {
		// No room to say how many were folded, so none is.
		return toWrite{it: it}, false
	}
	id := tenantOf(it.sink)
	key := keyOf(it.entry, id, request)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.inFull[id] > 0 {
		return toWrite{it: it}, false
	}
	if f.reads == nil {
		f.reads = make(map[repeatKey]*repeatRun)
	}
	now := wallClock(clock)
	r, seen := f.reads[key]
	over, full := seen && r.over(now), !seen && len(f.reads) >= maxRepeatFolds
	if (over || full) && len(f.over)+maxRepeatFolds/4 > maxEndedRuns {
		// The runs that would end have no room to wait for the writer. They
		// stay, and this read is written on its own.
		return toWrite{it: it}, false
	}
	if over {
		f.end(key)
	}
	if full {
		f.evict()
	}
	if over || !seen {
		r = &repeatRun{tenant: id, written: now, last: now}
		f.reads[key] = r
		return toWrite{it: it, key: key, run: r}, false
	}
	r.last = now
	if !r.due && now.Sub(r.written) < window {
		r.folded++
		r.held = it
		return toWrite{}, true
	}
	it.entry = withRepeated(it.entry, r.folded)
	r.written, r.folded, r.held, r.due = now, 0, auditItem{}, false
	return toWrite{it: it, key: key, run: r}, false
}

// putBack returns to its run an entry the writer had no room for, with the
// reads it stands for, and reports whether the run is still there to take it.
// Reads folded since it was given out stay, the last of them still the one
// held.
func (f *repeatFolds) putBack(w toWrite) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w.run == nil || f.reads[w.key] != w.run {
		return false
	}
	if w.run.folded == 0 {
		// end writes the count anew over the one it carries.
		w.run.held = w.it
	}
	w.run.folded += uint64(readsOf(w.it.entry)) //nolint:gosec // G115: a count of reads, never negative.
	w.run.due = true
	return true
}

// end forgets the run of key. Its last read, with the count of those before
// it, waits for the writer.
func (f *repeatFolds) end(key repeatKey) {
	r := f.reads[key]
	delete(f.reads, key)
	if r.folded == 0 {
		return
	}
	it := r.held
	it.entry = withRepeated(it.entry, r.folded-1)
	f.over = append(f.over, it)
}

// evict ends the quarter of the runs read longest ago.
func (f *repeatFolds) evict() {
	keys := slices.SortedFunc(maps.Keys(f.reads), func(x, y repeatKey) int { return f.reads[x].last.Compare(f.reads[y].last) })
	for _, k := range keys[:maxRepeatFolds/4] {
		f.end(k)
	}
}

// ended ends the runs that are over and returns the entries of every run that
// ended since it was last called; with all, it ends every run, and nothing is
// folded from then on.
func (f *repeatFolds) ended(clock func() time.Time, all bool) []auditItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = f.closed || all
	if len(f.reads) > 0 {
		now := wallClock(clock)
		for k, r := range f.reads {
			if all || r.over(now) {
				f.end(k)
			}
		}
	}
	out := f.over
	f.over = nil
	return out
}

// TenantLog is a tenant's audit log that says whose it is, as every tenant's
// database does.
type TenantLog interface {
	Sink
	TenantID() string
}

// tenantOf returns the id of the tenant whose log sink is, empty for the
// installation's.
func tenantOf(sink Sink) string {
	if t, ok := sink.(TenantLog); ok {
		return t.TenantID()
	}
	return ""
}

// WriteRepeatsInFull ends every run of repeated reads of log's tenant, waits
// until their counts are written to log, and has each read of that tenant
// written, none counted, until resume is called. An export calls it before
// it seals the log it takes: a count still in memory would be added to the
// log left behind, and the one handed over would lack those reads. The runs
// end and the folding stops under one lock, so no read is counted between
// the two. When it fails, folding goes on as before.
func (a *Access) WriteRepeatsInFull(ctx context.Context, log TenantLog) (resume func(), err error) {
	id := log.TenantID()
	a.repeats.stop(id, log)
	resume = sync.OnceFunc(func() { a.repeats.resume(id) })
	if err := a.FlushAudit(ctx); err != nil {
		resume()
		return nil, err
	}
	return resume, nil
}

// stop ends the runs of the tenant id, their last entries to go to sink, and
// folds no read of it until resume. A run may hold the log as it was before
// the tenant's database was opened again, which takes no entry any more.
func (f *repeatFolds) stop(id string, sink Sink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inFull == nil {
		f.inFull = make(map[string]int)
	}
	f.inFull[id]++
	before := len(f.over)
	for k, r := range f.reads {
		if r.tenant == id {
			f.end(k)
		}
	}
	for i := range f.over[before:] {
		f.over[before+i].sink = sink
	}
}

// resume undoes one stop.
func (f *repeatFolds) resume(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inFull[id]--; f.inFull[id] <= 0 {
		delete(f.inFull, id)
	}
}

// wallClock reads clock without its monotonic reading, which stands still on
// some systems while the host sleeps: two sittings with a night of sleep
// between them would read as one.
func wallClock(clock func() time.Time) time.Time { return clock().Round(0) }

// readsOf is how many reads an entry stands for: itself and those folded
// into it. An entry no log takes is counted so.
func readsOf(e master.AuditEntry) int {
	n, err := strconv.Atoi(e.Details[DetailRepeated])
	if err != nil || n < 0 {
		return 1
	}
	return 1 + n
}

// readsOfAll is readsOf for several entries.
func readsOfAll(entries []master.AuditEntry) int {
	n := 0
	for _, e := range entries {
		n += readsOf(e)
	}
	return n
}

// withRepeated returns e with DetailRepeated n in place of any it has, none
// when n is 0, on a copy of its details.
func withRepeated(e master.AuditEntry, n uint64) master.AuditEntry {
	if _, has := e.Details[DetailRepeated]; n == 0 && !has {
		return e
	}
	d := make(map[string]string, len(e.Details)+1)
	maps.Copy(d, e.Details)
	delete(d, DetailRepeated)
	if n > 0 {
		d[DetailRepeated] = strconv.FormatUint(n, 10)
	}
	e.Details = d
	return e
}

// repeatKey is the digest of what makes two reads the same read.
type repeatKey [sha256.Size]byte

// keyOf returns the repeatKey of a request with the digest request and the
// entry e: who, from where, the request, the method, the tenant, by its id
// too since a tenant may be made again under the name of one removed, the object,
// every detail and the outcome, each length-prefixed so no two different
// reads write the same bytes. The address is without its port: a
// client that connects again has another port and is the same machine.
func keyOf(e master.AuditEntry, tenantID string, request []byte) repeatKey {
	var b strings.Builder
	part := func(s string) {
		b.WriteString(strconv.Itoa(len(s)))
		b.WriteByte(':')
		b.WriteString(s)
	}
	part(e.KeyID)
	part(e.LocalUser)
	host, _, err := net.SplitHostPort(e.RemoteAddress)
	if err != nil {
		// Behind a trusted proxy the address has no port.
		host = e.RemoteAddress
	}
	part(host)
	part(string(request))
	part(e.Method)
	part(e.TenantName)
	part(tenantID)
	part(e.Object)
	part(string(e.Outcome))
	part(e.Reason)
	for _, k := range slices.Sorted(maps.Keys(e.Details)) {
		part(k)
		part(e.Details[k])
	}
	return sha256.Sum256([]byte(b.String()))
}
