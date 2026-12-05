// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// changedStudies lists the studies changed at or after the time, as
// "patient/study" in the order answered, read with pages of one row so the
// cursor is part of what is checked.
func (e *penv) changedStudies(since int) []string {
	e.Helper()
	list, total := catalogPages(e, 1, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
		return e.p.ListStudies(e.ctx, tenant.StudyFilter{ChangedSince: at(since)}, p)
	})
	if total != nil {
		e.Errorf("a list of the studies changed since a time answers the count %d, which no running total holds", *total)
	}
	return studyPaths(list)
}

// testCatalogChangedSince guards the list of the studies changed since a
// time: a study archived at one time that gains a series at a later time is
// listed by a time between the two while the list by first-archive time
// (Range) does not hold it; a file sent again that adds nothing leaves the
// study where it was; the list is most recently changed first and pages by
// its own cursor; and a filter combined with it is refused.
func testCatalogChangedSince(e *penv) {
	e.catalogTenant()
	e.createReceiver("recv-c", "store", 11114)
	r := e.openReception("recv-c", 77, at(5000))
	first, second := file(r, 77, 50000), file(r, 77, 50001)
	second.SeriesUID = uidOf(2, 78)
	_, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{first, second}, at(5001), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, reception.Identified, "store")
	pathOne := label.Path{Patient: "pat-01", Study: "stu-" + r.ID, Series: "ser-one"}
	pathTwo := pathOne
	pathTwo.Series = "ser-two"
	values := tenant.SeriesValuesOf("", "MR", "", "")
	e.commitValues(r, pathOne, 5010, values, []tenant.ReceivedFile{first})

	study := "pat-01/stu-" + r.ID
	if got := e.changedStudies(5000); !reflect.DeepEqual(got, []string{study}) {
		e.Errorf("changed since 5000s, after the first series: %v, want only %s", got, study)
	}
	if got := e.changedStudies(5050); len(got) != 0 {
		e.Errorf("changed since 5050s, before the second series: %v, want none", got)
	}

	// A second series arrives later: the study changed after 5050s though it
	// was first archived before it.
	e.commitValues(r, pathTwo, 5100, values, []tenant.ReceivedFile{second})
	if got := e.changedStudies(5050); !reflect.DeepEqual(got, []string{study}) {
		e.Errorf("changed since 5050s, after the second series: %v, want only %s", got, study)
	}
	byArchive, _ := catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
		return e.p.ListStudies(e.ctx, tenant.StudyFilter{Range: tenant.TimeRange{Start: at(5050)}}, p)
	})
	if len(byArchive) != 0 {
		e.Errorf("studies first archived since 5050s: %v, want none: only the changed-since list finds a later series", studyPaths(byArchive))
	}
	got, err2 := e.p.CatalogStudy(e.ctx, "pat-01", "stu-"+r.ID)
	e.ok("CatalogStudy", err2)
	if !got.Updated.Equal(at(5100)) {
		e.Errorf("the study's update time is %v after its second series, want %v", got.Updated, at(5100))
	}

	// The same file sent again adds nothing and moves nothing.
	e.commitValues(r, pathTwo, 5200, values, []tenant.ReceivedFile{second})
	if got := e.changedStudies(5150); len(got) != 0 {
		e.Errorf("changed since 5150s, after a file sent again: %v, want none", got)
	}

	// Most recently changed first, across pages of one row.
	r2 := e.openReception("recv-c", 78, at(5290))
	third := file(r2, 79, 50002)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{third}, at(5291), nil)
	e.ok("AddReceivedFiles", err)
	r2 = e.stepTo(r2, reception.Identified, "store")
	e.commitValues(r2, label.Path{Patient: "pat-01", Study: "stu-" + r2.ID, Series: "ser-three"}, 5300, values,
		[]tenant.ReceivedFile{third})
	want := []string{"pat-01/stu-" + r2.ID, study}
	if got := e.changedStudies(5000); !reflect.DeepEqual(got, want) {
		e.Errorf("changed since 5000s: %v, want %v (most recently changed first)", got, want)
	}

	// It is listed on its own.
	for name, f := range map[string]tenant.StudyFilter{
		"a receiver":  {ChangedSince: at(5000), Receiver: "recv-c"},
		"a modality":  {ChangedSince: at(5000), Modality: "MR"},
		"a patient":   {ChangedSince: at(5000), PatientLabel: "pat-01"},
		"a range":     {ChangedSince: at(5000), Range: tenant.TimeRange{Start: at(1)}},
		"label order": {ChangedSince: at(5000), Order: tenant.OrderLabel},
	} {
		_, err := e.p.ListStudies(e.ctx, f, master.Page{Limit: 10})
		if fault.KindOf(err) != fault.Invalid {
			e.Errorf("changed since with %s: %v, want Invalid", name, err)
		}
	}
}
