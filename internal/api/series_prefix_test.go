// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestListSeriesBoundsTheDescriptionPrefix guards that a series description
// prefix longer than 64 characters is refused before it is folded, since
// folding can lengthen it past what the catalog takes.
func TestListSeriesBoundsTheDescriptionPrefix(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ls := func(prefix string) outcome {
		return call(f.as(f.lab1Reader).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1",
			Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION, SeriesDescriptionPrefix: prefix})
	}
	if o := ls(strings.Repeat("a", 64)); o.err != nil {
		t.Errorf("a prefix of 64 characters is refused: %v", o.err)
	}
	o := ls(strings.Repeat("a", 65))
	if o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), "series_description_prefix") {
		t.Errorf("a prefix of 65 characters answers %v, want it refused naming the field", o.err)
	}
}
