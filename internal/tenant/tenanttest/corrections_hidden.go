// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testHiddenReads guards the reads of the rows a delete hides until its
// purge (tenant.HiddenReads): before the delete nothing is hidden; once it
// is published the study it took is listed under its patient, labels asked
// in another case, with the stable id and labels it had in the catalog, and
// its series with theirs and whether each was archived as received, while
// the patient's other study is not; a patient or study no delete hides
// answers an empty list, never an error; and the purge leaves nothing.
func testHiddenReads(e *cenv) {
	e.setupTwo()
	study, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-2")
	e.ok("CatalogStudy", err)
	series, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: "pat-01", StudyLabel: "stu-2"}, master.Page{Limit: 10})
	e.ok("ListSeries", err)
	if len(series.Items) != 1 {
		e.Fatalf("stu-2 holds %d series, want 1", len(series.Items))
	}
	empty := func(when string) {
		e.Helper()
		st, err := e.p.ListHiddenStudies(e.ctx, "pat-01")
		e.ok("ListHiddenStudies", err)
		se, err := e.p.ListHiddenSeries(e.ctx, "pat-01", "stu-2")
		e.ok("ListHiddenSeries", err)
		if len(st) != 0 || len(se) != 0 {
			e.Fatalf("%s: hidden are %+v and %+v, want none", when, st, se)
		}
	}
	empty("before the delete")
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 500)
	empty("a delete prepared, not published")
	e.commit(c.ID, 600, nil)
	st, err := e.p.ListHiddenStudies(e.ctx, "PAT-01")
	e.ok("ListHiddenStudies", err)
	if len(st) != 1 || st[0].ID != study.ID || st[0].ID == "" || st[0].PatientID != study.PatientID || st[0].PatientLabel != "pat-01" ||
		st[0].Label != "stu-2" || st[0].StudyUID != study.StudyUID || st[0].AsReceived != study.AsReceived {
		e.Fatalf("the hidden studies are %+v, want stu-2 as the catalog held it: %+v", st, study)
	}
	se, err := e.p.ListHiddenSeries(e.ctx, "pat-01", "STU-2")
	e.ok("ListHiddenSeries", err)
	want := series.Items[0]
	if len(se) != 1 || se[0].ID != want.ID || se[0].StudyID != study.ID || se[0].PatientID != study.PatientID || se[0].Label != want.Label ||
		se[0].StudyLabel != "stu-2" || se[0].SeriesUID != want.SeriesUID || se[0].AsReceived != want.AsReceived {
		e.Fatalf("the hidden series are %+v, want %+v", se, want)
	}
	if se, err := e.p.ListHiddenSeries(e.ctx, "pat-01", "stu-1"); err != nil || len(se) != 0 {
		e.Fatalf("the live study's hidden series are %+v, %v; want none", se, err)
	}
	if st, err := e.p.ListHiddenStudies(e.ctx, "pat-99"); err != nil || len(st) != 0 {
		e.Fatalf("an unknown patient's hidden studies are %+v, %v; want none", st, err)
	}
	if se, err := e.p.ListHiddenSeries(e.ctx, "pat-99", "stu-9"); err != nil || len(se) != 0 {
		e.Fatalf("an unknown study's hidden series are %+v, %v; want none", se, err)
	}
	_, err = e.p.ListHiddenStudies(e.ctx, "")
	e.wantKind("a hidden read without a patient label", err, fault.Invalid)
	e.purgeNow(c.ID, 700)
	empty("after the purge")
}
