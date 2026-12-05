// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The storage commitment requests a tenant's DIMSE receivers answer
// (tenant.Commitments, PS3.4 J.3), as SQL both drivers run: a row of
// commitments per request and a row of commitment_instances per instance it
// names, by the UID the receiver archives it under. A request is decided
// from the catalog itself (instances, instance_damage, and for a protected
// one the replicas' state of the series), so nothing is told of an arrival:
// whatever made the instance whole, a reception or a released quarantine
// record, counts.

// commitmentInsertBatch is how many instance rows one INSERT writes: a
// request of 20,000 is a hundred statements, not 20,000 round trips.
const commitmentInsertBatch = 200

// heldWholeSQL is the condition of an undecided instance row the catalog
// holds whole: in instances, and not marked damaged by a scrub or a read.
const heldWholeSQL = `EXISTS (SELECT 1 FROM instances i WHERE i.sop_instance_uid = commitment_instances.sop_instance_uid)
	AND NOT EXISTS (SELECT 1 FROM instance_damage dm WHERE dm.sop_instance_uid = commitment_instances.sop_instance_uid)`

// protectedSQL is the further condition of a protected commitment: every
// replica of the instance's storage holds its series in step, and none has
// the instance marked damaged.
const protectedSQL = ` AND NOT EXISTS (SELECT 1 FROM instances i JOIN series s ON s.id = i.series_id
		JOIN storages r ON r.replica_of = s.storage AND r.replica_of <> ''
		WHERE i.sop_instance_uid = commitment_instances.sop_instance_uid
		AND NOT EXISTS (SELECT 1 FROM replica_series rs WHERE rs.replica = r.name AND rs.series_uid = s.series_uid AND rs.state = 'in_step'))
	AND NOT EXISTS (SELECT 1 FROM replica_damage rd WHERE rd.sop_instance_uid = commitment_instances.sop_instance_uid)`

// commitmentColumns are the columns commitmentIn reads, in its order.
const commitmentColumns = `id, receiver, calling_ae, address, sender, protected, state, instances, committed, failed, requested_at,
	deadline, decided_at, ended_at, attempts, next_attempt, last_error`

// commitmentIn reads a commitment with the lock given, with its sealed
// request and decisions when full, or NotFound.
func commitmentIn(ctx context.Context, tx SendingTx, id, lock string, full bool) (tenant.CommitmentRecord, error) {
	var out tenant.CommitmentRecord
	var state string
	var requested, deadline, decided, ended, next DBTime
	var request []byte
	found, err := tx.QueryRow(ctx, `SELECT `+commitmentColumns+`, request FROM commitments WHERE id = ?`+lock, []any{id},
		&out.ID, &out.Receiver, &out.CallingAE, &out.Address, &out.Sender, &out.Protected, &state, &out.Instances, &out.Committed,
		&out.Failed, &requested, &deadline, &decided, &ended, &out.Attempts, &next, &out.LastError, &request)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no commitment with this id")
	}
	out.State = tenant.CommitmentState(state)
	out.RequestedAt, out.Deadline, out.DecidedAt, out.EndedAt, out.NextAttempt = requested.T, deadline.T, decided.T, ended.T, next.T
	if !full {
		return out, nil
	}
	out.Request = request
	if out.State == tenant.CommitmentPending {
		return out, nil
	}
	err = tx.Query(ctx, `SELECT state, reason FROM commitment_instances WHERE commitment_id = ? ORDER BY seq`, []any{id}, func(r Row) error {
		var s string
		var reason int64
		if err := r.Scan(&s, &reason); err != nil {
			return err
		}
		out.Decisions = append(out.Decisions, tenant.CommitmentDecision{Committed: s == "committed", Reason: uint16(reason)}) //nolint:gosec // G115: a Failure Reason, written from a uint16.
		return nil
	})
	return out, err
}

