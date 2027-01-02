// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The series whose search values are owed (tenant.SearchOwing), as SQL both
// drivers run: a row of search_owed, written by the transaction that leaves
// a search row without values because a storage did not answer, and dropped
// by the one that writes them.

// searchOwedTable is the table of the series whose search values are owed.
// A hidden series' row is kept beside its search rows, in the table of the
// same name after "hidden_".
const searchOwedTable = "search_owed"

// seriesSearchTables returns the tables that hold rows of a series' search,
// by series_id, each with its hidden one: the search tables and what the
// series owes them. They leave the catalog and come back to it together.
func seriesSearchTables() []string { return append(search.Tables(), searchOwedTable) }

// oweSearch records that the series with the id owes search values, lost at
// now and due to be read at once. A series that owed some already keeps its
// place: what answers one read answers for both.
func (k Sending) oweSearch(ctx context.Context, tx SendingTx, seriesID int64, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO search_owed (series_id, since, attempts, next_try) VALUES (?, ?, 0, ?) ON CONFLICT (series_id) DO NOTHING`,
		seriesID, k.D.Time(now), k.D.Time(now))
	return err
}

// settleSearch drops what the series with the id owes, its row just written
// whole from the header of the instance source, when that is the lowest it
// holds: from any other, the values are still to be read.
func settleSearch(ctx context.Context, tx SendingTx, seriesID int64, source string) error {
	_, err := tx.Exec(ctx, `DELETE FROM search_owed WHERE series_id = ?
		AND (SELECT min(i.sop_instance_uid) FROM instances AS i WHERE i.series_id = ?) = ?`, seriesID, seriesID, source)
	return err
}

// lowestHeld returns the lowest SOP Instance UID the series with the id
// holds, and the key of its object as the catalog keeps it (empty for the
// layout's), or nothing when it holds none.
func lowestHeld(ctx context.Context, tx SendingTx, seriesID int64) (uid, key string, err error) {
	_, err = tx.QueryRow(ctx, `SELECT sop_instance_uid, storage_key FROM instances WHERE series_id = ? ORDER BY sop_instance_uid LIMIT 1`,
		[]any{seriesID}, &uid, &key)
	return uid, key, err
}

// searchOwedDueSQL reads a page of the series whose values are due to be
// read, after a position: search_owed_due, then for each row of the page its
// series by key and the lowest instance it holds, empty when it holds none
// (instances_by_series). Neither is joined: Postgres may join by walking
// every series, or every instance, of the tenant instead, when its
// statistics let it expect many rows due, as those of a table just made or
// just emptied do. A row whose series is gone has empty labels.
var searchOwedDueSQL = `SELECT o.series_id, o.since, o.attempts, o.next_try, ` +
	owedSeries("patient_label") + `, ` + owedSeries("study_label") + `, ` + owedSeries("label") + `, ` + owedSeries("storage") + `,
		(SELECT p.manifest_sha256 FROM series AS p WHERE p.id = o.series_id), ` + lowestOwed("sop_instance_uid") + `, ` + lowestOwed("storage_key") + `
	FROM search_owed AS o WHERE o.next_try <= ? AND (o.next_try, o.series_id) > (?, ?)
	ORDER BY o.next_try, o.series_id LIMIT ?`

// owedSeries returns the SQL of a text column of the series of a due row,
// empty when the series is gone.
func owedSeries(column string) string {
	return `coalesce((SELECT p.` + column + ` FROM series AS p WHERE p.id = o.series_id), '')`
}

// lowestOwed returns the SQL of a column of the lowest instance the series of
// a due row holds, empty when it holds none.
func lowestOwed(column string) string {
	return `coalesce((SELECT i.` + column + ` FROM instances AS i WHERE i.series_id = o.series_id ORDER BY i.sop_instance_uid LIMIT 1), '')`
}

// SearchOwedDue implements tenant.SearchOwing.
func (k Sending) SearchOwedDue(ctx context.Context, after tenant.SearchOwed, now time.Time, limit int) ([]tenant.SearchOwed, error) {
	if limit < 1 || limit > tenant.MaxSearchOwedPage {
		return nil, fault.New(fault.Invalid, "a page of series holds 1 to "+strconv.Itoa(tenant.MaxSearchOwedPage))
	}
	if err := master.ValidateTime("time", now); err != nil {
		return nil, err
	}
	var out []tenant.SearchOwed
	err := k.Host.Read(ctx, "the series whose search values are owed cannot be listed", func(tx SendingTx) error {
		out = nil
		err := tx.Query(ctx, searchOwedDueSQL, []any{k.D.Time(now), k.D.Time(after.NextTry), after.ID, limit}, func(r Row) error {
			var s tenant.SearchOwed
			var manifest []byte
			var since, next DBTime
			err := r.Scan(&s.ID, &since, &s.Attempts, &next, &s.Path.Patient, &s.Path.Study, &s.Path.Series, &s.Storage, &manifest, &s.Lowest, &s.Key)
			if err != nil || s.Path.Patient == "" {
				return err
			}
			s.Since, s.NextTry, s.Manifest = since.T, next.T, ToSHA256(manifest)
			out = append(out, s)
			return nil
		})
		if err != nil {
			return err
		}
		for i := range out {
			if out[i].Lowest == "" {
				continue
			}
			if out[i].Key, err = instanceKey(out[i].Key, out[i].Path, out[i].Lowest); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// FillSearchOwed implements tenant.SearchOwing.
func (k Sending) FillSearchOwed(ctx context.Context, f tenant.SearchOwedFill) (bool, error) {
	if err := f.Validate(); err != nil {
		return false, err
	}
	filled := false
	err := k.Host.Write(ctx, "the search values owed cannot be written", func(tx SendingTx) error {
		filled = false
		id := f.Owed.ID
		// The series' row is locked first: a correction or an arrival that
		// changes the series afterwards waits for this, and one that changed
		// it before is seen below.
		var manifest []byte
		var path label.Path
		held, err := tx.QueryRow(ctx, `SELECT manifest_sha256, patient_label, study_label, label FROM series WHERE id = ?`+k.D.Lock,
			[]any{id}, &manifest, &path.Patient, &path.Study, &path.Series)
		if err != nil || !held {
			return err
		}
		owes, err := exists(ctx, tx, `SELECT 1 FROM search_owed WHERE series_id = ?`, id)
		if err != nil || !owes {
			return err
		}
		lowest, key, err := lowestHeld(ctx, tx, id)
		if err != nil || lowest != f.Owed.Lowest {
			return err
		}
		if lowest != "" {
			if key, err = instanceKey(key, path, lowest); err != nil {
				return err
			}
			// A revision written since, under the same UID, has another key:
			// what was read is the revision's before it.
			if key != f.Owed.Key || ToSHA256(manifest) != f.Owed.Manifest {
				return nil
			}
			if err := writeOwed(ctx, tx, id, f); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM search_owed WHERE series_id = ?`, id); err != nil {
			return err
		}
		filled = true
		return nil
	})
	return filled, err
}

