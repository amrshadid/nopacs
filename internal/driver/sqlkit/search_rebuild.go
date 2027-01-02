// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/amrshadid/nopacs/internal/search"
)

// searchShadowPage is how many series' rows one read of the shadow gives:
// the rows are written between the reads, and a transaction holds one
// statement's rows open at a time.
const searchShadowPage = 500

// copyShadowSearch makes the search rows of the catalog in use those the
// shadow of prefix sp holds, in the activation's transaction, after its
// series are the shadow's: every row is removed and each series the shadow
// names is given the row the build read from its metadata, so no series
// the rebuild removed keeps a row and every series has the one an archive
// of its files makes.
//
// The instances' search rows are removed with the series' and each
// instance the new catalog holds is given the row the build read from its
// own line (copyShadowInstanceSearch): a row kept from before could name an
// instance the catalog no longer holds, or one whose file the build found
// changed. What a series owed goes too: the build read its values again.
func (k Rebuild) copyShadowSearch(ctx context.Context, tx SendingTx, sp string) error {
	for _, t := range append(seriesSearchTables(), search.InstanceTables()...) {
		// #nosec G202 -- the table names are the registry's.
		if _, err := tx.Exec(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	if err := copyShadowInstanceSearch(ctx, tx, sp); err != nil {
		return err
	}
	type kept struct{ seriesUID, content string }
	after := ""
	for {
		var page []kept
		err := tx.Query(ctx, `SELECT series_uid, content FROM `+sp+`search_shadow WHERE series_uid > ? ORDER BY series_uid LIMIT `+
			strconv.Itoa(searchShadowPage), []any{after}, func(r Row) error {
			var s kept
			err := r.Scan(&s.seriesUID, &s.content)
			page = append(page, s)
			return err
		})
		if err != nil {
			return err
		}
		for _, s := range page {
			id, found, err := seriesIDOf(ctx, tx, s.seriesUID)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			var row search.Row
			if err := json.Unmarshal([]byte(s.content), &row); err != nil {
				return err
			}
			if err := WriteSearch(ctx, tx, id, row.Normal(), search.Replace); err != nil {
				return err
			}
		}
		if len(page) < searchShadowPage {
			return nil
		}
		after = page[len(page)-1].seriesUID
	}
}

// copyShadowInstanceSearch gives each instance the catalog in use holds,
// after its rows are the shadow's, the instance search row the build read
// from its line (shadow prefix sp), in the order of the catalog's index of
// instances by series, searchShadowPage instances to a read, each series'
// instances of a page written together. An instance the shadow keeps no row
// of, which no build leaves, is given the catalog's columns only: every
// instance has a row, its values missing rather than false.
func copyShadowInstanceSearch(ctx context.Context, tx SendingTx, sp string) error {
	type kept struct {
		seriesID     int64
		uid, content string
	}
	var afterSeries int64
	afterUID := ""
	for {
		var page []kept
		// #nosec G202 -- sp is the shadow's prefix, a constant of the driver.
		err := tx.Query(ctx, `SELECT i.series_id, i.sop_instance_uid, coalesce(x.content, '') FROM instances AS i
			LEFT JOIN `+sp+`search_shadow_instances AS x ON x.sop_instance_uid = i.sop_instance_uid
			WHERE (i.series_id, i.sop_instance_uid) > (?, ?) ORDER BY i.series_id, i.sop_instance_uid LIMIT `+strconv.Itoa(searchShadowPage),
			[]any{afterSeries, afterUID}, func(r Row) error {
				var s kept
				err := r.Scan(&s.seriesID, &s.uid, &s.content)
				page = append(page, s)
				return err
			})
		if err != nil {
			return err
		}
		for start := 0; start < len(page); {
			end := start
			var rows []InstanceSearch
			for ; end < len(page) && page[end].seriesID == page[start].seriesID; end++ {
				var row search.InstanceRow
				if c := page[end].content; c != "" {
					if err := json.Unmarshal([]byte(c), &row); err != nil {
						return err
					}
				}
				rows = append(rows, InstanceSearch{UID: page[end].uid, Row: row})
			}
			if err := WriteArchivedInstanceSearch(ctx, tx, page[start].seriesID, rows); err != nil {
				return err
			}
			start = end
		}
		if len(page) < searchShadowPage {
			return nil
		}
		last := page[len(page)-1]
		afterSeries, afterUID = last.seriesID, last.uid
	}
}