// StartCommitment implements tenant.Commitments.
func (k Sending) StartCommitment(ctx context.Context, s tenant.CommitmentStart, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	if err := s.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	caller := tenant.GroupCaller{CallingAETitle: s.CallingAE}
	if ap, err := netip.ParseAddrPort(s.Address); err == nil {
		caller.Address = ap.Addr().String()
	}
	ev, err := tenant.NewEvent(&tenant.CommitmentRequested{Receiver: s.Receiver, Commitment: s.ID, Caller: caller,
		Instances: int64(len(s.Instances)), Sender: s.Sender}, s.Now)
	if err != nil {
		return tenant.CommitmentRecord{}, err
	}
	var out tenant.CommitmentRecord
	err = k.Host.Write(ctx, "the commitment cannot be kept", func(tx SendingTx) error {
		if taken, err := exists(ctx, tx, `SELECT 1 FROM commitments WHERE id = ?`, s.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a commitment with this id exists")
		}
		if err := supersedeInTx(ctx, tx, k, s); err != nil {
			return err
		}
		if open, err := exists(ctx, tx, `SELECT 1 FROM commitments WHERE receiver = ? AND transaction_key = ? AND state IN ('pending', 'reporting')`,
			s.Receiver, s.TransactionKey); err != nil || open {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a commitment of this Transaction UID has not ended")
		}
		// What a receiver holds open is bounded, so requestors cannot make
		// its decision passes and its rows grow without end: past either
		// bound a request is refused, and asked again once some have ended.
		var open, instances int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(instances), 0) FROM commitments WHERE receiver = ? AND state IN ('pending', 'reporting')`,
			[]any{s.Receiver}, &open, &instances); err != nil {
			return err
		}
		if open >= tenant.MaxOpenCommitments || instances+int64(len(s.Instances)) > tenant.MaxOpenCommitmentInstances {
			return fault.New(fault.Exhausted, "the receiver holds as many commitments open as it may; ask again once some have ended")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO commitments (id, receiver, transaction_key, calling_ae, address, sender, protected, state,
			instances, committed, failed, requested_at, deadline, decided_at, ended_at, attempts, next_attempt, last_error, request)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, 0, 0, ?, ?, NULL, NULL, 0, NULL, '', ?)`,
			s.ID, s.Receiver, s.TransactionKey, s.CallingAE, s.Address, s.Sender, k.D.Bool(s.Protected), len(s.Instances),
			k.D.Time(s.Now), k.D.Time(s.Deadline), s.Request); err != nil {
			return err
		}
		for start := 0; start < len(s.Instances); start += commitmentInsertBatch {
			end := min(start+commitmentInsertBatch, len(s.Instances))
			var b strings.Builder
			args := make([]any, 0, 3*(end-start))
			b.WriteString(`INSERT INTO commitment_instances (commitment_id, seq, sop_instance_uid, state, reason) VALUES `)
			for i := start; i < end; i++ {
				if i > start {
					b.WriteString(", ")
				}
				b.WriteString(`(?, ?, ?, 'pending', 0)`)
				args = append(args, s.ID, i, s.Instances[i])
			}
			if _, err := tx.Exec(ctx, b.String(), args...); err != nil {
				return err
			}
		}
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		if err := tx.Audited(ctx, audit, nil); err != nil {
			return err
		}
		out, err = commitmentIn(ctx, tx, s.ID, "", false)
		return err
	})
	return out, err
}

