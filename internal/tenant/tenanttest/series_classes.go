// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	stdmaps "maps"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSeriesSOPClasses guards SeriesSOPClasses: each instance of a series
// whose search row holds a SOP Class UID is listed with it, by SOP Instance
// UID; an instance whose row holds none, the instances of another series and
// a series not there are not.
func testSeriesSOPClasses(e *cenv) {
	e.setInstanceRows()
	a, _ := e.setupTwo()
	sc, ok := any(e.p).(tenant.SeriesClasses)
	if !ok {
		e.Fatalf("the store %T keeps no SOP classes of a series' instances", e.p)
	}
	path := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + a.files[0].SeriesUID}
	got, err := sc.SeriesSOPClasses(e.ctx, path)
	e.ok("SeriesSOPClasses", err)
	want := map[string]string{a.files[0].SOPInstanceUID: mrImage, a.files[1].SOPInstanceUID: mrImage}
	if !stdmaps.Equal(got, want) {
		e.Errorf("SeriesSOPClasses = %v, want %v (the third instance's row holds no class)", got, want)
	}
	got, err = sc.SeriesSOPClasses(e.ctx, label.Path{Patient: "pat-01", Study: "stu-1", Series: "nosuch"})
	e.ok("SeriesSOPClasses of a series not there", err)
	if len(got) != 0 {
		e.Errorf("SeriesSOPClasses of a series not there = %v, want none", got)
	}
}
