// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The instance rows a search backfill writes (tenant.SearchBackfillRow's
// Instances), in the page's transaction, after the series' manifest was
// found to be the one its lines were read under: each instance of the
// series that has no row, held or hidden, is given the row of its line.

// hideBatch is how many instances one statement moves to the hidden tables.
const hideBatch = 500

// fillInstanceRows gives each instance of the series with the id, whose
// labels are path, that has no instance search row the row read from its
// line (read, by SOP Instance UID), or the catalog's columns only when no
// line names it: first those a delete hid, each under its delete's id, then
// those the catalog holds. A hidden instance takes its line's row only when
// the line names its key too: a UID archived again after the delete has a
// line of its own file.
//
// It only ever inserts. A row already there, or one a correction or an
// arrival writes while the page runs (its insert waits for this one's, or
// this one finds it), was written from the instance's current line and is
// kept: an insert that meets it writes nothing, so the page never replaces
// a newer row with one read before it.
//
// A hidden instance's row is written into the catalog's table and moved to
// the hidden tables at once, by the ids its own insert returned, never a
// row another transaction wrote under the same UID. It takes an id from
// the table's own sequence, which a row written later never takes again:
// the undo of the delete puts it back under that id. One whose SOP Instance
// UID has a row in the catalog's table (archived again since the delete,
// which an undo then refuses) is left without one.
func (k Sending) fillInstanceRows(ctx context.Context, tx SendingTx, seriesID int64, path label.Path, read []tenant.SearchBackfillInstance) error {
	lines := make(map[string]tenant.SearchBackfillInstance, len(read))
	for _, in := range read {
		lines[in.UID] = in
	}
	type hiddenInstance struct{ uid, stored string }
	hidden := map[string][]hiddenInstance{}
	var order []string
	err := tx.Query(ctx, `SELECT h.correction_id, h.sop_instance_uid, h.storage_key FROM hidden_instances AS h WHERE h.series_id = ?
		AND NOT EXISTS (SELECT 1 FROM hidden_instance_search AS x WHERE x.correction_id = h.correction_id AND x.sop_instance_uid = h.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM instance_search AS y WHERE y.sop_instance_uid = h.sop_instance_uid)
		ORDER BY h.correction_id, h.sop_instance_uid`, []any{seriesID}, func(r Row) error {
		var id string
		var h hiddenInstance
		if err := r.Scan(&id, &h.uid, &h.stored); err != nil {
			return err
		}
		if _, ok := hidden[id]; !ok {
			order = append(order, id)
		}
		hidden[id] = append(hidden[id], h)
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range order {
		rows := make([]InstanceSearch, 0, len(hidden[id]))
		for _, h := range hidden[id] {
			row := InstanceSearch{UID: h.uid}
			if line, ok := lines[h.uid]; ok {
				if key, err := tenant.InstanceKey(path, h.uid, h.stored); err == nil && key == line.Key {
					row.Row = line.Row
				}
			}
			rows = append(rows, row)
		}
		ids, err := insertInstanceSearch(ctx, tx, seriesID, rows)
		if err != nil {
			return err
		}
		for start := 0; start < len(ids); start += hideBatch {
			part := ids[start:min(start+hideBatch, len(ids))]
			where := search.InstanceKey + ` IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(part)), ", ") + `)`
			if err := k.hideInstanceSearch(ctx, tx, id, where, part...); err != nil {
				return err
			}
		}
	}
	var held []InstanceSearch
	err = tx.Query(ctx, `SELECT i.sop_instance_uid FROM instances AS i WHERE i.series_id = ?
		AND NOT EXISTS (SELECT 1 FROM instance_search AS x WHERE x.sop_instance_uid = i.sop_instance_uid) ORDER BY i.sop_instance_uid`,
		[]any{seriesID}, func(r Row) error {
			var u string
			err := r.Scan(&u)
			held = append(held, InstanceSearch{UID: u, Row: lines[u].Row})
			return err
		})
	if err != nil {
		return err
	}
	_, err = insertInstanceSearch(ctx, tx, seriesID, held)
	return err
}

// insertInstanceSearch inserts the search rows of instances of the series
// with the given id that hold none, with their values, and returns the ids
// of the rows it inserted. An instance that has a row by then keeps it,
// untouched: its id is not returned.
func insertInstanceSearch(ctx context.Context, tx SendingTx, seriesID int64, rows []InstanceSearch) ([]any, error) {
	var out []any
	for start := 0; start < len(rows); start += search.InstanceBatch {
		part := rows[start:min(start+search.InstanceBatch, len(rows))]
		ids, err := writeInstanceRows(ctx, tx, search.InstanceInsertSQL(len(part)), seriesID, part)
		if err != nil {
			return nil, err
		}
		added := make([]InstanceSearch, 0, len(ids))
		for _, r := range part {
			if id, ok := ids[r.UID]; ok {
				added = append(added, r)
				out = append(out, id)
			}
		}
		if err := insertInstanceValues(ctx, tx, added, ids); err != nil {
			return nil, err
		}
	}
	return out, nil
}
