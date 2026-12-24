// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The ends of storage commitments outside their report: a request whose
// receiver, or whose receiver's block, is gone, or whose receiver stays
// disabled past its time, is ended undelivered, its sealed request, its
// transaction key and its decisions removed with it, so nothing a
// requestor sent outlives the request, and a receiver made later under the
// same name takes over nothing.

// endInTx ends the commitment id in state: its sealed request, its
// transaction key and its decisions removed, its counts what was decided
// (what was not, failed), next attempt cleared. It returns the event of its
// end and the commitment as ended. The caller has read it open.
func endInTx(ctx context.Context, tx SendingTx, d SendingDialect, id string, state tenant.CommitmentState, onAssociation bool, lastError string,
	now time.Time) (tenant.EventRecord, tenant.CommitmentRecord, error) {
	var committed int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM commitment_instances WHERE commitment_id = ? AND state = 'committed'`, []any{id},
		&committed); err != nil {
		return tenant.EventRecord{}, tenant.CommitmentRecord{}, err
	}
	if len(lastError) > master.MaxAuditFieldLength {
		lastError = lastError[:master.MaxAuditFieldLength]
	}
	if _, err := tx.Exec(ctx, `UPDATE commitments SET state = ?, request = NULL, transaction_key = '', ended_at = ?, next_attempt = NULL,
		last_error = ?, committed = ?, failed = instances - ? WHERE id = ?`, string(state), d.Time(now), lastError, committed, committed, id); err != nil {
		return tenant.EventRecord{}, tenant.CommitmentRecord{}, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM commitment_instances WHERE commitment_id = ?`, id); err != nil {
		return tenant.EventRecord{}, tenant.CommitmentRecord{}, err
	}
	out, err := commitmentIn(ctx, tx, id, "", false)
	if err != nil {
		return tenant.EventRecord{}, tenant.CommitmentRecord{}, err
	}
	ev, err := tenant.CommitmentAnsweredEvent(out, onAssociation, now)
	return ev, out, err
}

// EndOpenCommitments ends undelivered, with reason, every commitment of the
// receiver that has not ended, with their events, in tx: the transaction
// that removes the receiver or its commitment block. A driver calls it
// last in that change but for its audit entry.
func EndOpenCommitments(ctx context.Context, tx SendingTx, d SendingDialect, receiver, reason string, now time.Time) error {
	var ids []string
	if err := tx.Query(ctx, `SELECT id FROM commitments WHERE receiver = ? AND state IN ('pending', 'reporting') ORDER BY id`, []any{receiver},
		func(r Row) error {
			var id string
			err := r.Scan(&id)
			ids = append(ids, id)
			return err
		}); err != nil {
		return err
	}
	events := make([]tenant.EventRecord, 0, len(ids))
	for _, id := range ids {
		ev, _, err := endInTx(ctx, tx, d, id, tenant.CommitmentUndelivered, false, reason, now)
		if err != nil {
			return err
		}
		events = append(events, ev)
	}
	return tx.WriteEvents(ctx, events...)
}

// The phrases a commitment ended by the store records.
const (
	phraseReceiverGone = "the receiver, or its commitment block, was removed before the report was sent"
	phraseDisabled     = "the receiver stayed disabled past the request's time and a day"
)

// PhraseCommitmentsEnded is what a driver ends a receiver's open
// commitments with when it removes the receiver or its block.
const PhraseCommitmentsEnded = phraseReceiverGone

// phraseSuperseded is what a commitment is ended with when its requestor's
// retry of the same Transaction UID takes its place.
const phraseSuperseded = "the requestor asked again with the same Transaction UID before this request was answered"

