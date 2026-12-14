// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSearchPatientFloor guards the patients a count and a facet are
// counted by (tenant.SearchQuery.PatientFloor): a count's patients at each
// level, up to the floor and no further; each facet value's patients, of a
// field held in the series' row, of one with values of its own (Image
// Type), and of the rows with no value; and none counted when no floor is
// asked, the answer otherwise the same.
func testSearchPatientFloor(e *penv) {
	e.searchTenant(e.deidProfile())
	count := func(level query.Level, cond string, floor int64) tenant.SearchResult {
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: level, Condition: e.searchCondition(cond), Count: true, CountRows: 1000,
			PatientFloor: floor, Page: master.Page{Limit: 1}, Now: T0})
		e.ok("a count of "+cond, err)
		return r
	}
	for _, c := range []struct {
		level    query.Level
		cond     string
		floor    int64
		total    int64
		patients int64
	}{
		{query.LevelSeries, `Modality == "MR"`, 5, 7, 3},
		{query.LevelSeries, `Modality == "MR"`, 2, 7, 2},
		{query.LevelSeries, `Modality == "PT"`, 5, 1, 1},
		{query.LevelSeries, `Modality == "MR"`, 0, 7, 0},
		{query.LevelStudy, `has series (Modality == "MR")`, 5, 5, 3},
		{query.LevelPatient, `has study (has series (Modality == "CT"))`, 5, 2, 2},
		{query.LevelInstance, `has series (Modality == "MR")`, 5, 7, 3},
	} {
		r := count(c.level, c.cond, c.floor)
		if r.Total != c.total || r.PatientCount != c.patients {
			e.Errorf("%s at %s with a floor of %d counts %d rows of %d patients, want %d of %d", c.cond, c.level, c.floor, r.Total, r.PatientCount, c.total, c.patients)
		}
	}
	facet := func(field string, floor int64) []tenant.FacetCount {
		f, err := query.ParseField(field)
		e.ok("ParseField", err)
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Facet: &f, CountRows: 1000, PatientFloor: floor, Page: master.Page{Limit: 1}, Now: T0})
		e.ok("a facet of "+field, err)
		return r.Facet
	}
	fp := func(v string, n, p int64) tenant.FacetCount {
		return tenant.FacetCount{Value: v, Count: n, Patients: p}
	}
	for _, c := range []struct {
		field string
		want  []tenant.FacetCount
	}{
		{"Modality", []tenant.FacetCount{fp("MR", 7, 3), fp("CT", 2, 2), fp("PT", 1, 1)}},
		{"Manufacturer", []tenant.FacetCount{fp(tenant.NoValue, 4, 2), fp("GE", 4, 3), fp("SIEMENS", 2, 2)}},
		{"ImageType", []tenant.FacetCount{fp(tenant.NoValue, 5, 2), fp("PRIMARY", 4, 2), fp("ORIGINAL", 3, 1), fp("AXIAL", 2, 1),
			fp("DERIVED", 2, 2), fp("LOCALIZER", 1, 1), fp("SECONDARY", 1, 1)}},
	} {
		if got := facet(c.field, 5); !slices.Equal(got, c.want) {
			e.Errorf("the facet of %s by patients is %v, want %v", c.field, got, c.want)
		}
		plain := facet(c.field, 0)
		for i := range plain {
			if plain[i].Patients != 0 || plain[i].Value != c.want[i].Value || plain[i].Count != c.want[i].Count {
				e.Errorf("the facet of %s without a floor is %v, want the same values and counts with no patients", c.field, plain)
				break
			}
		}
	}
}