// DecideCommitments implements tenant.Commitments.
func (k Sending) DecideCommitments(ctx context.Context, receiver, id string, force, onlyDue bool, now time.Time) ([]tenant.CommitmentRecord, error) {
	if err := tenant.ValidateName("receiver", receiver); err != nil {
		return nil, err
	}
	if id != "" {
		if err := master.ValidateID("commitment id", id); err != nil {
			return nil, err
		}
	}
	if err := master.ValidateTime("time", now); err != nil {
		return nil, err
	}
	var out []tenant.CommitmentRecord
	err := k.Host.Write(ctx, "the commitments cannot be decided", func(tx SendingTx) error {
		out = nil
		type pending struct {
			id        string
			protected bool
			deadline  DBTime
		}
		var list []pending
		query, args := `SELECT id, protected, deadline FROM commitments WHERE receiver = ? AND state = 'pending'`, []any{receiver}
		if id != "" {
			query, args = query+` AND id = ?`, append(args, id)
		}
		if onlyDue {
			query, args = query+` AND deadline <= ?`, append(args, k.D.Time(now))
		}
		if err := tx.Query(ctx, query+` ORDER BY requested_at, id`+k.D.Lock, args, func(r Row) error {
			var p pending
			err := r.Scan(&p.id, &p.protected, &p.deadline)
			list = append(list, p)
			return err
		}); err != nil {
			return err
		}
		for _, p := range list {
			cond := heldWholeSQL
			if p.protected {
				cond += protectedSQL
			}
			if _, err := tx.Exec(ctx, `UPDATE commitment_instances SET state = 'committed'
				WHERE commitment_id = ? AND state = 'pending' AND `+cond, p.id); err != nil {
				return err
			}
			counts := map[string]int64{}
			if err := tx.Query(ctx, `SELECT state, count(*) FROM commitment_instances WHERE commitment_id = ? GROUP BY state`, []any{p.id},
				func(r Row) error {
					var s string
					var n int64
					err := r.Scan(&s, &n)
					counts[s] = n
					return err
				}); err != nil {
				return err
			}
			if counts["pending"] > 0 && now.Before(p.deadline.T) && !force {
				if _, err := tx.Exec(ctx, `UPDATE commitments SET committed = ? WHERE id = ?`, counts["committed"], p.id); err != nil {
					return err
				}
				continue
			}
			// What is still undecided fails: not held at all is "no such
			// object", held but not whole (damaged, or a replica behind) a
			// processing failure (PS3.4 J.3.3, Failure Reason).
			if _, err := tx.Exec(ctx, `UPDATE commitment_instances SET state = 'failed',
				reason = CASE WHEN EXISTS (SELECT 1 FROM instances i WHERE i.sop_instance_uid = commitment_instances.sop_instance_uid)
				THEN `+strconv.Itoa(int(tenant.CommitmentProcessingFailure))+` ELSE `+strconv.Itoa(int(tenant.CommitmentNoSuchObject))+` END
				WHERE commitment_id = ? AND state = 'pending'`, p.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE commitments SET state = 'reporting', committed = ?, failed = ?, decided_at = ?, next_attempt = ?
				WHERE id = ?`, counts["committed"], counts["failed"]+counts["pending"], k.D.Time(now), k.D.Time(now), p.id); err != nil {
				return err
			}
			r, err := commitmentIn(ctx, tx, p.id, "", true)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// DueCommitmentReports implements tenant.Commitments.
func (k Sending) DueCommitmentReports(ctx context.Context, receiver string, now time.Time, limit int) ([]tenant.CommitmentRecord, error) {
	if err := tenant.ValidateName("receiver", receiver); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 1000 {
		return nil, fault.New(fault.Invalid, "a page of due commitment reports is 1 to 1000")
	}
	var out []tenant.CommitmentRecord
	err := k.Host.Read(ctx, "the due commitment reports cannot be read", func(tx SendingTx) error {
		out = nil
		var ids []string
		if err := tx.Query(ctx, `SELECT id FROM commitments WHERE receiver = ? AND state = 'reporting' AND next_attempt <= ?
			ORDER BY next_attempt, id LIMIT ?`, []any{receiver, k.D.Time(now), limit}, func(r Row) error {
			var id string
			err := r.Scan(&id)
			ids = append(ids, id)
			return err
		}); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := commitmentIn(ctx, tx, id, "", true)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// CommitmentReportFailed implements tenant.Commitments.
func (k Sending) CommitmentReportFailed(ctx context.Context, id string, next time.Time, lastError string) error {
	if err := master.ValidateID("commitment id", id); err != nil {
		return err
	}
	if err := master.ValidateTime("time", next); err != nil {
		return err
	}
	if len(lastError) > master.MaxAuditFieldLength {
		lastError = lastError[:master.MaxAuditFieldLength]
	}
	return k.Host.Write(ctx, "the commitment's failed report cannot be recorded", func(tx SendingTx) error {
		r, err := commitmentIn(ctx, tx, id, k.D.Lock, false)
		if err != nil {
			return err
		}
		if r.State != tenant.CommitmentReporting {
			return tenant.Precondition("the commitment is " + string(r.State) + ", not owed a report")
		}
		_, err = tx.Exec(ctx, `UPDATE commitments SET attempts = attempts + 1, next_attempt = ?, last_error = ? WHERE id = ?`,
			k.D.Time(next), lastError, id)
		return err
	})
}

// EndCommitment implements tenant.Commitments.
func (k Sending) EndCommitment(ctx context.Context, e tenant.CommitmentEnd, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	if err := e.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	var out tenant.CommitmentRecord
	err := k.Host.Write(ctx, "the commitment cannot be ended", func(tx SendingTx) error {
		r, err := commitmentIn(ctx, tx, e.ID, k.D.Lock, false)
		if err != nil {
			return err
		}
		out = r
		if r.State.Ended() {
			return nil
		}
		if r.State != tenant.CommitmentReporting {
			return tenant.Precondition("the commitment is still being decided; it ends once decided")
		}
		lastError := r.LastError
		if e.Reason != "" {
			lastError = e.Reason
		}
		ev, ended, err := endInTx(ctx, tx, k.D, e.ID, e.State, e.OnAssociation, lastError, e.Now)
		if err != nil {
			return err
		}
		out = ended
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	return out, err
}

// Commitment implements tenant.Commitments.
func (k Sending) Commitment(ctx context.Context, id string) (tenant.CommitmentRecord, error) {
	if err := master.ValidateID("commitment id", id); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	var out tenant.CommitmentRecord
	err := k.Host.Read(ctx, "the commitment cannot be read", func(tx SendingTx) error {
		var err error
		out, err = commitmentIn(ctx, tx, id, "", false)
		return err
	})
	return out, err
}
