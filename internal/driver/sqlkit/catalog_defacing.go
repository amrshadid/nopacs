// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// SeriesDefacingOf returns the read of which of the series of these Series
// Instance UIDs, at least one, hold a record of defacing: series_defacing's
// key, one probe a series.
func (c CatalogSQL) SeriesDefacingOf(uids []string) CatalogRead {
	b := &builder{c: c}
	marks := make([]string, len(uids))
	for i, u := range uids {
		marks[i] = b.arg(u)
	}
	b.cond = append(b.cond, "series_uid IN ("+strings.Join(marks, ", ")+")")
	return b.one("series_uid", "series_defacing")
}

// seriesWithoutDefacing reads, after the row after, up to limit CT and MR
// series of the newest-first list f that hold no record of defacing, and the
// key the next page goes on from, nil when the list is at its end.
//
// The rows are read in the order of the index f's other filters name, a
// batch at a time, and their records looked up by key. No index holds the
// series that lack a record, and in an archive where every series has one a
// single statement would read them all to answer an empty page: so a page
// examines at most tenant.MaxDefacingExamined series, and the key it goes on
// from is that of the last one examined, kept or not.
//
// A list that leaves out the series archived as received drops them here
// and not in the statement, which would read past any number of them
// unseen by that bound.
func (c CatalogReader[T]) seriesWithoutDefacing(ctx context.Context, f tenant.SeriesFilter, studyID int64, after *CatalogKey, limit int) ([]seriesRow, *CatalogKey, error) {
	modality := f.Modality
	omit := f.Originals == tenant.OriginalsHidden || f.Originals == tenant.OriginalsOmitted
	if omit {
		// The key a page goes on from names a row examined, one left out
		// included, to a caller who may not learn that row's modality: so the
		// statement reads the rows of every modality, as the list without
		// this filter shows them, and the modality is tested here.
		f.Originals, f.Modality = tenant.OriginalsAll, ""
	}
	return keptOf(after, limit, func(after *CatalogKey, size int) ([]seriesRow, []bool, error) {
		batch, err := rows(ctx, c.Run, "the series cannot be listed", c.SQL.Series(f, studyID, after, size), c.scanSeries)
		if err != nil {
			return nil, nil, err
		}
		recorded, err := c.withDefacingRecord(ctx, batch)
		if err != nil {
			return nil, nil, err
		}
		keep := make([]bool, len(batch))
		for i, r := range batch {
			omitted := omit && r.s.AsReceived
			asked := modality == "" || r.s.Values.Modality == modality
			keep[i] = asked && tenant.DefacedModality(r.s.Values.Modality) && !recorded[r.s.SeriesUID] && !omitted
		}
		return batch, keep, nil
	})
}

// keptOf reads a list through read, a batch of size rows after a key at a
// time, each row with whether it is kept, until limit rows are kept, the
// list ends (a batch shorter than size) or tenant.MaxDefacingExamined rows
// were read. It returns the rows kept and the key to go on after, nil at the
// list's end.
func keptOf(after *CatalogKey, limit int, read func(after *CatalogKey, size int) ([]seriesRow, []bool, error)) ([]seriesRow, *CatalogKey, error) {
	var kept []seriesRow
	for examined := 0; examined < tenant.MaxDefacingExamined; {
		size := min(tenant.MaxDefacingBatch, tenant.MaxDefacingExamined-examined)
		batch, keep, err := read(after, size)
		if err != nil {
			return nil, nil, err
		}
		for i := range batch {
			if keep[i] {
				if len(kept) == limit {
					// One more than the page holds: it goes on after the
					// last row kept.
					return kept, &kept[limit-1].key, nil
				}
				kept = append(kept, batch[i])
			}
			after = &batch[i].key
		}
		if len(batch) < size {
			return kept, nil, nil
		}
		examined += len(batch)
	}
	return kept, after, nil
}

// withDefacingRecord returns, by Series Instance UID, the CT and MR series
// of batch that hold a record of defacing.
func (c CatalogReader[T]) withDefacingRecord(ctx context.Context, batch []seriesRow) (map[string]bool, error) {
	var uids []string
	for _, r := range batch {
		if tenant.DefacedModality(r.s.Values.Modality) {
			uids = append(uids, r.s.SeriesUID)
		}
	}
	if len(uids) == 0 {
		return nil, nil
	}
	found, err := rows(ctx, c.Run, "the series' defacing cannot be read", c.SQL.SeriesDefacingOf(uids),
		func(row Row, uid *string) error { return row.Scan(uid) })
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(found))
	for _, u := range found {
		out[u] = true
	}
	return out, nil
}
