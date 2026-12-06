// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"time"
)

// RequestKeyFloor is the least time RequestKey takes to answer a request
// that names a tenant, from the call's start. Without it the refusals that
// answer the same bytes for a tenant not listed, one that does not exist,
// one the address is outside the networks of and one that is full differ in
// their time, and so does a request made: a name not listed is refused
// without a read of the master, a listed tenant outside its networks after
// one, a full tenant after a transaction, and a request made after two
// HMACs and a transaction, a few tenths of a millisecond apart, which a
// caller can average out over many calls to learn which tenants are listed.
// 250 ms is far above the slowest of those paths on a loaded Postgres, and
// costs nothing to a person who asks for a key once.
const RequestKeyFloor = 250 * time.Millisecond

// holdAnswer waits until RequestKeyFloor has passed since start, or ctx
// ends, whichever is first. It holds no connection, transaction or lock:
// every read and write of the call is done before it waits.
func (a *Access) holdAnswer(ctx context.Context, start time.Time) {
	until := start.Add(RequestKeyFloor)
	if a.seams.holdUntil != nil {
		a.seams.holdUntil(ctx, until)
		return
	}
	d := time.Until(until)
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
