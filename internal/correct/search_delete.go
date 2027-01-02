// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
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
// deleted. No row when the series holds no other instance or its metadata
// cannot be read, and a row with no value when that file gives no header,
// each failure logged: the series is then left with no search value, since
// the deleted file's are not its own any more.
//
// unread says there is no row because it was not read, so that the delete
// records the series as owing its values (tenant.SearchOwing): a storage or
// the database did not answer, or the series held no other instance yet. A
// delete that then takes the last one records nothing, as it hides the
// series.
func (l SeriesLeft) Search(ctx context.Context, c tenant.Correction) (rows map[string]search.Row, unread bool) {
	rows, unread, err := l.read(ctx, c)
	switch {
	case err == nil:
	case unread:
		l.Log.Warn("the values of a series could not be read after a delete; if its search values were the deleted file's, it keeps none until they are read again, which the server does by itself",
			"correction", c.ID, "error", fault.Message(err))
	default:
		l.Log.Warn("the header of the next file of a series could not be read after a delete; if its search values were the deleted file's, it keeps none until it is rebuilt",
			"correction", c.ID, "error", fault.Message(err))
	}
	return rows, unread
}

// read is Search, with why there is no row, or one with no value.
func (l SeriesLeft) read(ctx context.Context, c tenant.Correction) (rows map[string]search.Row, unread bool, err error) {
	seriesList, err := l.Store.CorrectionSeries(ctx, c.ID)
	if err != nil || len(seriesList) != 1 {
		return nil, err != nil, err
	}
	s := seriesList[0]
	next, err := l.lowest(ctx, s, c.Target.Instance)
	if fault.KindOf(err) == fault.NotFound {
		return nil, false, nil // the catalog holds no such series to give a row to
	}
	if err != nil || next == "" {
		return nil, true, err
	}
	st, err := l.OpenStorage(ctx, s.Storage)
	if err != nil {
		return nil, true, err
	}
	var bound int64
	if l.HeaderLimit != nil {
		if bound, err = l.HeaderLimit(ctx); err != nil {
			return nil, true, err
		}
	}
	row, noHeader, err := rowOfInstance(ctx, st, s.Path, next, "", bound)
	if noHeader {
		// The row names the file all the same, so that a later correction of
		// another instance does not give the series that one's values.
		return map[string]search.Row{s.SeriesUID: search.ExtractJSON([]byte("{}"), next)}, false, err
	}
	if err != nil {
		return nil, true, err
	}
	return map[string]search.Row{s.SeriesUID: row}, false, nil
}

// rowOfInstance returns the search row the header of the instance uid gives
// the series at p, read from its line of the series' metadata on st, or from
// its file when the line could not keep the header. With key, the line must
// name the object at key: a correction that rewrote the metadata and has not
// published it, or was stopped, leaves lines of a revision the catalog does
// not hold.
//
// noHeader, with an error, says the instance's file answered and gives no
// header however often it is asked (headerless). Any other error is a read
// that may succeed later, a metadata file not found included: the series has
// one while the catalog holds it.
func rowOfInstance(ctx context.Context, st storedheader.Store, p label.Path, uid, key string, bound int64) (row search.Row, noHeader bool, err error) {
	line, err := lineOf(ctx, st, p, uid)
	if err != nil {
		return search.Row{}, false, err
	}
	in, err := sidecar.ParseInstance(line)
	if err != nil {
		return search.Row{}, false, fault.Wrap(fault.Internal, err, "an instance's line cannot be read back")
	}
	if key != "" && in.Key != key {
		return search.Row{}, false, fault.New(fault.Precondition, "the series' metadata names another revision of the instance than the catalog")
	}
	row, err = searchRow(ctx, st, in, bound)
	return row, headerless(err), err
}

// headerless reports whether err says a file answered and holds no usable
// header, so that no later read of it would answer otherwise. It is narrower
// than storedheader.Unreadable, which serves passes that do not come back to
// a file: one held in a cold tier is read once somebody recalls it (no read
// here asks for that), and one missing from its storage once it is put back,
// so both are still to be read.
func headerless(err error) bool {
	return err != nil && storedheader.Unreadable(err) && !errors.Is(err, blob.ErrNotOnline) && fault.KindOf(err) != fault.NotFound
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
// instance delete has once it is published, and whether it was not read
// (SeriesLeft.Search).
func (e *Engine) searchAfterInstanceDelete(ctx context.Context, c tenant.Correction) (rows map[string]search.Row, unread bool) {
	store, ok := e.cfg.Store.(interface {
		tenant.Corrections
		tenant.InstanceReads
	})
	if !ok {
		return nil, false
	}
	return SeriesLeft{Store: store, OpenStorage: e.cfg.OpenStorage, Log: e.cfg.Log, HeaderLimit: e.cfg.HeaderLimit}.Search(ctx, c)
}

// lineShownAgain returns, for a committed delete of one instance, the
// instance's line of its series' metadata, which keeps it until the purge,
// with the data set of the instance's file when the line could not keep it,
// for the undo to read the series' search values again from; none for any
// other correction. A line that cannot be read does not refuse the undo: it
// is logged, and the undo leaves the attributes it cannot answer for empty,
// to be read again later unless the file gives no header (Unread).
func (e *Engine) lineShownAgain(ctx context.Context, c tenant.Correction) tenant.ShownLine {
	if c.Kind != record.KindDelete || c.Level != record.LevelInstance || c.State != record.StateCommitted {
		return tenant.ShownLine{}
	}
	line, noHeader, err := e.readLineShown(ctx, c)
	switch {
	case err == nil:
		return tenant.ShownLine{Line: line}
	case noHeader:
		e.cfg.Log.Warn("the header of an instance shown again could not be read; its series keeps no value of an attribute filled since the delete",
			"correction", c.ID, "error", fault.Message(err))
		return tenant.ShownLine{}
	}
	e.cfg.Log.Warn("the values of an instance shown again could not be read; what its series' search values miss is read again later, by the server itself",
		"correction", c.ID, "error", fault.Message(err))
	return tenant.ShownLine{Unread: true}
}

// readLineShown reads lineShownAgain's line, noHeader as rowOfInstance's.
func (e *Engine) readLineShown(ctx context.Context, c tenant.Correction) (line []byte, noHeader bool, err error) {
	seriesList, err := e.cfg.Store.CorrectionSeries(ctx, c.ID)
	if err != nil {
		return nil, false, err
	}
	if len(seriesList) != 1 {
		return nil, false, fault.New(fault.Internal, "a delete of one instance touches one series")
	}
	st, err := e.cfg.OpenStorage(ctx, seriesList[0].Storage)
	if err != nil {
		return nil, false, err
	}
	bound, err := e.headerBound(ctx)
	if err != nil {
		return nil, false, err
	}
	if line, err = lineOf(ctx, st, seriesList[0].Path, c.Target.Instance); err != nil {
		return nil, false, err
	}
	line, err = lineForSearch(ctx, st, line, bound)
	return line, headerless(err), err
}
