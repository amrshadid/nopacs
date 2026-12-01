package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// unnotedDueSQL reads the sessions due at a time under their rule and not
// yet noted as due under it, oldest due first, as a range of the partial
// index retention_sessions_unnoted, whose rows are exactly those not noted:
// a session noted once leaves the index, so the hourly note never reads the
// sessions it noted before, however long a hold keeps them.
const unnotedDueSQL = `SELECT study_uid, rule FROM retention_sessions
	WHERE due_at IS NOT NULL AND due_noted <> rule AND due_at <= ? ORDER BY due_at, study_uid LIMIT ?`

// NoteRetentionDue implements tenant.Retention.
func (k Sending) NoteRetentionDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit < 1 || limit > tenant.MaxRetentionDueNotes {
		return 0, fault.New(fault.Invalid, "a note of the sessions due writes 1 to "+strconv.Itoa(tenant.MaxRetentionDueNotes)+" events")
	}
	written := 0
	err := k.Host.Write(ctx, "the sessions due cannot be noted", func(tx SendingTx) error {
		written = 0
		clock, err := retentionClockIn(ctx, tx, "")
		if err != nil {
			return err
		}
		if clock.Paused {
			return nil
		}
		type due struct{ study, rule string }
		var rows []due
		if err := tx.Query(ctx, unnotedDueSQL, []any{k.D.Time(clock.Effective(now)), limit}, func(r Row) error {
			var d due
			err := r.Scan(&d.study, &d.rule)
			rows = append(rows, d)
			return err
		}); err != nil {
			return err
		}
		var events []tenant.EventRecord
		for _, d := range rows {
			var subject, subjectFolded, session, sessionFolded string
			var instances, bytes, scans int64
			live, err := tx.QueryRow(ctx, dueSessionSQL, []any{d.study}, &subject, &subjectFolded, &session, &sessionFolded, &instances, &bytes, &scans)
			if err != nil {
				return err
			}
			// A session a delete hides is marked with no event: it was not
			// in the catalog when it became due, and leaving it unmarked
			// would keep it at the head of the range every hour.
			if live {
				e, err := tenant.NewEvent(&tenant.RetentionDue{SubjectLabel: subject, SessionLabel: session, Rule: d.rule}, now)
				if err != nil {
					return err
				}
				events = append(events, e)
			}
			if _, err := tx.Exec(ctx, `UPDATE retention_sessions SET due_noted = rule WHERE study_uid = ? AND rule = ?`, d.study, d.rule); err != nil {
				return err
			}
		}
		if len(events) > 0 {
			if err := tx.WriteEvents(ctx, events...); err != nil {
				return err
			}
		}
		written = len(events)
		return nil
	})
	return written, err
}
