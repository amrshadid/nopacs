// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogWithoutDefacing guards the list that finds the CT and MR series
// nothing says were judged for removing the face: it answers those alone,
// newest first, whatever a record says keeps a series out of it (left alone
// as well as defaced), a series of another modality never in it; beside the
// other filters of the newest order; page after page, with a cursor no other
// list takes; and without the series archived as received for a caller they
// are left out for. A filter no index serves is refused.
func testCatalogWithoutDefacing(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	e.createReceiver("recv-b", "store", 11113)
	v, _ := e.create(newVersion("research", "one"), 1)
	defaced := &tenant.SeriesDefacing{Defaced: true, Method: "test", VoxelsChanged: 5}
	alone := &tenant.SeriesDefacing{Reason: "not_a_head", Method: "test"}
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-1", study: "stu-1", studyUID: 1, at: 10, profile: v.Ref(), seriesList: []seriesSpec{
		{label: "mr-none", modality: "MR", instances: 1}, {label: "ct-none", modality: "CT", instances: 1},
		{label: "mr-defaced", modality: "MR", instances: 1, judged: defaced}, {label: "ct-alone", modality: "CT", instances: 1, judged: alone},
		{label: "pt-none", modality: "PT", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-b", patient: "pat-2", study: "stu-1", studyUID: 2, at: 30, seriesList: []seriesSpec{
		{label: "mr-late", modality: "MR", instances: 1}, {label: "us-none", modality: "US", instances: 1}}})

	list := func(f tenant.SeriesFilter, limit int) (labels []string) {
		e.Helper()
		page := master.Page{Limit: limit}
		for range 10 {
			got, err := e.p.ListSeries(e.ctx, f, page)
			e.ok("ListSeries", err)
			if got.Total != nil {
				e.Errorf("a total of %d is answered with the filter %+v", *got.Total, f)
			}
			if len(got.Items) > limit {
				e.Errorf("a page of %d holds %d series", limit, len(got.Items))
			}
			for _, s := range got.Items {
				labels = append(labels, s.Label)
			}
			if got.Next == "" {
				return labels
			}
			page.Cursor = got.Next
		}
		e.Fatalf("the list of %+v does not end", f)
		return nil
	}
	for _, c := range []struct {
		f    tenant.SeriesFilter
		want []string
	}{
		{tenant.SeriesFilter{}, []string{"mr-late", "ct-none", "mr-none"}},
		{tenant.SeriesFilter{Modality: "CT"}, []string{"ct-none"}},
		{tenant.SeriesFilter{Receiver: "recv-b"}, []string{"mr-late"}},
		{tenant.SeriesFilter{PatientLabel: "pat-1", StudyLabel: "stu-1"}, []string{"ct-none", "mr-none"}},
		{tenant.SeriesFilter{Range: tenant.TimeRange{End: at(25)}}, []string{"ct-none", "mr-none"}},
		{tenant.SeriesFilter{Originals: tenant.OriginalsOmitted}, []string{"ct-none", "mr-none"}},
	} {
		c.f.WithoutDefacing = true
		for _, limit := range []int{1, 2, 100} {
			if got := list(c.f, limit); !slices.Equal(got, c.want) {
				e.Errorf("pages of %d with %+v answer %v, want %v", limit, c.f, got, c.want)
			}
		}
	}

	first, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{WithoutDefacing: true}, master.Page{Limit: 1})
	e.ok("ListSeries", err)
	_, err = e.p.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: 1, Cursor: first.Next})
	e.wantKind("the cursor of the filtered list in the whole one", err, fault.Invalid)
	for _, f := range []tenant.SeriesFilter{
		{Modality: "PT"}, {Order: tenant.OrderLabel}, {Order: tenant.OrderSeriesDescription},
	} {
		f.WithoutDefacing = true
		_, err := e.p.ListSeries(e.ctx, f, master.Page{Limit: 1})
		e.wantKind("a list without a defacing record that no index serves", err, fault.Invalid)
	}
}
