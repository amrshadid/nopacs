// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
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
// nothing of it. Such an extra attribute is left out of the row's Extra and
// such a built-in one is named in Unread, so an undo that gives the row back
// knows the cell was not read: the fill may have passed the series by then,
// and no job would write it again, so the series is left owing it
// (givenBack.missing).
type keptRow struct {
	search.Row
	// Unread names the built-in attributes the row was read without.
	Unread []string `json:"u,omitempty"`
	// Owed says the series owed values when the row was read: a cell with
	// none may hold none only because a storage did not answer.
	Owed bool `json:"owed,omitempty"`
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
	if k.Owed, err = exists(ctx, tx, `SELECT 1 FROM search_owed WHERE series_id = ?`, seriesID); err != nil {
		return keptRow{}, false, err
	}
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
// edited, or one with a higher UID (search.LowestOrSame). Values the series
// owed are paid by it (settleSearch).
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
	if err := WriteSearch(ctx, tx, id, row, search.LowestOrSame); err != nil {
		return err
	}
	return settleSearch(ctx, tx, id, row.Source)
}

// RestoreEditSearch gives each series an edit changed the search row it had
// before, in the transaction that undoes the edit, and drops what was kept.
// A row is given back only where its source is the current row's or lower
// (search.LowestOrSame).
//
// restored holds, by SOP Instance UID, the line of the series' metadata each
// instance the undo puts back is restored with. When it holds the line of
// the file the kept row was read from, the row is read again from that
// line's data set, built-in attributes and extra ones: the file is the one
// the row was read from, and every attribute the tenant holds now is read
// from it, those being filled or added since the row was kept included.
// When the series' row is read from a file the undo does not touch, it
// stays as it is. Otherwise the kept row is given back, each attribute it
// was read without (keptRow) left with no value: a value missing is found
// by an "absent", where another file's, or the revision undone's, would be
// answered as the series' own.
//
// A series left with a value missing so owes it (oweSearch) when unread
// says a later read may give it: the line was not read, or holds no header
// while its file may.
func (k Sending) RestoreEditSearch(ctx context.Context, tx SendingTx, correction string, restored map[string][]byte, unread bool, now time.Time) error {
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
	for _, a := range all {
		id, found, err := seriesIDOf(ctx, tx, a.seriesUID)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		var kept keptRow
		if err := json.Unmarshal([]byte(a.text), &kept); err != nil {
			return err
		}
		g, err := restoredRow(ctx, tx, id, kept, restored)
		if err != nil {
			return err
		}
		if g.stands {
			continue
		}
		if err := WriteSearch(ctx, tx, id, g.row, g.mode); err != nil {
			return err
		}
		switch {
		case g.whole:
			err = settleSearch(ctx, tx, id, g.row.Source)
		case g.missing && unread:
			// A row a lower file gave the series since was kept, and
			// misses nothing.
			var written bool
			written, err = exists(ctx, tx, `SELECT 1 FROM series_search WHERE series_id = ? AND source_uid = ?`, id, g.row.Source)
			if err == nil && written {
				err = k.oweSearch(ctx, tx, id, now)
			}
		}
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM correction_search WHERE correction_id = ?`, correction)
	return err
}

// givenBack is what an undo does with a series' search row.
type givenBack struct {
	// stands leaves the row the series has: the undo changed nothing it was
	// read from.
	stands bool
	row    search.Row
	// mode is how row is written. The row an undo gives back was read from
	// the file with the lowest UID there was then; a file with a lower one
	// that arrived since has given the series its row, which the
	// lowest-instance rule keeps, as at archive (search.LowestOrSame).
	mode search.Mode
	// whole says every cell of row was read from its file; missing, that some
	// hold no value only because none was read.
	whole, missing bool
}

// restoredRow returns the row an undo gives the series with the id back for
// the row kept, as RestoreEditSearch says.
func restoredRow(ctx context.Context, tx SendingTx, seriesID int64, kept keptRow, restored map[string][]byte) (givenBack, error) {
	current, held, err := ReadSearch(ctx, tx, seriesID)
	if err != nil {
		return givenBack{}, err
	}
	line, undone := restored[kept.Source]
	// The kept row's file is not the series' while the row is read from a
	// lower one, as when an arrival gave a series without values its row and
	// the edit then read the lowest file: the current row's file is then the
	// one to ask for, below.
	if undone && !kept.IsZero() && (!held || current.Source >= kept.Source) {
		if row, ok := search.ExtractLine(line, kept.Source); ok {
			return givenBack{row: row, mode: search.LowestOrSame, whole: true}, nil
		}
	}
	row := kept.Normal()
	if !held {
		return givenBack{row: row, mode: search.LowestOrSame, missing: kept.Owed}, nil
	}
	if current.Source != kept.Source {
		shows, err := exists(ctx, tx, `SELECT 1 FROM instances WHERE series_id = ? AND sop_instance_uid = ?`, seriesID, kept.Source)
		if err != nil {
			return givenBack{}, err
		}
		if !shows || kept.Source > current.Source {
			// The row kept is not the series' any more: it was read from no
			// file, from one hidden since, or from one above the file the
			// row is read from now. Where the undo puts that file back, the
			// row holds the revision undone's values, and is read again.
			line, back := restored[current.Source]
			if !back {
				return givenBack{stands: true}, nil
			}
			if row, ok := search.ExtractLine(line, current.Source); ok {
				return givenBack{row: row, mode: search.Replace, whole: true}, nil
			}
			return givenBack{row: search.Empty(), mode: search.Replace, missing: true}, nil
		}
	}
	if current.Source == kept.Source && !undone {
		// The undo does not touch the file the row was read from, and the
		// row may have gained values since it was kept (a fill, a read of
		// those owed), which the kept one would wipe.
		return givenBack{stands: true}, nil
	}
	// A line put back that could not keep its header (a data set past the
	// length a line holds) says the series' values now are the revision
	// undone's, not the file's the row was read from, though both have one
	// UID. The kept row has no cell of an extra attribute it was read
	// without, and an attribute not named keeps its rows (writeExtraRows):
	// each is named, empty.
	missing := kept.Owed || len(kept.Unread) > 0
	extra := make(map[string]search.Cell, len(current.Extra))
	for f := range current.Extra {
		cell, read := kept.Extra[f]
		extra[f], missing = cell, missing || !read
	}
	row.Extra = extra
	return givenBack{row: row, mode: search.LowestOrSame, whole: !missing, missing: missing}, nil
}

// applyDeleteSearch gives the series of r, in the transaction that hides its
// one instance, the search row read from the next lowest instance it holds
// (rows, by Series Instance UID), when the row it has was read from the
// instance hidden: the row as it was is kept with the correction for its undo
// (keepSearch). A series rows does not name is left with no value: the hidden
// file's is not the series' any more. It owes the values (oweSearch) when
// unread says they were not read because a storage did not answer, and so
// does one whose row was read from an instance hidden since, whose values
// are no more its own, or not the lowest any more.
func (k Sending) applyDeleteSearch(ctx context.Context, tx SendingTx, correction string, r targetRows, rows map[string]search.Row, unread bool, now time.Time) error {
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
	row, read := rows[seriesUID]
	if read {
		shows, err := exists(ctx, tx, `SELECT 1 FROM instances WHERE series_id = ? AND sop_instance_uid = ?`, id, row.Source)
		if err != nil {
			return err
		}
		if !shows {
			read, unread = false, true
		}
	}
	if !read {
		row = search.Empty()
	}
	if err := WriteSearch(ctx, tx, id, row, search.Replace); err != nil {
		return err
	}
	if !read {
		if !unread {
			return nil
		}
		return k.oweSearch(ctx, tx, id, now)
	}
	lowest, _, err := lowestHeld(ctx, tx, id)
	if err != nil {
		return err
	}
	if lowest != row.Source {
		return k.oweSearch(ctx, tx, id, now)
	}
	return settleSearch(ctx, tx, id, row.Source)
}

// showInstanceSearch gives the series the instance uid is shown in again, by
// the undo of its delete, the values of that file when it is the lowest the
// series holds, whether or not the delete kept a search row: the series may
// have had none then, and an attribute filled since was read from another
// file. line is the instance's line of the series' metadata. Without one that
// can be read, a row read from a file with a higher UID is emptied, as is a
// series with no row, whose extra attributes may have been filled: none of it
// is this file's. The series then owes its values when the line was not read
// (tenant.ShownLine.Unread).
func (k Sending) showInstanceSearch(ctx context.Context, tx SendingTx, correction, uid string, line tenant.ShownLine, now time.Time) error {
	var id int64
	var lowest string
	found, err := tx.QueryRow(ctx, `SELECT p.id, coalesce(`+lowestHeldSQL+`, '') FROM series AS p
		JOIN hidden_instances AS h ON h.series_id = p.id WHERE h.correction_id = ? AND h.sop_instance_uid = ?`, []any{correction, uid}, &id, &lowest)
	if err != nil || !found || lowest != uid {
		return err
	}
	if row, ok := search.ExtractLine(line.Line, uid); ok {
		if err := WriteSearch(ctx, tx, id, row, search.LowestOrSame); err != nil {
			return err
		}
		return settleSearch(ctx, tx, id, uid)
	}
	current, held, err := ReadSearch(ctx, tx, id)
	if err != nil || held && current.Source <= uid {
		return err
	}
	if err := WriteSearch(ctx, tx, id, search.Empty(), search.Replace); err != nil || !line.Unread {
		return err
	}
	return k.oweSearch(ctx, tx, id, now)
}
