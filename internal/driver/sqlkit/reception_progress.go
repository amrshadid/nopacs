// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ReceptionProgress returns the progress event of reception id, which a
// write at now in tx just changed the counts of, when one is due
// (tenant.ReceptionProgressDue), and records its time; nothing otherwise.
// read returns the reception as it stands in tx, and runs only when an
// event is due. The caller writes the events with its change's, last in
// its transaction.
//
// It rides on the writes that already change a reception's counts (a batch
// of received files, a series' commit), so a reception in progress costs
// one read of its row by its key per such write, and an event and an update
// of the row at most once a ReceptionProgressInterval: no write per file,
// and no timer that reads every reception in progress whether its counts
// moved or not.
func ReceptionProgress(ctx context.Context, tx SendingTx, d SendingDialect, id string, now time.Time,
	read func() (tenant.Reception, error)) ([]tenant.EventRecord, error) {
	var state string
	var stepAt, last DBTime
	found, err := tx.QueryRow(ctx, `SELECT state, step_at, progress_at FROM receptions WHERE id = ?`, []any{id}, &state, &stepAt, &last)
	if err != nil || !found {
		return nil, err
	}
	if !tenant.ReceptionProgressDue(tenant.Reception{State: reception.State(state), StepTime: stepAt.T}, last.T, now) {
		return nil, nil
	}
	r, err := read()
	if err != nil {
		return nil, err
	}
	e, err := tenant.ReceptionProgressEvent(r, now)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE receptions SET progress_at = ? WHERE id = ?`, d.Time(now), id); err != nil {
		return nil, err
	}
	return []tenant.EventRecord{e}, nil
}