// supersedeInTx ends undelivered, with their events, the commitments the
// request s may take the place of (tenant.CommitmentStart.SupersedeBefore):
// those of its receiver, Transaction UID and Calling AE Title that have not
// ended and were taken before that instant. A retry of a request whose
// N-ACTION response was never sent, as a crash between keeping it and
// answering it leaves, is then accepted at once; a request of another
// Calling AE Title, or one taken since the instant, still holds the
// Transaction UID (PS3.4 J.3.2: the UID is the requestor's to keep unique).
//
// A request whose Calling AE Title is empty (one that was not a valid title is
// kept with none) supersedes nothing: two callers with invalid titles would
// share that identity, and one could end the other's request.
//
// Like the sweep's ends, this one writes its event but no audit entry: an
// entry needs an id the service makes, and the store is given only the audit
// entry of the request that is kept, which records the retry itself.
func supersedeInTx(ctx context.Context, tx SendingTx, k Sending, s tenant.CommitmentStart) error {
	if s.SupersedeBefore.IsZero() || s.CallingAE == "" {
		return nil
	}
	var ids []string
	if err := tx.Query(ctx, `SELECT id FROM commitments WHERE receiver = ? AND transaction_key = ? AND calling_ae = ?
		AND state IN ('pending', 'reporting') AND requested_at < ? ORDER BY id`+k.D.Lock,
		[]any{s.Receiver, s.TransactionKey, s.CallingAE, k.D.Time(s.SupersedeBefore)}, func(r Row) error {
			var id string
			err := r.Scan(&id)
			ids = append(ids, id)
			return err
		}); err != nil {
		return err
	}
	events := make([]tenant.EventRecord, 0, len(ids))
	for _, id := range ids {
		ev, _, err := endInTx(ctx, tx, k.D, id, tenant.CommitmentUndelivered, false, phraseSuperseded, s.Now)
		if err != nil {
			return err
		}
		events = append(events, ev)
	}
	return tx.WriteEvents(ctx, events...)
}

// CommittedInstances implements tenant.Commitments.
func (k Sending) CommittedInstances(ctx context.Context, id string) ([]tenant.CommittedInstance, error) {
	if err := master.ValidateID("commitment id", id); err != nil {
		return nil, err
	}
	var out []tenant.CommittedInstance
	err := k.Host.Read(ctx, "the commitment's instances cannot be read", func(tx SendingTx) error {
		out = nil
		if _, err := commitmentIn(ctx, tx, id, "", false); err != nil {
			return err
		}
		return tx.Query(ctx, `SELECT ci.seq, ci.sop_instance_uid, s.patient_label, s.study_label, s.label
			FROM commitment_instances ci JOIN instances i ON i.sop_instance_uid = ci.sop_instance_uid JOIN series s ON s.id = i.series_id
			WHERE ci.commitment_id = ? AND ci.state = 'committed' ORDER BY ci.seq`, []any{id}, func(r Row) error {
			var c tenant.CommittedInstance
			var seq int64
			err := r.Scan(&seq, &c.SOPInstanceUID, &c.Series.Patient, &c.Series.Study, &c.Series.Series)
			c.Seq = int(seq)
			out = append(out, c)
			return err
		})
	})
	return out, err
}

// FailCommitmentInstances implements tenant.Commitments.
func (k Sending) FailCommitmentInstances(ctx context.Context, id string, seqs []int, reason uint16) error {
	if err := master.ValidateID("commitment id", id); err != nil {
		return err
	}
	if reason == 0 {
		return fault.New(fault.Invalid, "an instance fails with a Failure Reason")
	}
	return k.Host.Write(ctx, "the commitment's instances cannot be failed", func(tx SendingTx) error {
		r, err := commitmentIn(ctx, tx, id, k.D.Lock, false)
		if err != nil {
			return err
		}
		if r.State != tenant.CommitmentReporting {
			return nil
		}
		for _, seq := range seqs {
			if _, err := tx.Exec(ctx, `UPDATE commitment_instances SET state = 'failed', reason = ?
				WHERE commitment_id = ? AND seq = ? AND state = 'committed'`, int64(reason), id, int64(seq)); err != nil {
				return err
			}
		}
		var committed int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM commitment_instances WHERE commitment_id = ? AND state = 'committed'`, []any{id},
			&committed); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE commitments SET committed = ?, failed = instances - ? WHERE id = ?`, committed, committed, id)
		return err
	})
}

