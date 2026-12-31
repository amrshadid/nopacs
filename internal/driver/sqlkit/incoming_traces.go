// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// IncomingTraces implements tenant.Pipeline. Each statement asks about every
// path at once. Those that find no index on the path read rows that are few
// by what they are: the records decided, the files of failed receptions,
// the places deletes cleared. It is asked at a start only, about files no
// row keeps.
func (k Sending) IncomingTraces(ctx context.Context, paths []string) ([]tenant.IncomingTrace, error) {
	if err := tenant.ValidateIncomingTraces(paths); err != nil || len(paths) == 0 {
		return nil, err
	}
	args := make([]any, len(paths))
	for i, p := range paths {
		args[i] = p
	}
	in := " IN (" + marks(len(paths)) + ")"
	var out []tenant.IncomingTrace
	err := k.Host.Read(ctx, "the traces of incoming files cannot be read", func(tx SendingTx) error {
		out = out[:0]
		// #nosec G202 -- marks gives placeholders only; values are parameters.
		if err := tx.Query(ctx, `SELECT q.incoming, q.id, q.state, q.release_mode, q.released_from, q.receiver, q.release_receiver, q.at, q.decided_at,
				q.release_reception, COALESCE(r.state, ''), q.trace_order, q.decided_order
			FROM quarantine AS q LEFT JOIN receptions AS r ON r.id = q.release_reception
			WHERE q.state IN ('released', 'rejected') AND q.incoming`+in, args, func(r Row) error {
			var t tenant.IncomingTrace
			var state, mode, via, joined string
			var began, decided DBTime
			err := r.Scan(&t.Path, &t.RecordID, &state, &mode, &t.ReleasedFrom, &t.Via, &via, &began, &decided, &t.Joined, &joined,
				&t.Order, &t.DecidedOrder)
			t.Decided, t.Mode, t.JoinedState = tenant.QuarantineState(state), tenant.ReleaseMode(mode), reception.State(joined)
			t.Began, t.DecidedAt = began.T, decided.T
			if via != "" {
				t.Via = via
			}
			out = append(out, t)
			return err
		}); err != nil {
			return err
		}
		// #nosec G202 -- marks gives placeholders only; values are parameters.
		if err := tx.Query(ctx, `SELECT f.incoming, f.received, f.released, r.discard_reason, r.retry_reception, COALESCE(n.state, ''), f.trace_order
			FROM receptions AS r JOIN received_files AS f ON f.reception_id = r.id
				LEFT JOIN receptions AS n ON n.id = r.retry_reception
			WHERE r.state = 'failed' AND f.incoming`+in, args, func(r Row) error {
			var t tenant.IncomingTrace
			var began DBTime
			var discarded, joined string
			err := r.Scan(&t.Path, &began, &t.Released, &discarded, &t.Joined, &joined, &t.Order)
			t.Began, t.Discarded, t.JoinedState = began.T, discarded != "", reception.State(joined)
			out = append(out, t)
			return err
		}); err != nil {
			return err
		}
		// #nosec G202 -- marks gives placeholders only; values are parameters.
		if err := tx.Query(ctx, `SELECT incoming FROM discard_places WHERE incoming`+in, args, func(r Row) error {
			t := tenant.IncomingTrace{Dropped: true}
			err := r.Scan(&t.Path)
			out = append(out, t)
			return err
		}); err != nil {
			return err
		}
		return tx.Query(ctx, `SELECT DISTINCT incoming FROM withdrawn_paths WHERE incoming`+in, args, func(r Row) error {
			t := tenant.IncomingTrace{Withdrawn: true}
			err := r.Scan(&t.Path)
			out = append(out, t)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReceivedPlaces implements tenant.Pipeline. It asks by the received files'
// primary key, a statement for each reception the files name.
func (k Sending) ReceivedPlaces(ctx context.Context, files []tenant.ReceivedFile) ([]string, error) {
	if err := tenant.ValidateReceivedPlaces(files); err != nil || len(files) == 0 {
		return nil, err
	}
	type key struct {
		reception, uid string
		sum            tenant.SHA256
	}
	asked := map[string][]any{}
	for _, f := range files {
		asked[f.ReceptionID] = append(asked[f.ReceptionID], f.SOPInstanceUID)
	}
	places := map[key]string{}
	if err := k.Host.Read(ctx, "the places of received files cannot be read", func(tx SendingTx) error {
		for id, uids := range asked {
			// #nosec G202 -- marks gives placeholders only; values are parameters.
			if err := tx.Query(ctx, `SELECT sop_instance_uid, sha256, incoming FROM received_files
				WHERE reception_id = ? AND sop_instance_uid IN (`+marks(len(uids))+`)`, append([]any{id}, uids...), func(r Row) error {
				at := key{reception: id}
				var sum []byte
				var place string
				err := r.Scan(&at.uid, &sum, &place)
				copy(at.sum[:], sum)
				places[at] = place
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = places[key{f.ReceptionID, f.SOPInstanceUID, f.SHA256}]
	}
	return out, nil
}
