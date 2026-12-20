// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/search"
)

// The search tables' writes (search.Tables), as SQL both drivers run in the
// transaction of the change that makes them necessary: the archive step
// that makes or fills a series, an edit and its undo, a delete and its undo
// and purge, and a rebuild. A row is never written by a transaction of its
// own, so a catalog and its search table agree at every commit.

// WriteSearch writes the search row of the series with the given id in the
// caller's transaction, with the rows of its values tables, as mode says
// (search.Mode). An empty row (search.Row.IsZero) is written as a row with
// no values from the source that any header replaces. When the row is
// written, so are the rows of the tenant's extra attributes
// (writeExtraRows).
func WriteSearch(ctx context.Context, tx SendingTx, seriesID int64, row search.Row, mode search.Mode) error {
	if row.IsZero() {
		row = search.Empty()
	}
	n, err := tx.Exec(ctx, search.UpsertSQL(mode), search.Args(seriesID, row)...)
	if err != nil || n == 0 {
		return err
	}
	for _, q := range search.DeleteValuesSQL() {
		if _, err := tx.Exec(ctx, q, seriesID); err != nil {
			return err
		}
	}
	for _, v := range search.Values(row) {
		if _, err := tx.Exec(ctx, search.InsertValueSQL(v), v.InsertArgs(seriesID)...); err != nil {
			return err
		}
	}
	return writeExtraRows(ctx, tx, seriesID, row)
}

// ReadSearch returns the search row of the series with the given id, and
// whether it has one, with the values of the tenant's extra attributes the
// archive writes (search.Row.Extra).
func ReadSearch(ctx context.Context, tx SendingTx, seriesID int64) (search.Row, bool, error) {
	var g search.Reading
	found, err := tx.QueryRow(ctx, search.SelectSQL(), []any{seriesID}, g.Dest()...)
	if err != nil || !found {
		return search.Row{}, false, err
	}
	multi := map[string][]string{}
	for _, a := range search.Attributes() {
		if !a.Multi {
			continue
		}
		var parts []search.Part
		err := tx.Query(ctx, search.SelectValuesSQL(a), []any{seriesID}, func(r Row) error {
			var p search.Part
			var v sql.NullString
			if err := r.Scan(&p.Place, &p.Group, &v); err != nil {
				return err
			}
			if v.Valid {
				p.Text = v.String
				parts = append(parts, p)
			}
			return nil
		})
		if err != nil {
			return search.Row{}, false, err
		}
		if len(parts) > 0 {
			multi[a.Keyword] = search.Assemble(parts)
		}
	}
	row := g.Finish(multi)
	if row.Extra, err = readExtraCells(ctx, tx, seriesID); err != nil {
		return search.Row{}, false, err
	}
	return row, true, nil
}

// seriesIDOf returns the id of the series of a Series Instance UID, and whether the catalog
// holds one.
func seriesIDOf(ctx context.Context, tx SendingTx, seriesUID string) (int64, bool, error) {
	var id int64
	found, err := tx.QueryRow(ctx, `SELECT id FROM series WHERE series_uid = ?`, []any{seriesUID}, &id)
	return id, found, err
}

// keptRow is a series' search row as a correction keeps it for its undo
// (correction_search). An attribute being filled, by a search backfill that
// had not reached the series when the row was read, may hold no value in
// the row only because the fill has not written it yet: the row says
// nothing of it. Such an extra attribute is left out of the row's Extra, so
// a row given back keeps the rows the attribute holds then
// (writeExtraRows); such a built-in one is named in Unread, so a row given
// back keeps the cell the series' row holds then. Given back as read, the
// empty cell would replace the value the fill wrote since, and no job would
// write it again.
type keptRow struct {
	search.Row
	// Unread names the built-in attributes the row was read without.
	Unread []string `json:"u,omitempty"`
}

// keepSearch reads the search row of the series with the id as a
// correction keeps it (keptRow), and whether it has one.
func keepSearch(ctx context.Context, tx SendingTx, seriesID int64) (keptRow, bool, error) {
	row, held, err := ReadSearch(ctx, tx, seriesID)
	if err != nil || !held {
		return keptRow{}, held, err
	}
	unfilled, err := unfilledFields(ctx, tx, seriesID)
	if err != nil {
		return keptRow{}, false, err
	}
	k := keptRow{Row: row}
	for _, f := range unfilled {
		if _, ok := row.Cell(f); ok {
			k.Unread = append(k.Unread, f)
		} else {
			delete(k.Extra, f)
		}
	}
	return k, true, nil
}

