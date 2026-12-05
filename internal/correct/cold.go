// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// An instance delete's purge writes its series' manifest and metadata
// again on every copy, without the instance, and so reads them first. On a
// replica of the archive tier either may be held cold, and a read of it
// answers blob.ErrNotOnline until it is recalled; the purge, run again
// every cycle, would fail on it every cycle for as long as nobody recalled
// it. A purge is a person's confirmed removal, owed in
// full, so the purge asks for the object's recall itself, the server's own
// (tenant.Recalls.RequestRecalls with no audit entry: one row per object,
// joined when one is asked already), notes why it waits, and goes on once
// the object reads. Only these small objects are recalled: an instance's
// bytes are removed without being read. (A primary is never of the
// archive tier, so its own reads never meet a cold object.)

// reasonCold is the state reason a purge waits with while an object it
// reads is recalled.
const reasonCold = "an object it reads is held cold; its recall is requested"

// recallAsker is the part of the tenant's database that records recalls
// (tenant.Recalls).
type recallAsker interface {
	RequestRecalls(ctx context.Context, a tenant.RecallAsk) (tenant.RecallAsked, error)
}

// recallCold answers err as it is; when err is a read of key on the storage
// named that the storage holds cold, it first requests the object's recall
// and notes why c's purge waits. A recall that cannot be requested is
// logged: the purge is run again all the same, and asks again.
func (e *Engine) recallCold(ctx context.Context, c tenant.Correction, storage, key string, err error) error {
	if !errors.Is(err, blob.ErrNotOnline) {
		return err
	}
	e.note(ctx, c, reasonCold)
	ra, ok := e.cfg.Store.(recallAsker)
	if !ok {
		return err
	}
	if _, rerr := ra.RequestRecalls(ctx, tenant.RecallAsk{Storage: storage, Keys: []string{key}, Days: tenant.DefaultRecallDays,
		Now: e.now()}); rerr != nil {
		e.cfg.Log.Warn("a purge could not request the recall of an object it reads; it asks again when it is run again",
			"correction", c.ID, "storage", storage, "error", fault.Message(rerr))
	}
	return err
}
