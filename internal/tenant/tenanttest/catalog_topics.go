// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogListTopics guards the topics a list of patients, studies or
// series carries: one entry for each row of the page, in the rows' order,
// holding that row's own topics in order of name (none for a row with none,
// and none of its parents' or children'), read for the whole page, and an
// empty page carries none.
func testCatalogListTopics(e *penv) {
	e.catalogTenant()
	for i, c := range []struct {
		path  label.Path
		names []string
	}{
		{label.Path{Patient: "pat-a"}, []string{"zeta", "alpha"}},
		{label.Path{Patient: "pat-a", Study: "stu-1"}, []string{"cohort"}},
		{label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-t1"}, []string{"motion", "check"}},
	} {
		_, err := e.changeTopics(c.path, c.names, nil, 100+i)
		e.ok("ChangeTopics", err)
	}
	patients, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 10})
	e.ok("ListPatients", err)
	if len(patients.Topics) != len(patients.Items) {
		e.Fatalf("ListPatients answered %d rows with %d entries of topics", len(patients.Items), len(patients.Topics))
	}
	for i, p := range patients.Items {
		var want []string
		if p.Label == "pat-a" {
			want = []string{"alpha", "zeta"}
		}
		if !slices.Equal(patients.Topics[i], want) {
			e.Errorf("ListPatients: %s has topics %v, want %v", p.Label, patients.Topics[i], want)
		}
	}
	studies, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-a", Order: tenant.OrderLabel}, master.Page{Limit: 10})
	e.ok("ListStudies", err)
	if len(studies.Topics) != len(studies.Items) || len(studies.Items) != 2 {
		e.Fatalf("ListStudies answered %d rows with %d entries of topics, want 2 and 2", len(studies.Items), len(studies.Topics))
	}
	for i, s := range studies.Items {
		var want []string
		if s.Label == "stu-1" {
			want = []string{"cohort"}
		}
		if !slices.Equal(studies.Topics[i], want) {
			e.Errorf("ListStudies: %s has topics %v, want %v", s.Label, studies.Topics[i], want)
		}
	}
	series, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: "pat-a", StudyLabel: "stu-1", Order: tenant.OrderLabel}, master.Page{Limit: 10})
	e.ok("ListSeries", err)
	if len(series.Topics) != len(series.Items) || len(series.Items) != 2 {
		e.Fatalf("ListSeries answered %d rows with %d entries of topics, want 2 and 2", len(series.Items), len(series.Topics))
	}
	for i, s := range series.Items {
		var want []string
		if s.Label == "ser-t1" {
			want = []string{"check", "motion"}
		}
		if !slices.Equal(series.Topics[i], want) {
			e.Errorf("ListSeries: %s has topics %v, want %v", s.Label, series.Topics[i], want)
		}
	}
	none, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "nothing"}, master.Page{Limit: 10})
	e.ok("ListPatients of no match", err)
	if len(none.Items) != 0 || len(none.Topics) != 0 {
		e.Errorf("a page of no row has %d rows and %d entries of topics", len(none.Items), len(none.Topics))
	}
}
