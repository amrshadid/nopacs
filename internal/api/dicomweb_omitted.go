// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fillOmitted is fillFrom for a series whose lowest instance's line, uid's,
// omitted its data set for its length (sidecar.MaxDataset), as an enhanced
// multi-frame image's does: the attributes are read from the instance's file.
// When the file cannot answer (its header is past receiver.header-limit or
// what the request may still read, it is damaged, not online, or its storage
// does not answer) they are those the search tables hold, the values the
// archive step read from the same header: one such series never fails the
// list it is in, and no value the archive can still give is left out.
func (x *webRequest) fillOmitted(ctx context.Context, r *dicomweb.Result, s tenant.CatalogSeries, uid string, want map[tag.Tag]bool, sl *seriesLines) error {
	held, err := x.p.HeldInstance(ctx, pathOf(s), uid)
	if err == nil {
		set, ferr := sl.ofFile(ctx, held)
		if ferr == nil {
			r.FromDataset(set, func(key string) bool { return wantKey(want, key) })
			return nil
		}
		if ctx.Err() != nil {
			return ferr
		}
	} else if fault.KindOf(err) != fault.NotFound {
		return err
	}
	// An instance a delete hid since it was listed is not the series' any
	// more, and the search tables hold the next one's values.
	return x.fillSearched(ctx, r, s, want)
}

// fillSearched puts the attributes want names that r does not hold from the
// search row of the series s.
func (x *webRequest) fillSearched(ctx context.Context, r *dicomweb.Result, s tenant.CatalogSeries, want map[tag.Tag]bool) error {
	var fields []string
	var tags []tag.Tag
	for _, a := range search.Attributes() {
		if t := tag.Tag(a.Tag()); want[t] && !r.Has(t) {
			fields, tags = append(fields, a.Keyword), append(tags, t)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	cond, _, err := query.FromQIDO([]query.QIDOParam{{Key: "SeriesInstanceUID", Value: s.SeriesUID}})
	if err != nil {
		return fault.Wrap(fault.Internal, err, "api: the condition of a series cannot be made")
	}
	got, err := x.p.Search(ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: cond, Fields: fields, Page: master.Page{Limit: 1},
		Hide: originalsFor(x.d) == tenant.OriginalsHidden, Now: x.c.now()})
	if err != nil || len(got.Values) == 0 {
		return err
	}
	for i, t := range tags {
		vals := got.Values[0][fields[i]]
		if len(vals) == 0 {
			continue
		}
		var v any = vals
		if len(vals) == 1 {
			v = vals[0]
		}
		r.Set(t, dataelem.VR(t.GetVR()), v)
	}
	return nil
}
