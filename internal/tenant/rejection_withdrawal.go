// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// A rejection note that names every instance of a series hides them one
// delete per instance, the last of them a delete of the series, since the
// catalog shows no series with no instance. A withdrawal note (PS3.16 CID
// 7010 131360, CP-2507) that names some of those instances but not the last
// cannot undo their deletes one by one: each would show its instance under
// a series the catalog does not show. Rejections.NarrowSeriesDelete is the
// one store step that does it: the series' delete is made a delete of its
// own instance alone, so the series shows again with nothing of it but the
// instances withdrawn, and the deletes of those instances are undone, in
// one transaction, so a stop part way leaves the series as it was.

// MaxSeriesWithdrawal is the most instance deletes one SeriesWithdrawal
// undoes, so one transaction stays bounded: once the series' delete is
// narrowed the series shows, and the deletes of any more instances it
// withdraws are undone after it one by one (Corrections.UndoDelete).
const MaxSeriesWithdrawal = 1000

// SeriesWithdrawal is the store step of a withdrawal note over a series a
// rejection hid whole (Rejections.NarrowSeriesDelete).
type SeriesWithdrawal struct {
	// Series is the delete to narrow: a rejection's committed delete of the
	// last instance its series showed, which hid the series with it.
	Series string
	// SeriesAudit is the entry that says the series' delete was narrowed,
	// and for which withdrawal.
	SeriesAudit master.AuditEntry
	// Undo are the deletes of the series' other instances the note
	// withdraws: each a rejection's committed delete of one instance whose
	// series Series hides, each at most once.
	Undo []WithdrawnDelete
	// Reason is each undo's reason (ValidateUndoReason).
	Reason string
	// Now is the time of the step.
	Now time.Time
}

// WithdrawnDelete is one delete a SeriesWithdrawal undoes.
type WithdrawnDelete struct {
	// ID is the delete's id.
	ID string
	// ShownLine is what was read of the instance's line of its series'
	// metadata from its storage before the step (Corrections.UndoDelete).
	ShownLine
	// Audit is the undo's entry, Guard its check, run after the undo in the
	// step's transaction: a refusal ends the whole step, nothing of it
	// kept.
	Audit master.AuditEntry
	Guard Guard
}

// SeriesWithdrawn is what a SeriesWithdrawal left: the series' delete, now
// of its own instance alone, and each delete undone, in the order given.
type SeriesWithdrawn struct {
	Series Correction
	Undone []Correction
}

// Validate returns an Invalid error unless w can be taken.
func (w SeriesWithdrawal) Validate() error {
	if err := ValidateCorrectionID(w.Series); err != nil {
		return err
	}
	if err := w.SeriesAudit.Validate(); err != nil {
		return err
	}
	if len(w.Undo) == 0 || len(w.Undo) > MaxSeriesWithdrawal {
		return invalid("a withdrawal over a series undoes 1 to " + strconv.Itoa(MaxSeriesWithdrawal) + " deletes")
	}
	seen := make(map[string]bool, len(w.Undo)+1)
	seen[w.Series] = true
	for _, u := range w.Undo {
		if err := ValidateCorrectionID(u.ID); err != nil {
			return err
		}
		if seen[u.ID] {
			return invalid("a withdrawal over a series names each delete once, and the series' delete only as the one narrowed")
		}
		seen[u.ID] = true
		if err := u.Audit.Validate(); err != nil {
			return err
		}
	}
	if err := ValidateUndoReason(w.Reason); err != nil {
		return err
	}
	return master.ValidateTime("time", w.Now)
}
