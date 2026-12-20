// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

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
// that waits for nothing and notes how long the answer was still to be held
// when the call reached it, and returns those times so far, one per call
// that waited.
func HoldKeyRequestAnswers(a *Access) func() []time.Duration {
	var mu sync.Mutex
	var held []time.Duration
	a.seams.holdUntil = func(_ context.Context, until time.Time) {
		mu.Lock()
		defer mu.Unlock()
		held = append(held, time.Until(until))
	}
	return func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Duration(nil), held...)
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
