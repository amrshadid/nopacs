// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"iter"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// CountVerifications replaces a's comparison of secrets with one that counts
// its calls and then compares as before, and returns the count so far. It is
// the seam a test uses to show that a key with an unknown id costs the same
// comparison as a wrong secret.
func CountVerifications(a *Access) func() int {
	var n atomic.Int64
	a.seams.verify = func(sec string, stored []byte) bool {
		n.Add(1)
		return secret.VerifyAPISecret(sec, stored)
	}
	return func() int { return int(n.Load()) }
}

// WaitForWorkersAfterCancel makes a's Close, when its deadline passes, wait
// after canceling the workers' writes until both workers have returned,
// before it counts what they held. A worker that honors the cancel then
// settles what it held first: the order in which a write cut short by Close
// would be counted twice, or in another count, if Close counted wrongly.
func WaitForWorkersAfterCancel(a *Access) {
	a.seams.afterCancel = func() {
		<-a.marksDone
		<-a.auditDone
	}
}

// HoldKeyRequestAnswers replaces a's wait for RequestKey's floor with one
// that waits for nothing and notes the time the answer was to be held
// until, and returns those times so far, one per call that waited.
func HoldKeyRequestAnswers(a *Access) func() []time.Time {
	var mu sync.Mutex
	var held []time.Time
	a.seams.holdUntil = func(_ context.Context, until time.Time) {
		mu.Lock()
		defer mu.Unlock()
		held = append(held, until)
	}
	return func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Time(nil), held...)
	}
}

// ExpiryRounds returns how many rounds a's expiry worker has finished, so a
// test can wait for rounds instead of for time.
func ExpiryRounds(a *Access) int64 { return a.expiry.rounds.Load() }

// SweepKeyRequests runs one sweep of a's key requests now, as the expiry
// worker does every KeyRequestInterval, so a test need not wait for it.
func SweepKeyRequests(a *Access) { a.sweepKeyRequests() }

// CodeDigest returns the digest a keeps of a key request's code, so a test
// can show the master holds that and nothing a copy of it could confirm a
// guess with. It digests with the key file's highest version, the one a
// request made now keeps.
func CodeDigest(a *Access, code string) ([]byte, error) {
	return a.codeDigest(code, a.keys.SealVersion())
}

// ReadsRounds returns how many times a has read audit.reads, so a test can
// wait for a read instead of for time.
func ReadsRounds(a *Access) int64 { return a.reads.rounds.Load() }

// CountWrites folds the reads of objects, read by read in order, each
// every after the one before, with the given window, and returns how many
// entries were written, before the last runs were ended and in all, and how
// many reads they stand for: a day of a screen's reads without a day of
// checks.
func CountWrites(objects iter.Seq[string], every, window time.Duration) (before, entries, stoodFor int) {
	var f repeatFolds
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	count := func(out []auditItem) {
		for _, it := range out {
			n, _ := strconv.Atoi(it.entry.Details[DetailRepeated])
			entries, stoodFor = entries+1, stoodFor+1+n
		}
	}
	for o := range objects {
		if w, folded := f.add(clock, auditItem{entry: master.AuditEntry{Method: "GetStatus", Object: o, Outcome: master.OutcomeDone}}, nil, window); !folded {
			count([]auditItem{w.it})
		}
		now = now.Add(every)
	}
	count(f.ended(clock, false))
	before = entries
	count(f.ended(clock, true))
	return before, entries, stoodFor
}

// MaxRepeatFolds is how many runs of repeated reads are remembered.
const MaxRepeatFolds = maxRepeatFolds

// RunsKeepWallTime reports whether the times of a run read with clock hold
// no monotonic reading, in which case the time since is the wall clock's.
func RunsKeepWallTime(clock func() time.Time) bool {
	var f repeatFolds
	for range 2 {
		f.add(clock, auditItem{}, nil, RepeatWindow)
	}
	for _, r := range f.reads {
		if strings.Contains(r.written.String()+r.last.String(), "m=") {
			return false
		}
	}
	return !strings.Contains(wallClock(clock).String(), "m=")
}

// LastGivenOut is when a's runs of repeated reads last gave an entry to be
// written, so a test can wait for that instead of for time.
func LastGivenOut(a *Access) (last time.Time) {
	a.repeats.mu.Lock()
	defer a.repeats.mu.Unlock()
	for _, r := range a.repeats.reads {
		if r.written.After(last) {
			last = r.written
		}
	}
	return last
}
