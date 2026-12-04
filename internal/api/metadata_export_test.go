// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MetaInstance answers the header of one instance held in store as the
// metadata service does, for the line the instance has in the series'
// metadata file and a header bound of limit bytes, so a test can give it a
// file and a line that reception does not make.
func MetaInstance(ctx context.Context, store blob.Store, tenantName string, path label.Path, limit int64, held tenant.SeriesInstance, in sidecar.Instance) (*v1.InstanceMetadata, error) {
	s := &metaSource{store: store, tenant: tenantName, path: path, limit: limit}
	return s.instance(ctx, held, in)
}

// SearchLine is what a search's read of an instance's data set from its file
// gave (seriesLines.full): the data set's length, the bytes the search
// counts as read after it, whether it met the search's bound, and the
// status of a refusal the protocol names, 0 for none.
type SearchLine struct {
	Dataset, Read int64
	Bound         bool
	Status        int
	Err           error
}

// MetaSearchLine reads the data set of the instance held in store, whose
// line in holds none, as a search does that has read read bytes of its
// bound of maxRead, under a header bound of limit bytes.
func MetaSearchLine(ctx context.Context, store blob.Store, path label.Path, limit int64, held tenant.SeriesInstance, in sidecar.Instance, maxRead, read int64) SearchLine {
	src := &metaSource{store: store, tenant: "lab1", path: path, limit: limit}
	ls := &lines{read: read, max: maxRead}
	// The line is held as read, so only the instance's file is read.
	sl := &seriesLines{src: src, close: func() {}, owner: ls, rd: sidecar.NewReader(strings.NewReader("")), last: held.SOPInstanceUID, held: in}
	got, err := sl.full(ctx, held)
	out := SearchLine{Dataset: int64(len(got.Dataset)), Read: ls.read, Bound: errors.Is(err, errMetadataBudget), Err: err}
	if perr := (*dicomweb.Error)(nil); errors.As(err, &perr) {
		out.Status = perr.Status
	}
	return out
}

// MetaPage answers the headers of held, instances of the series at path whose
// metadata file store holds, as one page of the metadata service does.
func MetaPage(ctx context.Context, store blob.Store, tenantName string, path label.Path, held []tenant.SeriesInstance) ([]*v1.InstanceMetadata, error) {
	key, err := layout.MetadataKey(path)
	if err != nil {
		return nil, err
	}
	s := &metaSource{store: store, tenant: tenantName, path: path, key: key, limit: 1 << 20}
	return s.page(ctx, held)
}

// MetaFrame answers where frame n of the instance held lies in its file,
// from the series' metadata file that store holds, as a frame route does.
func MetaFrame(ctx context.Context, store blob.Store, path label.Path, limit int64, held tenant.SeriesInstance, n int) (StoredFrame, error) {
	key, err := layout.MetadataKey(path)
	if err != nil {
		return StoredFrame{}, err
	}
	s := &metaSource{store: store, tenant: "lab1", path: path, key: key, limit: limit}
	return s.frame(ctx, held, n)
}

// MetaFrameOf answers frame n of the instance held from the line given,
// so a test can give it a line that reception does not make.
func MetaFrameOf(ctx context.Context, store blob.Store, path label.Path, limit int64, held tenant.SeriesInstance, in sidecar.Instance, n int) (StoredFrame, error) {
	s := &metaSource{store: store, tenant: "lab1", path: path, limit: limit}
	return s.frameOf(ctx, held, in, n)
}
