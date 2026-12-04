// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCreatedIsEarliestHeld guards that a patient's, a study's and a
// series' created time is the earliest held time of the instances beneath
// them, whatever the order their commits land in: each commit takes its
// held time from the caller's clock before its transaction, so a commit
// held later may land first. A series held at 200 committed first, then a
// series held at 100, then an instance of the first series held at 50: the
// created times follow down each time, the study's modalities with the
// study (a list by modality bounded by a time range finds it), and never
// move up; a rebuild of the catalog from the storage derives the same
// times from the rows beneath, which the catalog in use must equal.
func testCreatedIsEarliestHeld(e *penv) {
	e.createReceiver("a", "store", 11112)
	late := uidOf(2, 5)
	r, f := e.identifiedWith("a", 1, func(r tenant.Reception) []tenant.ReceivedFile {
		return []tenant.ReceivedFile{file(r, 1, 1), variant(file(r, 1, 2), 2, late), variant(file(r, 1, 3), 3, late)}
	})
	e.claim(r, claimOf(f[0]), claimOf(f[1]), claimOf(f[2]))
	commitAt := func(seriesUID string, held time.Time, files ...tenant.ReceivedFile) {
		e.Helper()
		p := labelPath("pat-01", "stu-"+r.StudyUID, "ser-"+seriesUID)
		c := tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesUID, PatientLabel: p.Patient,
			StudyLabel: p.Study, SeriesLabel: p.Series, Storage: "store", At: held,
			Values: tenant.SeriesValues{Modality: "MR"}}
		for _, x := range files {
			key, err := layout.InstanceKey(p, x.SOPInstanceUID)
			e.ok("InstanceKey", err)
			c.Instances = append(c.Instances, tenant.ConfirmedInstance{SOPInstanceUID: x.SOPInstanceUID, Key: key,
				Length: x.Size, Size: x.Size, ArchivedSHA256: x.SHA256})
		}
		_, err := e.p.CommitSeries(e.ctx, c)
		e.ok("CommitSeries", err)
	}
	want := func(when string, patient, study, early, later time.Time) {
		e.Helper()
		sub, err := e.p.CatalogPatient(e.ctx, "pat-01")
		e.ok("CatalogPatient", err)
		ses, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-"+r.StudyUID)
		e.ok("CatalogStudy", err)
		a, err := e.p.CatalogSeries(e.ctx, labelPath("pat-01", "stu-"+r.StudyUID, "ser-"+uidOf(2, 1)))
		e.ok("CatalogSeries", err)
		b, err := e.p.CatalogSeries(e.ctx, labelPath("pat-01", "stu-"+r.StudyUID, "ser-"+late))
		e.ok("CatalogSeries", err)
		for _, c := range []struct {
			what      string
			got, want time.Time
		}{{"patient", sub.Created, patient}, {"study", ses.Created, study}, {"series held at 100", a.Created, early},
			{"series held at 200", b.Created, later}} {
			if !c.got.Equal(c.want) {
				e.Errorf("%s: the %s's created time is %v, want %v, the earliest held time beneath it", when, c.what, c.got, c.want)
			}
		}
		page, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{Modality: "MR", Order: tenant.OrderNewest,
			Range: tenant.TimeRange{Start: study, End: study.Add(time.Second)}}, master.Page{Limit: 10})
		e.ok("ListStudies", err)
		if len(page.Items) != 1 || !page.Items[0].Created.Equal(study) {
			e.Errorf("%s: the studies of modality MR created at %v are %+v, want the study", when, study, page.Items)
		}
	}
	commitAt(late, at(200), f[1])
	commitAt(uidOf(2, 1), at(100), f[0])
	want("a series held earlier committed after one held later", at(100), at(100), at(100), at(200))
	commitAt(late, at(50), f[2])
	want("an instance held earliest committed last into the later series", at(50), at(50), at(100), at(50))
}