// SweepCommitments implements tenant.Commitments.
func (k Sending) SweepCommitments(ctx context.Context, now time.Time) (int64, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	var ended int64
	err := k.Host.Write(ctx, "the commitments cannot be swept", func(tx SendingTx) error {
		ended = 0
		if _, err := tx.Exec(ctx, `DELETE FROM commitments WHERE state IN ('reported', 'undelivered') AND ended_at < ?`,
			k.D.Time(now.Add(-tenant.CommitmentKeep))); err != nil {
			return err
		}
		type open struct {
			id, receiver string
			deadline     DBTime
		}
		var list []open
		if err := tx.Query(ctx, `SELECT id, receiver, deadline FROM commitments WHERE state IN ('pending', 'reporting') ORDER BY id`+k.D.Lock, nil,
			func(r Row) error {
				var o open
				err := r.Scan(&o.id, &o.receiver, &o.deadline)
				list = append(list, o)
				return err
			}); err != nil {
			return err
		}
		type served struct{ found, block, enabled bool }
		receivers := map[string]served{}
		var events []tenant.EventRecord
		for _, o := range list {
			s, read := receivers[o.receiver]
			if !read {
				var config string
				found, err := tx.QueryRow(ctx, `SELECT enabled, config FROM receivers WHERE name = ?`, []any{o.receiver}, &s.enabled, &config)
				if err != nil {
					return err
				}
				if found {
					var c dimseConfig
					if err := FromJSON(config, &c); err != nil {
						return err
					}
					s.found, s.block = true, c.Commitment != nil
				}
				receivers[o.receiver] = s
			}
			reason := ""
			switch {
			case !s.found || !s.block:
				reason = phraseReceiverGone
			case !s.enabled && o.deadline.T.Add(24*time.Hour).Before(now):
				reason = phraseDisabled
			default:
				continue
			}
			ev, _, err := endInTx(ctx, tx, k.D, o.id, tenant.CommitmentUndelivered, false, reason, now)
			if err != nil {
				return err
			}
			events = append(events, ev)
			ended++
		}
		return tx.WriteEvents(ctx, events...)
	})
	return ended, err
}

// CommitmentReady implements tenant.Commitments.
func (k Sending) CommitmentReady(ctx context.Context, id string, protected bool, now time.Time) (bool, error) {
	if err := master.ValidateID("commitment id", id); err != nil {
		return false, err
	}
	cond := heldWholeSQL
	if protected {
		cond += protectedSQL
	}
	var ready bool
	err := k.Host.Read(ctx, "the commitment cannot be read", func(tx SendingTx) error {
		var state string
		var deadline DBTime
		found, err := tx.QueryRow(ctx, `SELECT state, deadline FROM commitments WHERE id = ?`, []any{id}, &state, &deadline)
		if err != nil || !found {
			ready = false
			return err
		}
		if state != string(tenant.CommitmentPending) || !now.Before(deadline.T) {
			ready = true
			return nil
		}
		var left int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM commitment_instances WHERE commitment_id = ? AND state = 'pending' AND NOT (`+cond+`)`,
			[]any{id}, &left); err != nil {
			return err
		}
		ready = left == 0
		return nil
	})
	return ready, err
}

// CommitmentMark implements tenant.Commitments: the newest event's id,
// which every reception step and correction writes, and the series the
// replicas hold in step, which a protected commitment waits on. Two equal
// marks mean nothing a decision reads has been added between them.
func (k Sending) CommitmentMark(ctx context.Context) (string, error) {
	var mark string
	err := k.Host.Read(ctx, "the catalog's mark cannot be read", func(tx SendingTx) error {
		var last, inStep int64
		if _, err := tx.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM events`, nil, &last); err != nil {
			return err
		}
		if _, err := tx.QueryRow(ctx, `SELECT coalesce(sum(in_step), 0) FROM replica_totals`, nil, &inStep); err != nil {
			return err
		}
		mark = strconv.FormatInt(last, 10) + "/" + strconv.FormatInt(inStep, 10)
		return nil
	})
	return mark, err
}

// SeriesSOPClasses implements tenant.SeriesClasses.
func (k Sending) SeriesSOPClasses(ctx context.Context, series label.Path) (map[string]string, error) {
	out := map[string]string{}
	err := k.Host.Read(ctx, "the series' SOP classes cannot be read", func(tx SendingTx) error {
		clear(out)
		return tx.Query(ctx, `SELECT i.sop_instance_uid, i.sop_class_uid
			FROM series s JOIN instance_search i ON i.series_id = s.id
			WHERE s.patient_label = ? AND s.study_label = ? AND s.label = ? AND i.sop_class_uid IS NOT NULL AND i.sop_class_uid <> ''`,
			[]any{series.Patient, series.Study, series.Series}, func(r Row) error {
				var uid, class string
				if err := r.Scan(&uid, &class); err != nil {
					return err
				}
				out[uid] = class
				return nil
			})
	})
	return out, err
}