// writeOwed gives the series with the id the row of f, which replaces
// whatever it has: f's instance is the lowest it holds.
func writeOwed(ctx context.Context, tx SendingTx, seriesID int64, f tenant.SearchOwedFill) error {
	row := f.Row
	if f.NoHeader {
		// A row read from the file before, as the one kept at its delete
		// was, is the file's still.
		own, err := exists(ctx, tx, `SELECT 1 FROM series_search WHERE series_id = ? AND source_uid = ?`, seriesID, f.Owed.Lowest)
		if err != nil || own {
			return err
		}
		// The row names the file all the same, so a later delete of it is
		// seen to change the series' values.
		row = search.ExtractJSON([]byte("{}"), f.Owed.Lowest)
	}
	return WriteSearch(ctx, tx, seriesID, row, search.Replace)
}

// PostponeSearchOwed implements tenant.SearchOwing.
func (k Sending) PostponeSearchOwed(ctx context.Context, s tenant.SearchOwed, now time.Time) error {
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	attempts := s.Attempts + 1
	return k.Host.Write(ctx, "the next read of search values owed cannot be put off", func(tx SendingTx) error {
		_, err := tx.Exec(ctx, `UPDATE search_owed SET attempts = ?, next_try = ? WHERE series_id = ? AND attempts = ?`,
			attempts, k.D.Time(now.Add(tenant.SearchOwedWait(attempts))), s.ID, s.Attempts)
		return err
	})
}

// SeriesOwingSearch implements tenant.SearchOwing.
func (k Sending) SeriesOwingSearch(ctx context.Context) (int64, error) {
	var n int64
	err := k.Host.Read(ctx, "the series whose search values are owed cannot be counted", func(tx SendingTx) error {
		_, err := tx.QueryRow(ctx, `SELECT count(*) FROM search_owed`, nil, &n)
		return err
	})
	return n, err
}
