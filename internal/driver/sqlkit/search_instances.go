// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"maps"
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
)

// The instance search tables' writes (search.InstanceTables), as SQL both
// drivers run in the transaction that writes the instances' catalog rows:
// the archive step's commit, an edit's publish and its undo, a replace's
// publish. A delete moves the rows to the hidden tables and its undo moves
// them back with the catalog's (corrections_hide.go).

// InstanceSearch is one instance's search row to write: its SOP Instance
// UID and what its line of the series' metadata file gives.
type InstanceSearch struct {
	// UID is the instance's SOP Instance UID.
	UID string
	// Row is what the row holds beyond the catalog's columns.
	Row search.InstanceRow
}

// WriteInstanceSearch writes the search rows of instances of the series with
// the given id in the caller's transaction, each replacing the row and the
// values the instance had: an instance's row is always read from its own
// current line, so the last write is the true one. The instances are
// written search.InstanceBatch to a statement.
func WriteInstanceSearch(ctx context.Context, tx SendingTx, seriesID int64, rows []InstanceSearch) error {
	for start := 0; start < len(rows); start += search.InstanceBatch {
		part := rows[start:min(start+search.InstanceBatch, len(rows))]
		ids, err := writeInstanceRows(ctx, tx, search.InstanceUpsertSQL(len(part)), seriesID, part)
		if err != nil {
			return err
		}
		if len(ids) != len(part) {
			return fault.New(fault.Internal, "an instance's search row was not written")
		}
		keys := make([]any, len(part))
		for i, r := range part {
			keys[i] = ids[r.UID]
		}
		for _, q := range search.DeleteInstanceValuesSQL(len(keys)) {
			if _, err := tx.Exec(ctx, q, keys...); err != nil {
				return err
			}
		}
		if err := insertInstanceValues(ctx, tx, part, ids); err != nil {
			return err
		}
	}
	return nil
}

// WriteArchivedInstanceSearch is WriteInstanceSearch for the instances an
// archive adds to the series, which hold no row: each is inserted with its
// values and nothing is removed first, a statement a batch fewer on the
// archive's path. An instance that has a row all the same, which no path
// leaves, is written as WriteInstanceSearch writes it.
func WriteArchivedInstanceSearch(ctx context.Context, tx SendingTx, seriesID int64, rows []InstanceSearch) error {
	var held []InstanceSearch
	for start := 0; start < len(rows); start += search.InstanceBatch {
		part := rows[start:min(start+search.InstanceBatch, len(rows))]
		ids, err := writeInstanceRows(ctx, tx, search.InstanceInsertSQL(len(part)), seriesID, part)
		if err != nil {
			return err
		}
		var added []InstanceSearch
		for _, r := range part {
			if _, ok := ids[r.UID]; ok {
				added = append(added, r)
			} else {
				held = append(held, r)
			}
		}
		if err := insertInstanceValues(ctx, tx, added, ids); err != nil {
			return err
		}
	}
	return WriteInstanceSearch(ctx, tx, seriesID, held)
}

// writeInstanceRows runs query, InstanceUpsertSQL or InstanceInsertSQL, for
// the rows of part and returns the id of each row it answers by SOP
// Instance UID.
func writeInstanceRows(ctx context.Context, tx SendingTx, query string, seriesID int64, part []InstanceSearch) (map[string]int64, error) {
	args := make([]any, 0, len(part)*10)
	for _, r := range part {
		args = append(args, search.InstanceArgs(seriesID, r.UID, r.Row)...)
	}
	ids := make(map[string]int64, len(part))
	err := tx.Query(ctx, query, args, func(r Row) error {
		var id int64
		var uid string
		err := r.Scan(&id, &uid)
		ids[uid] = id
		return err
	})
	return ids, err
}

// insertInstanceValues writes the rows of the instance values tables of the
// instances of part, each under its row's id in ids, search.ValueBatch rows
// of one table to a statement.
func insertInstanceValues(ctx context.Context, tx SendingTx, part []InstanceSearch, ids map[string]int64) error {
	var values []search.Value
	var owners []int64
	for _, r := range part {
		for _, v := range search.InstanceValues(r.Row) {
			values, owners = append(values, v), append(owners, ids[r.UID])
		}
	}
	for _, table := range search.InstanceValueTables() {
		var first search.Value
		var args []any
		n := 0
		flush := func() error {
			if n == 0 {
				return nil
			}
			_, err := tx.Exec(ctx, search.InsertInstanceValuesSQL(first, n), args...)
			args, n = args[:0], 0
			return err
		}
		for i, v := range values {
			if v.Table != table {
				continue
			}
			first = v
			args = append(args, v.InsertArgs(owners[i])...)
			if n++; n == search.ValueBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
	}
	return nil
}

// writeInstanceLines writes the search row of each instance of lines (by SOP
// Instance UID, the instance's line of its series' metadata file, as JSON)
// of the series with the given id, read from the line
// (search.ExtractInstanceLine), or taken from given when it holds the
// instance: the row of a line that omitted its data set, read from the file.
func writeInstanceLines(ctx context.Context, tx SendingTx, seriesID int64, lines map[string][]byte,
	given map[string]search.InstanceRow) error {
	rows := make([]InstanceSearch, 0, len(lines))
	for _, uid := range slices.Sorted(maps.Keys(lines)) {
		row, ok := given[uid]
		if !ok {
			row = search.ExtractInstanceLine(lines[uid])
		}
		rows = append(rows, InstanceSearch{UID: uid, Row: row})
	}
	return WriteInstanceSearch(ctx, tx, seriesID, rows)
}
