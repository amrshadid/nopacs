// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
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

// LockOwner implements SendingTx: the lock each label asks for is held already,
// since QueueRetrieve took it before any row.
func (*heldEvents) LockOwner(context.Context, string, string) error { return nil }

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
	if err := k.lockLabeledStudies(ctx, tx, q.Labels); err != nil {
		return nil, err
	}
	held := &heldEvents{SendingTx: tx}
	k.Host = inTx{SendingHost: k.Host, tx: held}
	for i, l := range q.Labels {
		if err := k.GiveStudyLabels(ctx, l.Study, !q.AsReceived, q.Minted, l.Audit, nil); err != nil {
			return nil, tenant.RetrieveLabelsRefused(i, err)
		}
	}
	return held.events, nil
}

// lockLabeledStudies locks the waiting studies the labels could change, those of
// their UIDs and those of their labels, in the order of their ids and before
// any patient's row. A commit locks the study it fills and then that study's
// patient: a retrieve that changed a patient for one label and then asked for
// the study of another could wait for a commit that waits for it.
func (k Sending) lockLabeledStudies(ctx context.Context, tx SendingTx, labels []tenant.RetrieveLabels) error {
	if len(labels) == 0 {
		return nil
	}
	// Empty values, which no waiting study has, fill the places left, so this is
	// one statement however many labels there are: Rebind remembers each it is
	// given.
	const most = tenant.MaxRetrieveLabels
	args := make([]any, 3*most)
	for i := range args {
		args[i] = ""
	}
	for i, l := range labels {
		args[i], _ = l.Study.UID.JoinKeys()
		if l.Study.Label != "" {
			args[most+2*i], args[most+2*i+1] = label.Fold(l.Study.PatientLabel), label.Fold(l.Study.Label)
		}
	}
	return tx.Query(ctx, LabeledStudiesSQL+k.D.Lock, args, func(r Row) error {
		var id string
		return r.Scan(&id)
	})
}

// LabeledStudiesSQL reads the waiting studies of MaxRetrieveLabels digests
// or of as many pairs of folded labels, by id.
var LabeledStudiesSQL = `SELECT id FROM prepared_studies WHERE id IN (
	SELECT id FROM prepared_studies WHERE state = 'waiting' AND join_key IN (` + marks(tenant.MaxRetrieveLabels) + `)
	UNION ALL SELECT id FROM prepared_studies WHERE state = 'waiting' AND folded <> '' AND (patient_folded, folded) IN (VALUES (?, ?)` +
	strings.Repeat(", (?, ?)", tenant.MaxRetrieveLabels-1) + `)) ORDER BY id`
