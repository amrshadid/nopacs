package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testGetSessionIngest guards GetSessionIngest: reader on the tenant, a
// masked key included (it answers labels and counts only, never a UID); the
// arrival the files made, done, with its counts and the scans it archived
// into equal to the catalog's; a later arrival of the study listed second
// and not ended, so the session is not settled; labels that are not valid or
// not there refused; and the entry's object, "<subject>/<session>".
func testGetSessionIngest(t *testing.T) {
	d := newCatalogData(t)
	s := d.sessions[0]
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	get := func(subject, session string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receptions.GetSessionIngest, &v1.GetSessionIngestRequest{Tenant: "lab1", SubjectLabel: subject, SessionLabel: session})
		}
	}
	d.refusals(t, "GetSessionIngest", func(c clients, tenant string) outcome {
		return call(c.receptions.GetSessionIngest, &v1.GetSessionIngestRequest{Tenant: tenant, SubjectLabel: s.GetSubjectLabel(), SessionLabel: s.GetLabel()})
	})
	var wantScans []string
	var instances int64
	for _, sc := range d.scans {
		if sc.GetSubjectLabel() == s.GetSubjectLabel() && sc.GetSessionLabel() == s.GetLabel() {
			wantScans = append(wantScans, sc.GetLabel())
			instances += sc.GetInstanceCount()
		}
	}
	first := func(t *testing.T, o outcome) {
		res := o.res.(*v1.GetSessionIngestResponse)
		if len(res.GetArrivals()) != 1 || !res.GetSettled() || res.GetArrivalsTruncated() {
			t.Fatalf("got %v, want one arrival and settled", res)
		}
		a := res.GetArrivals()[0]
		var got []string
		for _, sc := range a.GetSummary().GetScans() {
			got = append(got, sc.GetLabel())
		}
		if a.GetArrival() != 1 || !a.GetFirstArrival() || a.GetStep() != v1.ReceptionStep_RECEPTION_STEP_DONE ||
			a.GetCounts().GetFilesArchived() != instances || strings.Join(got, ",") != strings.Join(wantScans, ",") || a.GetEndTime() == nil ||
			a.GetReceiver() != "scanner1" {
			t.Errorf("the arrival = %v, want arrival 1 done with %d archived into scans %v", a, instances, wantScans)
		}
		for _, sc := range a.GetSummary().GetScans() {
			if sc.GetInstancesArchivedNow() < 1 || sc.GetInstancesArchivedNow() != sc.GetInstancesInScanNow() || sc.GetBytes() < 1 {
				t.Errorf("a scan of the arrival = %v, want its instances all this arrival's and its bytes counted", sc)
			}
		}
		if strings.Contains(res.String(), "2.25.") || strings.Contains(res.String(), s.GetStudyInstanceUid()) {
			t.Errorf("the answer holds a UID: %v", res)
		}
	}
	// The files are archived once the helper returns, but the reception may
	// still be between verified and done on a loaded machine: wait for the
	// session to settle before the answers are checked.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		o := get(s.GetSubjectLabel(), s.GetLabel())(d.f.as(d.f.lab1Reader))
		if r, ok := o.res.(*v1.GetSessionIngestResponse); ok && r.GetSettled() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session did not settle in a minute: %v", o.res)
		}
	}
	audit := &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: sessionKey(s)}
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: get(s.GetSubjectLabel(), s.GetLabel()), audit: audit, check: first},
		{name: "a masked key", as: masked, call: get(s.GetSubjectLabel(), s.GetLabel()), check: first},
		{name: "a subject that is not there", as: d.f.lab1Reader, call: get("nothere", s.GetLabel()), code: connect.CodeNotFound, msg: "no session"},
		{name: "a session that is not there", as: d.f.lab1Reader, call: get(s.GetSubjectLabel(), "nothere"), code: connect.CodeNotFound, msg: "no session"},
		{name: "a subject that is not a label", as: d.f.lab1Reader, call: get("Smith^John", s.GetLabel()), code: connect.CodeInvalidArgument, msg: "subject_label"},
		{name: "a session that is not a label", as: d.f.lab1Reader, call: get(s.GetSubjectLabel(), "../x"), code: connect.CodeInvalidArgument, msg: "session_label"},
		{name: "no session", as: d.f.lab1Reader, call: get(s.GetSubjectLabel(), ""), code: connect.CodeInvalidArgument, msg: "session_label"},
	})

	// A later arrival of the study, still receiving.
	late, _, err := d.f.pipelineOf("lab1").OpenReception(ctx, "scanner1", s.GetStudyInstanceUid(), d.f.newID(), d.f.now())
	if err != nil {
		t.Fatal(err)
	}
	d.f.run(t, []tcase{
		{name: "a later arrival", as: d.f.lab1Reader, call: get(s.GetSubjectLabel(), s.GetLabel()),
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.GetSessionIngestResponse)
				a := res.GetArrivals()
				if len(a) != 2 || res.GetSettled() || a[0].GetArrival() != 1 || a[1].GetReception() != late.ID || a[1].GetArrival() != 2 ||
					a[1].GetFirstArrival() || a[1].GetStep() != v1.ReceptionStep_RECEPTION_STEP_RECEIVING || a[1].GetEndTime() != nil {
					t.Errorf("got %v, want the finished arrival then arrival %s receiving, not settled", res, late.ID)
				}
			}},
	})
}
