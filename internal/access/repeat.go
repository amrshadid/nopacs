// SPDX-License-Identifier: Apache-2.0

package access

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// RepeatWindow is how long an identical read, from a caller that marked it
// repeated (Request.RepeatedReads), is folded after the one written: a
// screen that reads a status every few seconds writes one entry a minute
// for it, with the count of the reads folded since, instead of twelve.
const RepeatWindow = time.Minute

// DetailRepeated is the detail an entry carries when reads were folded into
// it: how many identical reads the caller made since the last entry of that
// read was written, not counting this one.
const DetailRepeated = "repeated_reads"

// maxRepeatFolds bounds the reads remembered for folding. Past it the oldest
// are forgotten, and their next read is written in full: a bound on memory
// costs only entries, never a read unrecorded.
const maxRepeatFolds = 4096

// repeatFolds is the reads folded so far, by what makes two reads the same:
// the caller, the method, the tenant, the object and every detail. Two reads
// that differ in any of these (another patient, another filter, another
// page) are never folded together, so a folded entry hides only how often
// the same thing was read, which its count tells. The counts are kept in
// memory, as the counts of failed calls are, and those of a read not repeated
// before the server stops are lost with it.
type repeatFolds struct {
	mu    sync.Mutex
	reads map[string]*repeatRead
}

// repeatRead is one read being folded: when its last entry was written, and
// how many identical reads were folded since.
type repeatRead struct {
	written time.Time
	folded  uint64
}

// fold decides whether the entry e of a request d, ended with outcome, is
// written: always, unless d marked its reads repeated, e is a read that
// succeeded (outcome done: Record and RecordTo are not given changes), and
// an identical read's entry was written within RepeatWindow, in which case
// it is counted for the next. A written entry carries DetailRepeated when
// reads were folded into it.
func (a *Access) fold(d Decision, outcome master.Outcome, e master.AuditEntry) (master.AuditEntry, bool) {
	if !d.repeats || outcome != master.OutcomeDone {
		return e, true
	}
	return a.foldRepeat(e)
}

// foldRepeat is fold for an entry that is folded whatever its outcome: the
// polls of a key request's status, which a waiting client makes every few
// seconds for hours, answered the same each time (a state, or slow_down).
// Only a change of what is answered writes an entry before the window ends.
func (a *Access) foldRepeat(e master.AuditEntry) (master.AuditEntry, bool) {
	key := repeatKey(e) + strconv.Itoa(len(e.Outcome)) + ":" + string(e.Outcome) + strconv.Itoa(len(e.Reason)) + ":" + e.Reason
	now := a.clock()
	f := &a.repeats
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads == nil {
		f.reads = make(map[string]*repeatRead)
	}
	r, seen := f.reads[key]
	if seen && now.Sub(r.written) < RepeatWindow && !now.Before(r.written) {
		r.folded++
		return e, false
	}
	if !seen {
		if len(f.reads) >= maxRepeatFolds {
			f.forget(now)
		}
		r = &repeatRead{}
		f.reads[key] = r
	}
	if r.folded > 0 && len(e.Details) < master.MaxAuditDetails {
		e.Details = maps.Clone(e.Details)
		if e.Details == nil {
			e.Details = map[string]string{}
		}
		e.Details[DetailRepeated] = strconv.FormatUint(r.folded, 10)
	}
	r.written, r.folded = now, 0
	return e, true
}

// forget drops the reads whose window has passed with nothing folded, and,
// when that is not enough, the half written longest ago; their folded
// counts, if any, are lost, as a restart loses them.
func (f *repeatFolds) forget(now time.Time) {
	for k, r := range f.reads {
		if now.Sub(r.written) >= RepeatWindow && r.folded == 0 {
			delete(f.reads, k)
		}
	}
	if len(f.reads) < maxRepeatFolds {
		return
	}
	keys := slices.SortedFunc(maps.Keys(f.reads), func(x, y string) int { return f.reads[x].written.Compare(f.reads[y].written) })
	for _, k := range keys[:len(keys)/2] {
		delete(f.reads, k)
	}
}

// repeatKey is what makes two reads the same read: who, the method, the
// tenant, the object and every detail, each length-prefixed so no two
// different reads write the same key.
func repeatKey(e master.AuditEntry) string {
	var b strings.Builder
	part := func(s string) {
		b.WriteString(strconv.Itoa(len(s)))
		b.WriteByte(':')
		b.WriteString(s)
	}
	part(e.KeyID)
	part(e.LocalUser)
	part(e.Method)
	part(e.TenantName)
	part(e.Object)
	for _, k := range slices.Sorted(maps.Keys(e.Details)) {
		part(k)
		part(e.Details[k])
	}
	return b.String()
}
