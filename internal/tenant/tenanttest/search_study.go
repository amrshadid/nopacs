// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// studyKeys are the attributes of the study and the patient a search can
// name, the ones added after series were already archived in the tests below.
var studyKeys = []string{"PatientName", "PatientID", "AccessionNumber", "StudyID", "StudyTime"}

// testSearchBackfillStudyKeys guards the fill of the patient and study
// attributes for series archived before they were held: while they are being
// filled a search that names one is refused, and once a job has read every
// series and ended each is found by every comparison it supports (a person's
// name by any of its component groups, a time as a time), the series without a
// value is in none, and every attribute is ready.
func testSearchBackfillStudyKeys(e *penv, building func(testing.TB, tenant.Pipeline, string)) {
	e.createReceiver("recv-a", "store", 11112)
	full := []map[string]string{
		{"Modality": "MR", "PatientName": "Smith^Ann=山田^花子", "PatientID": "P-001", "AccessionNumber": "ACC-100", "StudyID": "S1", "StudyTime": "093015.25"},
		{"Modality": "CT", "PatientName": "Brown^Bob", "PatientID": "P-002", "AccessionNumber": "ACC-200", "StudyID": "S2", "StudyTime": "1430"},
		{"Modality": "PT"},
	}
	var fx []fixtureSeries
	for i, vals := range full {
		label := []string{"one", "two", "three"}[i]
		old := maps(vals)
		for _, k := range studyKeys {
			delete(old, k)
		}
		fx = append(fx, fixtureSeries{patient: "pat-s", study: "stu-" + label, label: label, vals: vals, ds: dataSetOf(e, vals)})
		e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-s", study: "stu-" + label, studyUID: i + 1, at: 10 + 10*i,
			seriesList: []seriesSpec{{label: label, instances: 1, row: search.Extract(dataSetOf(e, old), instanceOf(i+1, 0, 0))}}})
	}
	for _, k := range studyKeys {
		building(e.T, e.p, k)
	}
	for _, k := range studyKeys {
		_, _, err := e.seriesQuery(k+` present`, query.LevelSeries)
		e.wantKind("a search on "+k+" while it is being filled", err, fault.Precondition)
	}
	j, err := e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-study", Field: studyKeys[0], KeyID: "K1234567890a", Now: at(500)}, e.audit(), nil)
	e.ok("QueueSearchBackfill", err)
	rows := e.backfillRows(fx, 0, 10)
	if len(rows) != len(fx) {
		e.Fatalf("the backfill reads %d series, want %d", len(rows), len(fx))
	}
	_, err = e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(501)})
	e.ok("ApplySearchBackfill", err)
	ended, err := e.p.EndSearchBackfill(e.ctx, j.ID, at(600))
	e.ok("EndSearchBackfill", err)
	if ended.State != tenant.JobDone || ended.Counts.SeriesDone != int64(len(fx)) {
		e.Fatalf("the ended job is %+v, want done with %d series written", ended, len(fx))
	}
	states, err := e.p.SearchAttributes(e.ctx)
	e.ok("SearchAttributes", err)
	for _, s := range states {
		if !s.Ready {
			e.Errorf("attribute %s is not ready after the backfill ended", s.Field)
		}
	}
	for _, c := range []struct {
		cond string
		want []string
	}{
		{`PatientID == "P-001"`, []string{"pat-s/stu-one/one"}},
		{`PatientID prefix "P-"`, []string{"pat-s/stu-one/one", "pat-s/stu-two/two"}},
		{`PatientName == "山田^花子"`, []string{"pat-s/stu-one/one"}},
		{`PatientName = "brown^bob"`, []string{"pat-s/stu-two/two"}},
		{`AccessionNumber in ("ACC-100", "ACC-200")`, []string{"pat-s/stu-one/one", "pat-s/stu-two/two"}},
		{`StudyID = "s2"`, []string{"pat-s/stu-two/two"}},
		{`StudyTime between 09:00:00 and 10:00:00`, []string{"pat-s/stu-one/one"}},
		{`StudyTime == 14:30:00`, []string{"pat-s/stu-two/two"}},
		{`PatientID absent`, []string{"pat-s/stu-three/three"}},
	} {
		_, got, err := e.seriesQuery(c.cond, query.LevelSeries)
		e.ok("Search "+c.cond, err)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			e.Errorf("%s answers %v after the backfill, want %v", c.cond, got, c.want)
		}
	}
}
