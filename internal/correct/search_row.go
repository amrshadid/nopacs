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
// long to keep (sidecar.MaxDataset), from the file itself on st, header.MaxHeader
// the most read. The header of such a file is dropped to the elements a search
// can name (search.Row.Searchable), so a correction of many series holds one
// long data set at a time. An error storedheader.Unreadable names is a
// file that gives no header; any other is the storage's.
func searchRow(ctx context.Context, st storedheader.Store, line sidecar.Instance) (search.Row, error) {
	js := []byte(line.Dataset)
	if len(js) == 0 {
		var err error
		if js, err = storedheader.Dataset(ctx, st, line.Key, line.Size, 0); err != nil {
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
	row, err := searchRow(ctx, st, line)
	if err != nil && storedheader.Unreadable(err) {
		e.cfg.Log.Warn("the header of a new revision could not be read; its series keeps no search value until it is rebuilt",
			"correction", id, "error", fault.Message(err))
		return search.ExtractJSON([]byte("{}"), line.SOPInstanceUID), nil
	}
	return row, err
}

// lineWithDataset returns line, an instance's line of the series' metadata
// as JSON, with the data set of the instance's file when the line omitted it,
// and as it is otherwise.
func lineWithDataset(ctx context.Context, st storedheader.Store, line []byte) ([]byte, error) {
	in, err := sidecar.ParseInstance(line)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "an instance's line cannot be read back")
	}
	if !in.DatasetOmitted {
		return line, nil
	}
	js, err := storedheader.Dataset(ctx, st, in.Key, in.Size, 0)
	if err != nil {
		return nil, err
	}
	in.Dataset, in.DatasetOmitted = js, false
	out, err := json.Marshal(in)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "an instance's line cannot be made")
	}
	return out, nil
}
