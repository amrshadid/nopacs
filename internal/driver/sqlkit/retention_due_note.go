// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// unnotedDueSQL reads the studies due at a time under their rule and not
// yet noted as due under it, oldest due first, as a range of the partial
// index retention_studies_unnoted, whose rows are exactly those not noted:
// a study noted once leaves the index, so the hourly note never reads the
// studies it noted before, however long a hold keeps them.
const unnotedDueSQL = `SELECT study_uid, rule FROM retention_studies
	WHERE due_at IS NOT NULL AND due_noted <> rule AND due_at <= ? ORDER BY due_at, study_uid LIMIT ?`

// NoteRetentionDue implements tenant.Retention.
func (k Sending) NoteRetentionDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit < 1 || limit > tenant.MaxRetentionDueNotes {
		return 0, fault.New(fault.Invalid, "a note of the studies due writes 1 to "+strconv.Itoa(tenant.MaxRetentionDueNotes)+" events")
	}
	written := 0
	err := k.Host.Write(ctx, "the studies due cannot be noted", func(tx SendingTx) error {
		written = 0
		clock, err := retentionClockIn(ctx, tx, "")
		if err != nil {
			return err
		}
		if clock.Paused {
			return nil
		}
		type due struct{ studyUID, rule string }
		var rows []due
		if err := tx.Query(ctx, unnotedDueSQL, []any{k.D.Time(clock.Effective(now)), limit}, func(r Row) error {
			var d due
			err := r.Scan(&d.studyUID, &d.rule)
			rows = append(rows, d)
			return err
		}); err != nil {
			return err
		}
		var events []tenant.EventRecord
		for _, d := range rows {
			var patient, patientFolded, study, studyFolded string
			var instances, bytes, seriesList int64
			live, err := tx.QueryRow(ctx, dueStudySQL, []any{d.studyUID}, &patient, &patientFolded, &study, &studyFolded, &instances, &bytes, &seriesList)
			if err != nil {
				return err
			}
			// A study a delete hides is marked with no event: it was not
			// in the catalog when it became due, and leaving it unmarked
			// would keep it at the head of the range every hour.
			if live {
				e, err := tenant.NewEvent(&tenant.RetentionDue{PatientLabel: patient, StudyLabel: study, Rule: d.rule}, now)
				if err != nil {
					return err
				}
				events = append(events, e)
			}
			if _, err := tx.Exec(ctx, `UPDATE retention_studies SET due_noted = rule WHERE study_uid = ? AND rule = ?`, d.studyUID, d.rule); err != nil {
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
