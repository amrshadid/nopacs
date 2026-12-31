// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldEvents is a transaction that keeps the events written in it for its
// caller to write last. The feed's lock is held from the first event to the
// commit: taken at the first of many labels, it would stop every other writer
// of the tenant meanwhile, and one that holds a prepared record and waits for
// the feed could wait for this transaction while it waits for that record.
type heldEvents struct {
	SendingTx
	events []tenant.EventRecord
}

// WriteEvents implements SendingTx: it keeps the events.
func (h *heldEvents) WriteEvents(_ context.Context, events ...tenant.EventRecord) error {
	h.events = append(h.events, events...)
	return nil
}

// inTx is a host whose changes are part of the transaction tx: what one
// writes is kept or undone with the rest of it.
type inTx struct {
	SendingHost
	tx SendingTx
}

// Write implements SendingHost.
func (h inTx) Write(_ context.Context, _ string, fn func(SendingTx) error) error { return fn(h.tx) }

// giveRetrieveLabels takes the labels of the retrieve q in the transaction
// that makes its job, each by GiveStudyLabels as an upload's are, and returns
// their events, for the caller to write with the job's. The first refused is
// answered by its place among them and ends the transaction, so no record is
// left of a retrieve that made no job. The caller's key is checked once, with
// the job's entry.
func (k Sending) giveRetrieveLabels(ctx context.Context, tx SendingTx, q tenant.RetrieveQueue) ([]tenant.EventRecord, error) {
	held := &heldEvents{SendingTx: tx}
	k.Host = inTx{SendingHost: k.Host, tx: held}
	for i, l := range q.Labels {
		if err := k.GiveStudyLabels(ctx, l.Study, !q.AsReceived, q.Minted, l.Audit, nil); err != nil {
			return nil, tenant.RetrieveLabelsRefused(i, err)
		}
	}
	return held.events, nil
}
