// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testGetStudyIngest guards GetStudyIngest: reader on the tenant, a
// masked key included (it answers labels and counts only, never a UID); the
// arrival the files made, done, with its counts and the series it archived
// into equal to the catalog's; a later arrival of the study listed second
// and not ended, so the study is not settled; labels that are not valid or
// not there refused; and the entry's object, "<patient>/<study>".
func testGetStudyIngest(t *testing.T) {
	d := newCatalogData(t)
	s := d.studies[0]
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	get := func(patient, study string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receptions.GetStudyIngest, &v1.GetStudyIngestRequest{Tenant: "lab1", PatientLabel: patient, StudyLabel: study})
		}
	}
	d.refusals(t, "GetStudyIngest", func(c clients, tenant string) outcome {
		return call(c.receptions.GetStudyIngest, &v1.GetStudyIngestRequest{Tenant: tenant, PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetLabel()})
	})
	var wantSeries []string
	var instances int64
	for _, sc := range d.seriesList {
		if sc.GetPatientLabel() == s.GetPatientLabel() && sc.GetStudyLabel() == s.GetLabel() {
			wantSeries = append(wantSeries, sc.GetLabel())
			instances += sc.GetInstanceCount()
		}
	}
	first := func(t *testing.T, o outcome) {
		res := o.res.(*v1.GetStudyIngestResponse)
		if len(res.GetArrivals()) != 1 || !res.GetSettled() || res.GetArrivalsTruncated() {
			t.Fatalf("got %v, want one arrival and settled", res)
		}
		a := res.GetArrivals()[0]
		var got []string
		for _, sc := range a.GetSummary().GetSeries() {
			got = append(got, sc.GetLabel())
		}
		if a.GetArrival() != 1 || !a.GetFirstArrival() || a.GetStep() != v1.ReceptionStep_RECEPTION_STEP_DONE ||
			a.GetCounts().GetFilesArchived() != instances || strings.Join(got, ",") != strings.Join(wantSeries, ",") || a.GetEndTime() == nil ||
			a.GetReceiver() != "scanner1" {
			t.Errorf("the arrival = %v, want arrival 1 done with %d archived into series %v", a, instances, wantSeries)
		}
		for _, sc := range a.GetSummary().GetSeries() {
			if sc.GetInstancesArchivedNow() < 1 || sc.GetInstancesArchivedNow() != sc.GetInstancesInSeriesNow() || sc.GetBytes() < 1 {
				t.Errorf("a series of the arrival = %v, want its instances all this arrival's and its bytes counted", sc)
			}
		}
		if strings.Contains(res.String(), "2.25.") || strings.Contains(res.String(), s.GetStudyInstanceUid()) {
			t.Errorf("the answer holds a UID: %v", res)
		}
	}
	// The files are archived once the helper returns, but the reception may
	// still be between verified and done on a loaded machine: wait for the
	// study to settle before the answers are checked.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		o := get(s.GetPatientLabel(), s.GetLabel())(d.f.as(d.f.lab1Reader))
		if r, ok := o.res.(*v1.GetStudyIngestResponse); ok && r.GetSettled() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the study did not settle in a minute: %v", o.res)
		}
	}
	audit := &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: studyKey(s)}
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), s.GetLabel()), audit: audit, check: first},
		{name: "a masked key", as: masked, call: get(s.GetPatientLabel(), s.GetLabel()), check: first},
		{name: "a patient that is not there", as: d.f.lab1Reader, call: get("nothere", s.GetLabel()), code: connect.CodeNotFound, msg: "no study"},
		{name: "a study that is not there", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), "nothere"), code: connect.CodeNotFound, msg: "no study"},
		{name: "a patient that is not a label", as: d.f.lab1Reader, call: get("Smith^John", s.GetLabel()), code: connect.CodeInvalidArgument, msg: "patient_label"},
		{name: "a study that is not a label", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), "../x"), code: connect.CodeInvalidArgument, msg: "study_label"},
		{name: "no study", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), ""), code: connect.CodeInvalidArgument, msg: "study_label"},
	})

	// A later arrival of the study, still receiving.
	late, _, err := d.f.pipelineOf("lab1").OpenReception(ctx, "scanner1", s.GetStudyInstanceUid(), d.f.newID(), d.f.now())
	if err != nil {
		t.Fatal(err)
	}
	d.f.run(t, []tcase{
		{name: "a later arrival", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), s.GetLabel()),
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.GetStudyIngestResponse)
				a := res.GetArrivals()
				if len(a) != 2 || res.GetSettled() || a[0].GetArrival() != 1 || a[1].GetReception() != late.ID || a[1].GetArrival() != 2 ||
					a[1].GetFirstArrival() || a[1].GetStep() != v1.ReceptionStep_RECEPTION_STEP_RECEIVING || a[1].GetEndTime() != nil {
					t.Errorf("got %v, want the finished arrival then arrival %s receiving, not settled", res, late.ID)
				}
			}},
	})
}
