// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endLinksBatch is how many links EndOpenLinks ends in one transaction, so a
// tenant with many keeps each within a driver's bound on parameters.
const endLinksBatch = 500

// EndOpenLinks implements tenant.Restoring, in transactions of at most
// endLinksBatch links: one stopped between two is made again by the next run,
// which ends what is still open.
func (k Sending) EndOpenLinks(ctx context.Context, now time.Time) (studyLinks, packages int64, err error) {
	if err := master.ValidateTime("time open links are ended", now); err != nil {
		return 0, 0, err
	}
	at := k.D.Time(now.UTC())
	// end revokes the rows of table that open selects, read by read, until
	// none is left.
	end := func(table, columns, open string, args []any, read func(Row) (string, tenant.EventRecord, error)) (int64, error) {
		var total int64
		for {
			var ids []any
			err := k.Host.Write(ctx, "the open links cannot be ended", func(tx SendingTx) error {
				ids = nil
				var events []tenant.EventRecord
				// #nosec G202 -- the table, the columns and the condition are constants of this function's callers; values are parameters.
				if err := tx.Query(ctx, `SELECT `+columns+` FROM `+table+` WHERE revoked IS NULL AND expires > ? AND `+open+` ORDER BY id LIMIT ?`+k.D.Lock,
					append(append([]any{at}, args...), endLinksBatch), func(r Row) error {
						id, e, err := read(r)
						ids, events = append(ids, id), append(events, e)
						return err
					}); err != nil || len(ids) == 0 {
					return err
				}
				// #nosec G202 -- the table is a constant and marks only placeholders; values are parameters.
				if _, err := tx.Exec(ctx, `UPDATE `+table+` SET revoked = ? WHERE id IN (`+marks(len(ids))+`)`, append([]any{at}, ids...)...); err != nil {
					return err
				}
				return tx.WriteEvents(ctx, events...)
			})
			if err != nil || len(ids) == 0 {
				return total, err
			}
			total += int64(len(ids))
		}
	}
	studyLinks, err = end("study_links", studyLinkColumns, "1 = 1", nil, func(r Row) (string, tenant.EventRecord, error) {
		l, err := scanStudyLink(r)
		if err != nil {
			return "", tenant.EventRecord{}, err
		}
		e, err := tenant.NewStudyLinkEvent(tenant.EventStudyLinkRevoked, l.ID, now.UTC())
		return l.ID, e, err
	})
	if err != nil {
		return studyLinks, 0, err
	}
	packages, err = end("packages", packageColumns, "state <> ?", []any{string(tenant.PackageGone)}, func(r Row) (string, tenant.EventRecord, error) {
		p, err := scanPackage(r)
		if err != nil {
			return "", tenant.EventRecord{}, err
		}
		e, err := tenant.NewDownloadEvent(tenant.EventDownloadRevoked, p, now.UTC())
		return p.ID, e, err
	})
	return studyLinks, packages, err
}
