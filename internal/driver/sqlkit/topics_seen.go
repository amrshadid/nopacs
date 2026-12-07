// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SeenByMasked implements tenant.MaskedSeen: one statement per level named,
// in one read, each row matched by its stable id (ref, unique per level)
// and kept by Hidden's rule, the one topicTargetIn and topicTargetByID
// apply to a masked caller's change of topics.
func (k Sending) SeenByMasked(ctx context.Context, ids []string) (map[string]bool, error) {
	if err := tenant.ValidateSeenIDs(ids); err != nil {
		return nil, err
	}
	byLevel := map[string][]any{}
	for _, id := range ids {
		level, _ := tenant.CatalogIDLevel(id)
		byLevel[level] = append(byLevel[level], id)
	}
	out := make(map[string]bool, len(ids))
	err := k.Host.Read(ctx, "the rows a masked key sees cannot be read", func(tx SendingTx) error {
		clear(out)
		for _, level := range []string{tenant.TopicPatient, tenant.TopicStudy, tenant.TopicSeries} {
			args := byLevel[level]
			if len(args) == 0 {
				continue
			}
			if err := tx.Query(ctx, seenSQL(level, len(args)), args, func(r Row) error {
				var id string
				if err := r.Scan(&id); err != nil {
					return err
				}
				out[id] = true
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

// seenSQL returns the statement that answers the stable ids, of n given, of
// the rows of level a masked caller may see (Hidden's rule): a series or a
// study not archived as received, a patient with a study that is not.
func seenSQL(level string, n int) string {
	switch level {
	case tenant.TopicSeries:
		return `SELECT x.ref FROM series AS x WHERE x.ref IN (` + marks(n) + `) AND NOT ` + receivedOf(seriesReceivedSQL, "x.id")
	case tenant.TopicStudy:
		return `SELECT x.ref FROM studies AS x WHERE x.ref IN (` + marks(n) + `) AND ` + Hidden(query.LevelStudy, "x")
	}
	return `SELECT x.ref FROM patients AS x WHERE x.ref IN (` + marks(n) + `) AND ` + Hidden(query.LevelPatient, "x")
}
