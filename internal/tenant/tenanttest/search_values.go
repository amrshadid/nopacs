// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSearchTextWithNUL guards the archive of a series whose header holds a NUL
// inside a text value, which a Postgres text column refuses: the row is made
// without it, the archive commits, and a search finds the series by the value
// without the NUL.
func testSearchTextWithNUL(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	js := []byte(`{"0008103E":{"vr":"LO","Value":["T1\u0000 axial"]},"00080060":{"vr":"CS","Value":["MR"]},"00080008":{"vr":"CS","Value":["OR\u0000IGINAL","PRIMARY"]}}`)
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-a", study: "stu-1", studyUID: 1, at: 10, date: "20240115",
		seriesList: []seriesSpec{{label: "ser-n", modality: "MR", description: "T1 axial", instances: 1, row: search.ExtractJSON(js, instanceOf(1, 0, 0))}}})
	for _, cond := range []string{`SeriesDescription == "T1 axial"`, `ImageType == "ORIGINAL"`} {
		_, paths := e.searchAll(tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(cond), Now: T0}, 10)
		if len(paths) != 1 {
			e.Errorf("%s finds %v, want the one series, whose NULs were left out", cond, paths)
		}
	}
}
