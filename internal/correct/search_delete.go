// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SeriesLeft reads what a series holds once deletes of its instances hide
// them: the search row the series then has.
type SeriesLeft struct {
	// Store is the tenant's database.
	Store interface {
		CorrectionSeries(ctx context.Context, id string) ([]tenant.CorrectionSeries, error)
		tenant.InstanceReads
	}
	// OpenStorage returns one of the tenant's storages by name, which stays
	// the caller's to close.
	OpenStorage func(ctx context.Context, name string) (blob.Store, error)
	// Log takes the warning of a series whose metadata cannot be read.
	Log *slog.Logger
	// Gone are the instances, by SOP Instance UID, other deletes hide beside
	// the one asked about while the catalog still shows them.
	Gone map[string]bool
	// HeaderLimit returns receiver.header-limit, the most bytes read of a
	// file as its header; nil reads within header.MaxHeader.
	HeaderLimit func(ctx context.Context) (int64, error)
}

// Search returns, by Series Instance UID, the search row of the series of the
// delete c of one instance, read from the lowest instance the series holds
// without it (from its file, when the metadata could not keep its header), for
// the delete to give the series when its row was read from the instance
// deleted. Nil when the series holds no other instance or its metadata cannot
// be read, and a row with no value when that file gives no header, each
// failure logged: the series is then left with no search value, since the
// deleted file's are not its own any more.
func (l SeriesLeft) Search(ctx context.Context, c tenant.Correction) map[string]search.Row {
	rows, err := l.read(ctx, c)
	if err != nil {
		l.Log.Warn("the metadata of a series could not be read after a delete; if its search values were the deleted file's, it keeps none until it is rebuilt",
			"correction", c.ID, "error", fault.Message(err))
	}
	return rows
}

// read is Search, with why there is no row.
func (l SeriesLeft) read(ctx context.Context, c tenant.Correction) (map[string]search.Row, error) {
	seriesList, err := l.Store.CorrectionSeries(ctx, c.ID)
	if err != nil || len(seriesList) != 1 {
		return nil, err
	}
	s := seriesList[0]
	next, err := l.lowest(ctx, s, c.Target.Instance)
	if fault.KindOf(err) == fault.NotFound {
		return nil, nil // the catalog holds no such series to give a row to
	}
	if err != nil || next == "" {
		return nil, err
	}
	st, err := l.OpenStorage(ctx, s.Storage)
	if err != nil {
		return nil, err
	}
	line, err := lineOf(ctx, st, s.Path, next)
	if err != nil {
		return nil, err
	}
	in, err := sidecar.ParseInstance(line)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "an instance's line cannot be read back")
	}
	var bound int64
	if l.HeaderLimit != nil {
		if bound, err = l.HeaderLimit(ctx); err != nil {
			return nil, err
		}
	}
	row, err := searchRow(ctx, st, in, bound)
	if err != nil && storedheader.Unreadable(err) {
		// The row names the file all the same, so that a later correction of
		// another instance does not give the series that one's values.
		return map[string]search.Row{s.SeriesUID: search.ExtractJSON([]byte("{}"), next)}, err
	}
	if err != nil {
		return nil, err
	}
	return map[string]search.Row{s.SeriesUID: row}, nil
}

// lowest returns the lowest SOP Instance UID the series holds beside uid and
// those gone, or "" when it holds none.
func (l SeriesLeft) lowest(ctx context.Context, s tenant.CorrectionSeries, uid string) (string, error) {
	page := master.Page{Limit: 2}
	if len(l.Gone) > 0 {
		page.Limit = 1000
	}
	for {
		held, next, err := l.Store.ListHeldInstances(ctx, s.Path, page)
		if err != nil {
			return "", err
		}
		for _, in := range held {
			if in.SOPInstanceUID != uid && !l.Gone[in.SOPInstanceUID] {
				return in.SOPInstanceUID, nil
			}
		}
		if next == "" {
			return "", nil
		}
		page.Cursor = next
	}
}

// searchAfterInstanceDelete returns the search row the series of a prepared
// instance delete has once it is published (SeriesLeft.Search).
func (e *Engine) searchAfterInstanceDelete(ctx context.Context, c tenant.Correction) map[string]search.Row {
	store, ok := e.cfg.Store.(interface {
		tenant.Corrections
		tenant.InstanceReads
	})
	if !ok {
		return nil
	}
	return SeriesLeft{Store: store, OpenStorage: e.cfg.OpenStorage, Log: e.cfg.Log, HeaderLimit: e.cfg.HeaderLimit}.Search(ctx, c)
}

// lineShownAgain returns, for a committed delete of one instance, the
// instance's line of its series' metadata, which keeps it until the purge,
// with the data set of the instance's file when the line could not keep it,
// for the undo to read the series' search values again from; nil for any
// other correction. A line that cannot be read does not refuse the undo: it
// is logged, and the undo leaves the attributes it cannot answer for empty.
func (e *Engine) lineShownAgain(ctx context.Context, c tenant.Correction) []byte {
	if c.Kind != record.KindDelete || c.Level != record.LevelInstance || c.State != record.StateCommitted {
		return nil
	}
	seriesList, err := e.cfg.Store.CorrectionSeries(ctx, c.ID)
	if err != nil || len(seriesList) != 1 {
		return nil
	}
	st, err := e.cfg.OpenStorage(ctx, seriesList[0].Storage)
	if err == nil {
		var line []byte
		var bound int64
		if bound, err = e.headerBound(ctx); err == nil {
			if line, err = lineOf(ctx, st, seriesList[0].Path, c.Target.Instance); err == nil {
				line, err = lineForSearch(ctx, st, line, bound)
			}
		}
		if err == nil {
			return line
		}
	}
	e.cfg.Log.Warn("the metadata of an instance shown again could not be read; its series keeps no value of an attribute filled since the delete",
		"correction", c.ID, "error", fault.Message(err))
	return nil
}