// unfilledFields returns the attributes being filled, built in
// (search_attributes) or extra (search.ExtraBuilding), that the search
// backfill filling them has not reached the series with the id in: no job
// of theirs is running, or the one running stands before the series.
func unfilledFields(ctx context.Context, tx SendingTx, seriesID int64) ([]string, error) {
	var building []string
	err := tx.Query(ctx, `SELECT field FROM search_attributes WHERE state = 'building' ORDER BY field`, nil, func(r Row) error {
		var f string
		err := r.Scan(&f)
		building = append(building, f)
		return err
	})
	if err != nil {
		return nil, err
	}
	extras, err := writtenExtras(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, x := range extras {
		if x.State == search.ExtraBuilding {
			building = append(building, x.Keyword)
		}
	}
	if len(building) == 0 {
		return nil, nil
	}
	reached := map[string]bool{}
	err = tx.Query(ctx, `SELECT b.fields, b.after_series_id FROM search_backfill_jobs AS b JOIN jobs AS j ON j.id = b.job_id
		WHERE j.kind = 'search_backfill' AND j.state IN ('queued', 'running')`, nil, func(r Row) error {
		var fields string
		var after int64
		if err := r.Scan(&fields, &after); err != nil {
			return err
		}
		if after >= seriesID {
			for _, f := range strings.Split(fields, ",") {
				reached[f] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(building, func(f string) bool { return reached[f] }), nil
}

// ApplyEditSearch gives the series of series the search row an edit made of
// its file, in the transaction that publishes the edit: the row as it was
// is kept with the correction first (keepSearch), so its undo can give it
// back. The row changes only if the file it was read from is the one
// edited, or one with a higher UID (search.LowestOrSame).
func ApplyEditSearch(ctx context.Context, tx SendingTx, correction, seriesUID string, row search.Row) error {
	id, found, err := seriesIDOf(ctx, tx, seriesUID)
	if err != nil || !found {
		return err
	}
	prior, held, err := keepSearch(ctx, tx, id)
	if err != nil {
		return err
	}
	if held {
		text, err := json.Marshal(prior)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO correction_search (correction_id, series_uid, prior) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			correction, seriesUID, string(text)); err != nil {
			return err
		}
	}
	return WriteSearch(ctx, tx, id, row, search.LowestOrSame)
}

// RestoreEditSearch gives each series an edit changed the search row it had
// before, in the transaction that undoes the edit, and drops what was kept.
// A row is given back only where its source is the current row's or lower
// (search.LowestOrSame).
//
// restored holds, by SOP Instance UID, the line of the series' metadata each
// instance the undo puts back is restored with. When it holds the line of
// the file the kept row was read from,
// the row is read again from that line's data set, built-in attributes and
// extra ones: the file is the one the row was read from, and every
// attribute the tenant holds now is read from it, those being filled or
// added since the row was kept included. Otherwise the kept row is given
// back, each attribute it was read without (keptRow) keeping what the
// series holds then when that was read from the same file, and left with no
// value when it was read from another, or from the revision undone: a value missing is found by an
// "absent", where another file's would be answered as the series' own.
func RestoreEditSearch(ctx context.Context, tx SendingTx, correction string, restored map[string][]byte) error {
	type kept struct{ seriesUID, text string }
	var all []kept
	err := tx.Query(ctx, `SELECT series_uid, prior FROM correction_search WHERE correction_id = ?`, []any{correction}, func(r Row) error {
		var k kept
		err := r.Scan(&k.seriesUID, &k.text)
		all = append(all, k)
		return err
	})
	if err != nil {
		return err
	}
	for _, k := range all {
		id, found, err := seriesIDOf(ctx, tx, k.seriesUID)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		var kept keptRow
		if err := json.Unmarshal([]byte(k.text), &kept); err != nil {
			return err
		}
		row, err := restoredRow(ctx, tx, id, kept, restored)
		if err != nil {
			return err
		}
		// The row an undo gives back was read from the file with the lowest UID
		// there was then; a file with a lower one that arrived since has
		// given the series its row, which the lowest-instance rule keeps, as at
		// archive.
		if err := WriteSearch(ctx, tx, id, row, search.LowestOrSame); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM correction_search WHERE correction_id = ?`, correction)
	return err
}

// restoredRow returns the row an undo gives the series with the id back for
// the row kept, as RestoreEditSearch says.
func restoredRow(ctx context.Context, tx SendingTx, seriesID int64, kept keptRow, restored map[string][]byte) (search.Row, error) {
	if line, ok := restored[kept.Source]; ok && !kept.IsZero() {
		if row, ok := search.ExtractLine(line, kept.Source); ok {
			return row, nil
		}
	}
	row := kept.Normal()
	current, held, err := ReadSearch(ctx, tx, seriesID)
	if err != nil || !held {
		return row, err
	}
	// A line put back that could not keep its header (a data set past the
	// length a line holds) says the series' values now are the revision
	// undone's, not the file's the row was read from, though both have one
	// UID.
	_, undone := restored[kept.Source]
	if undone || current.Source != kept.Source {
		// The kept row has no cell of an extra attribute it was read
		// without, and an attribute not named keeps its rows
		// (writeExtraRows): each is named, empty.
		extra := make(map[string]search.Cell, len(current.Extra))
		for f := range current.Extra {
			extra[f] = kept.Extra[f]
		}
		row.Extra = extra
		return row, nil
	}
	if len(kept.Unread) == 0 {
		return row, nil
	}
	current = current.Normal()
	row.Cells = slices.Clone(row.Cells)
	for i, a := range search.Attributes() {
		if slices.Contains(kept.Unread, a.Keyword) {
			row.Cells[i] = current.Cells[i]
		}
	}
	return row, nil
}

// applyDeleteSearch gives the series of r, in the transaction that hides its
// one instance, the search row read from the next lowest instance it holds
// (rows, by Series Instance UID), when the row it has was read from the
// instance hidden: the row as it was is kept with the correction for its undo
// (keepSearch). A series rows does not name, its metadata not read, is left
// with no value: the hidden file's is not the series' any more.
func applyDeleteSearch(ctx context.Context, tx SendingTx, correction string, r targetRows, rows map[string]search.Row) error {
	id := r.instance.seriesID
	prior, held, err := keepSearch(ctx, tx, id)
	if err != nil || !held || prior.Source != r.instance.uid {
		return err
	}
	text, err := json.Marshal(prior)
	if err != nil {
		return err
	}
	seriesUID := r.seriesList[0].seriesUID
	if _, err := tx.Exec(ctx, `INSERT INTO correction_search (correction_id, series_uid, prior) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		correction, seriesUID, string(text)); err != nil {
		return err
	}
	row, ok := rows[seriesUID]
	if !ok {
		row = search.Empty()
	}
	return WriteSearch(ctx, tx, id, row, search.Replace)
}

// showInstanceSearch gives the series the instance uid is shown in again, by
// the undo of its delete, the values of that file when it is the lowest the
// series holds, whether or not the delete kept a search row: the series may
// have had none then, and an attribute filled since was read from another
// file. line is the instance's line of the series' metadata. Without one that
// can be read, a row read from a file with a higher UID is emptied, as is a
// series with no row, whose extra attributes may have been filled: none of it
// is this file's.
func showInstanceSearch(ctx context.Context, tx SendingTx, correction, uid string, line []byte) error {
	var id int64
	var lowest string
	found, err := tx.QueryRow(ctx, `SELECT p.id, coalesce(`+lowestHeldSQL+`, '') FROM series AS p
		JOIN hidden_instances AS h ON h.series_id = p.id WHERE h.correction_id = ? AND h.sop_instance_uid = ?`, []any{correction, uid}, &id, &lowest)
	if err != nil || !found || lowest != uid {
		return err
	}
	if row, ok := search.ExtractLine(line, uid); ok {
		return WriteSearch(ctx, tx, id, row, search.LowestOrSame)
	}
	current, held, err := ReadSearch(ctx, tx, id)
	if err != nil || held && current.Source <= uid {
		return err
	}
	return WriteSearch(ctx, tx, id, search.Empty(), search.Replace)
}
