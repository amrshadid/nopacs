// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"encoding/json"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/search"
)

// searchRow returns the search row the header of the file line names gives
// its series: read from the data set the line holds or, when that was too
// long to keep (sidecar.MaxDataset), from the file itself on st, bound bytes
// the most read (receiver.header-limit; header.MaxHeader when not positive).
// The header of such a file is dropped to the elements a search
// can name (search.Row.Searchable), so a correction of many series holds one
// long data set at a time. An error storedheader.Unreadable names is a
// file that gives no header; any other is the storage's.
func searchRow(ctx context.Context, st storedheader.Store, line sidecar.Instance, bound int64) (search.Row, error) {
	js := []byte(line.Dataset)
	if len(js) == 0 {
		var err error
		if js, err = storedheader.Dataset(ctx, st, line.Key, line.Size, bound); err != nil {
			return search.Row{}, err
		}
	}
	row := search.ExtractJSON(js, line.SOPInstanceUID)
	if len(js) > sidecar.MaxDataset {
		row = row.Searchable()
	}
	return row, nil
}

// revisedSearchRow is searchRow for a new revision a correction wrote. A
// revision whose header cannot be read gives a row with no value that still
// names the file as its source, so the publish writes it over the row read
// from the revision before: the old values, a patient's name among them, are
// what the correction may have removed, and are not left to be found.
func (e *Engine) revisedSearchRow(ctx context.Context, st storedheader.Store, id string, line sidecar.Instance) (search.Row, error) {
	bound, err := e.headerBound(ctx)
	if err != nil {
		return search.Row{}, err
	}
	row, err := searchRow(ctx, st, line, bound)
	if err != nil && storedheader.Unreadable(err) {
		e.cfg.Log.Warn("the header of a new revision could not be read; its series keeps no search value until it is rebuilt",
			"correction", id, "error", fault.Message(err))
		return search.ExtractJSON([]byte("{}"), line.SOPInstanceUID), nil
	}
	return row, err
}

// instanceRowOf returns the instance search row of line, an instance's line
// of the series' metadata as JSON: from its data set, or, when the line
// omitted it, from the file on st (bound as searchRow's), cut to the
// elements a search can name. Whether the row came from the file is given
// as well, since only such a row has to be handed to a transaction. A file
// that gives no header gives the empty row, so the old values are not kept.
func instanceRowOf(ctx context.Context, st storedheader.Store, line []byte, bound int64) (search.InstanceRow, bool, error) {
	in, err := sidecar.ParseInstance(line)
	if err != nil {
		return search.InstanceRow{}, false, fault.Wrap(fault.Internal, err, "an instance's line cannot be read back")
	}
	if !in.DatasetOmitted {
		return search.InstanceRow{}, false, nil
	}
	js, err := storedheader.Dataset(ctx, st, in.Key, in.Size, bound)
	if err != nil {
		if storedheader.Unreadable(err) {
			return search.InstanceRow{}, true, nil
		}
		return search.InstanceRow{}, false, err
	}
	return search.ExtractInstanceJSON(js), true, nil
}

// headerBound returns the most bytes of an archived file the engine reads as
// its header: receiver.header-limit when the server gives it, and the reader's
// own bound (header.MaxHeader) when it does not, so a correction keeps the
// search row of a header the installation's limit lets through, whichever
// side of the reader's bound it lies on.
func (e *Engine) headerBound(ctx context.Context) (int64, error) {
	if e.cfg.HeaderLimit == nil {
		return 0, nil
	}
	return e.cfg.HeaderLimit(ctx)
}

// lineWithDataset returns line, an instance's line of the series' metadata
// as JSON, with the data set of the instance's file when the line omitted it,
// and as it is otherwise.
func lineWithDataset(ctx context.Context, st storedheader.Store, line []byte) ([]byte, error) {
	return lineWithData(ctx, st, line, 0, false)
}

// lineForSearch is lineWithDataset for a line a transaction reads the search
// values from (the undo of a delete): the data set read from the file is cut
// to the elements a search can name (search.Row.Searchable) here, outside the
// transaction, so the write lock is held for a few kilobytes of JSON and not
// for the tens of megabytes of sequences that make a header long. bound is
// the most bytes of the file read as its header, as searchRow's.
func lineForSearch(ctx context.Context, st storedheader.Store, line []byte, bound int64) ([]byte, error) {
	return lineWithData(ctx, st, line, bound, true)
}

// lineWithData is lineWithDataset and lineForSearch: the data set read from
// the file is cut when cut is set.
func lineWithData(ctx context.Context, st storedheader.Store, line []byte, bound int64, cut bool) ([]byte, error) {
	in, err := sidecar.ParseInstance(line)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "an instance's line cannot be read back")
	}
	if !in.DatasetOmitted {
		return line, nil
	}
	js, err := storedheader.Dataset(ctx, st, in.Key, in.Size, bound)
	if err != nil {
		return nil, err
	}
	if cut {
		js = search.ExtractJSON(js, in.SOPInstanceUID).Searchable().Header
	}
	in.Dataset, in.DatasetOmitted = js, false
	out, err := json.Marshal(in)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "an instance's line cannot be made")
	}
	return out, nil
}
