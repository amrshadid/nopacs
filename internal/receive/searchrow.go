// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/search"
)

// searchRow returns what the search table holds of the series the files in
// puts belong to: the values of the file with the lowest SOP Instance UID,
// read from its header as the archive keeps it (de-identified, never the
// original a profile changed), in the DICOM JSON form the metadata file
// holds, so a rebuild or a backfill from that file reads the same values.
// first is the header of puts[0], already read; another file's header is
// read only when it has the lower UID. A header that cannot be read gives
// the zero row: the series is archived without values to search by, never
// refused for it.
func (p *Pipeline) searchRow(ctx context.Context, puts []written, first *header.Header) search.Row {
	low := 0
	for i, wr := range puts {
		if wr.f.SOPInstanceUID < puts[low].f.SOPInstanceUID {
			low = i
		}
	}
	h := first
	if low != 0 {
		f, err := p.openPut(puts[low])
		if err != nil {
			return search.Row{}
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return search.Row{}
		}
		if h, err = header.ReadWithin(f, info.Size(), p.headerLimit(ctx)); err != nil {
			return search.Row{}
		}
	}
	js, err := h.DICOMJSON()
	if err != nil {
		return search.Row{}
	}
	return search.ExtractJSON(js, puts[low].f.SOPInstanceUID)
}

// instanceRow returns the instance search row of a line, read from the
// data set ds its text was written from (sidecarLine) rather than from the
// text, which would be decoded whole again for the few attributes the row
// holds, on the one goroutine that merges a series' lines. For a line that
// keeps its data set it gives what search.ExtractInstanceJSON gives of that
// data set (TestInstanceRowOfTheHeaderIsTheLines). A line that omitted its
// data set for its length (sidecar.MaxDataset) still has its row: the
// values are those of the header the archive read, which a search by an
// instance's attribute answers from, where the line holds none to read. The
// zero row, the catalog's columns only, is for a header that gave no data
// set (ds nil).
func instanceRow(ds *dataset.Dataset) search.InstanceRow {
	if ds == nil {
		return search.InstanceRow{}
	}
	return search.ExtractInstance(ds)
}
