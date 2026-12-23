// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// ArchivedUIDs implements tenant.ArchivedUIDs: three reads of one snapshot,
// one per level, each by its UID's unique index, so the look-up costs three
// index probes per UID whatever the catalog holds. A study or series is
// archived as received when its row says so (kept in the transaction of
// every write that changes it); an instance when it records no profile
// version.
func (k Sending) ArchivedUIDs(ctx context.Context, uids []string) ([]tenant.ArchivedUID, error) {
	if err := tenant.ValidateArchivedLookup(uids); err != nil {
		return nil, err
	}
	if len(uids) == 0 {
		return nil, nil
	}
	args := make([]any, len(uids))
	for i, u := range uids {
		args[i] = u
	}
	in := marks(len(uids))
	reads := []struct {
		level tenant.UIDLevel
		query string
	}{
		// #nosec G202 -- each statement is a constant and marks only placeholders; values are parameters.
		{tenant.UIDStudy, `SELECT study_uid, study_uid, CASE WHEN as_received THEN 1 ELSE 0 END FROM studies WHERE study_uid IN (` + in + `)`},
		// #nosec G202 -- as above.
		{tenant.UIDSeries, `SELECT series_uid, study_uid, CASE WHEN as_received THEN 1 ELSE 0 END FROM series WHERE series_uid IN (` + in + `)`},
		// #nosec G202 -- as above.
		{tenant.UIDInstance, `SELECT i.sop_instance_uid, s.study_uid, CASE WHEN i.profile_version_id IS NULL THEN 1 ELSE 0 END
			FROM instances i JOIN series s ON s.id = i.series_id WHERE i.sop_instance_uid IN (` + in + `)`},
	}
	var out []tenant.ArchivedUID
	err := k.Host.Read(ctx, "the archived UIDs cannot be looked up", func(tx SendingTx) error {
		out = out[:0]
		for _, rd := range reads {
			if err := tx.Query(ctx, rd.query, args, func(r Row) error {
				a := tenant.ArchivedUID{Level: rd.level}
				var asReceived int64
				if err := r.Scan(&a.UID, &a.StudyUID, &asReceived); err != nil {
					return err
				}
				a.AsReceived = asReceived != 0
				out = append(out, a)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
