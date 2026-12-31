// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedPatientID and preparedStudyID are ids of the server's form that no
// record has.
const (
	preparedPatientID = "pat_aaaaaaaaaaaaaaaa"
	preparedStudyID   = "stu_aaaaaaaaaaaaaaaa"
)

// givenUID is the Study Instance UID the tests give a prepared study.
const givenUID = "1.2.826.0.1.3680043.8.498.4141414141"

// How the one answer of a masked key starts for every refused create, change
// and removal that depends on what the tenant holds.
const (
	maskedCreate  = "a record cannot be prepared with these labels: they are in use or held, or"
	maskedChange  = "the prepared record cannot be changed so: the label is in use or held, the record no longer waits,"
	maskedRemoval = "the prepared patient cannot be removed: it no longer waits, a study waits under it, or"
)

// preparedFixture is lab1 with a receiver, scanner1, that accepts given
// labels, a writer, and two masked writers.
type preparedFixture struct {
	*placeFixture
	writer, masked, otherMasked caller
}

// newPreparedFixture returns the fixture.
func newPreparedFixture(t *testing.T) *preparedFixture {
	t.Helper()
	f := &preparedFixture{placeFixture: newPlaceFixture(t)}
	f.receiving(t)
	f.accepting(t, true)
	f.writer, _ = f.key(f.onTenant("lab1", master.RoleWriter))
	f.masked, _ = f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	f.otherMasked, _ = f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	return f
}

// accepting turns accept_given_labels of scanner1 on or off.
func (f *preparedFixture) accepting(t *testing.T, on bool) {
	t.Helper()
	mustCall[*v1.UpdateReceiverResponse](t, "accept given labels", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "scanner1", AcceptGivenLabels: on}, UpdateMask: mask("accept_given_labels")}))
}

// preparePatient and prepareStudy are calls on lab1; mod changes the study's
// request.
func preparePatient(label string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.prepared.CreatePreparedPatient, &v1.CreatePreparedPatientRequest{Tenant: "lab1", Label: label})
	}
}

func prepareStudy(patient, study string, mod ...func(*v1.CreatePreparedStudyRequest)) func(clients) outcome {
	return func(c clients) outcome {
		r := &v1.CreatePreparedStudyRequest{Tenant: "lab1", PatientLabel: patient, StudyLabel: study}
		for _, m := range mod {
			m(r)
		}
		return call(c.prepared.CreatePreparedStudy, r)
	}
}

// withUID and until are changes of prepareStudy's request.
func withUID(uid string) func(*v1.CreatePreparedStudyRequest) {
	return func(r *v1.CreatePreparedStudyRequest) { r.StudyInstanceUid = uid }
}

func until(at time.Time) func(*v1.CreatePreparedStudyRequest) {
	return func(r *v1.CreatePreparedStudyRequest) { r.ExpireTime = timestamppb.New(at) }
}

// study prepares a study as the caller and returns the answer.
func (f *preparedFixture) study(t *testing.T, as caller, patient, study string, mod ...func(*v1.CreatePreparedStudyRequest)) *v1.CreatePreparedStudyResponse {
	t.Helper()
	return mustCall[*v1.CreatePreparedStudyResponse](t, "prepare "+patient+"/"+study, prepareStudy(patient, study, mod...)(f.as(as)))
}

// patient prepares a patient as the caller and returns it.
func (f *preparedFixture) patient(t *testing.T, as caller, label string) *v1.PreparedPatient {
	t.Helper()
	return mustCall[*v1.CreatePreparedPatientResponse](t, "prepare "+label, preparePatient(label)(f.as(as))).GetPatient()
}

// changed is the entry of a change kept in lab1's log with the object.
func changed(object string, details map[string]string) *wantAudit {
	return &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: object, details: details}
}

// eventsOf returns lab1's events of prepared records, as "type id labels".
func (f *preparedFixture) eventsOf(t *testing.T) []string {
	t.Helper()
	page, err := f.lab1Feed(t).ReadEvents(ctx, "", []tenant.EventType{tenant.EventStudyPrepared, tenant.EventPreparedChanged, tenant.EventStudyFilled,
		tenant.EventPreparedExpired, tenant.EventPreparedRemoved}, tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range page.Events {
		p := e.Payload.(*tenant.PreparedRecordChanged)
		out = append(out, fmt.Sprintf("%s %s %s/%s", e.Type, p.StudyID, p.PatientLabel, p.StudyLabel))
	}
	return out
}

// testCreatePreparedPatient guards CreatePreparedPatient: writer; a patient
// made waiting with the setting's expiry; a label taken, and one that is not
// valid, refused; the entry names the record.
func testCreatePreparedPatient(t *testing.T) {
	f := newPreparedFixture(t)
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: preparePatient("pat-01"), code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: preparePatient("pat-01"), code: connect.CodePermissionDenied},
		{name: "a label that is not one", as: f.writer, call: preparePatient("a/b"), code: connect.CodeInvalidArgument, msg: "label"},
		{name: "made", as: f.writer, call: preparePatient("pat-01"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone},
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.CreatePreparedPatientResponse).GetPatient()
				if p.GetState() != v1.PreparedState_PREPARED_STATE_WAITING || p.GetLabel() != "pat-01" || p.GetEtag() == "" ||
					p.GetSource() != v1.PreparedSource_PREPARED_SOURCE_API || p.GetExpireTime().AsTime().Sub(p.GetCreateTime().AsTime()) != 180*24*time.Hour {
					t.Errorf("made as %v", p)
				}
			}},
		{name: "taken", as: f.writer, call: preparePatient("pat-01"), code: connect.CodeAlreadyExists, msg: "prepared patient"},
	})
}

// testCreatePreparedStudy guards CreatePreparedStudy: writer; a study made
// with its patient, and the UID its files are to carry answered when the
// server made it; a UID given never answered, nor repeated by a refusal; an
// expiry outside its bounds, and a tenant no receiver of which accepts given
// labels, refused.
func testCreatePreparedStudy(t *testing.T) {
	f := newPreparedFixture(t)
	now := f.now()
	quiet := func(t *testing.T, o outcome) {
		if strings.Contains(o.message(), "141414") {
			t.Errorf("a refusal repeated the UID: %q", o.message())
		}
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: prepareStudy("pat-01", "stu-01"), code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: prepareStudy("pat-01", "stu-01"), code: connect.CodePermissionDenied},
		{name: "no patient", as: f.writer, call: prepareStudy("", "stu-01"), code: connect.CodeInvalidArgument, msg: "patient_label"},
		{name: "a study label that is not one", as: f.writer, call: prepareStudy("pat-01", "a/b"), code: connect.CodeInvalidArgument, msg: "study_label"},
		{name: "a UID that is not one", as: f.writer, call: prepareStudy("pat-01", "stu-01", withUID(givenUID+"x")), code: connect.CodeInvalidArgument,
			msg: "study_instance_uid", check: quiet},
		{name: "ends too soon", as: f.writer, call: prepareStudy("pat-01", "stu-01", until(now.Add(23*time.Hour))), code: connect.CodeInvalidArgument, msg: "expire_time"},
		{name: "ends too late", as: f.writer, call: prepareStudy("pat-01", "stu-01", until(now.Add(3651*24*time.Hour))), code: connect.CodeInvalidArgument, msg: "expire_time"},
		{name: "made", as: f.writer, call: prepareStudy("pat-01", "stu-01", until(now.Add(24*time.Hour))), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.CreatePreparedStudyResponse)
				if s := r.GetStudy(); s.GetState() != v1.PreparedState_PREPARED_STATE_WAITING || s.GetPatientLabel() != "pat-01" || s.GetStudyLabel() != "stu-01" ||
					s.GetPatientId() == "" || s.GetUidGiven() || !s.GetExpireTime().AsTime().Equal(now.Add(24*time.Hour).Truncate(time.Microsecond)) {
					t.Errorf("made as %v", s)
				}
				if !strings.HasPrefix(r.GetStudyInstanceUid(), "2.25.") {
					t.Errorf("answered the Study Instance UID %q, want one made under 2.25", r.GetStudyInstanceUid())
				}
			}},
		{name: "made with a UID", as: f.writer, call: prepareStudy("pat-01", "", withUID(givenUID)), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.CreatePreparedStudyResponse)
			if r.GetStudyInstanceUid() != "" || !r.GetStudy().GetUidGiven() || r.GetStudy().GetStudyLabel() != "" {
				t.Errorf("made as %v with the UID %q answered, want none", r.GetStudy(), r.GetStudyInstanceUid())
			}
		}},
		{name: "the UID taken", as: f.writer, call: prepareStudy("pat-02", "stu-01", withUID(givenUID)), code: connect.CodeAlreadyExists, msg: "this Study Instance UID", check: quiet},
	})
	f.accepting(t, false)
	f.run(t, []tcase{
		{name: "no receiver accepts", as: f.writer, call: prepareStudy("pat-03", "stu-01"), code: connect.CodeFailedPrecondition, msg: "accept_given_labels"},
	})
}

// TestPreparedStudyRequestSentAgain guards a create's idempotency key: the
// request sent again answers the record the first made, with the same minted
// UID, and makes no second; another request under the key is refused.
func TestPreparedStudyRequestSentAgain(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	keyed := func(r *v1.CreatePreparedStudyRequest) { r.IdempotencyKey = "visit-7" }
	first := f.study(t, f.writer, "pat-01", "stu-01", keyed)
	again := f.study(t, f.writer, "pat-01", "stu-01", keyed)
	if again.GetStudy().GetId() != first.GetStudy().GetId() || again.GetStudyInstanceUid() != first.GetStudyInstanceUid() || first.GetStudyInstanceUid() == "" {
		t.Errorf("sent again it answered %v, the first %v", again, first)
	}
	if o := prepareStudy("pat-01", "stu-02", keyed)(f.as(f.writer)); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("another request under the key: %v", o.err)
	}
	list := mustCall[*v1.ListPreparedStudiesResponse](t, "list", call(f.as(f.writer).prepared.ListPreparedStudies, &v1.ListPreparedStudiesRequest{Tenant: "lab1"}))
	if n := len(list.GetStudies()); n != 1 {
		t.Errorf("the tenant holds %d prepared studies, want 1", n)
	}
	patient := func() *v1.PreparedPatient {
		return mustCall[*v1.CreatePreparedPatientResponse](t, "a patient", call(f.as(f.writer).prepared.CreatePreparedPatient,
			&v1.CreatePreparedPatientRequest{Tenant: "lab1", Label: "pat-09", IdempotencyKey: "patient-9"})).GetPatient()
	}
	if a, b := patient(), patient(); a.GetId() != b.GetId() {
		t.Errorf("a patient's request sent again made %s after %s", b.GetId(), a.GetId())
	}
}

// TestAGivenUIDIsNowhere guards a Study Instance UID a caller gave: made,
// refused as not valid and refused as taken, it is in no answer, no entry of
// either audit log, no event and no line of the server's log.
func TestAGivenUIDIsNowhere(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	made := f.study(t, f.writer, "pat-01", "stu-01", withUID(givenUID))
	id := made.GetStudy().GetId()
	said := []string{fmt.Sprint(made)}
	for _, uid := range []string{givenUID, givenUID + "x"} {
		said = append(said, fmt.Sprint(prepareStudy("pat-02", "stu-01", withUID(uid))(f.as(f.writer)).err), fmt.Sprint(prepareStudy("pat-02", "stu-01", withUID(uid))(f.as(f.masked)).err))
	}
	got := mustCall[*v1.GetPreparedStudyResponse](t, "get", call(f.as(f.writer).prepared.GetPreparedStudy, &v1.GetPreparedStudyRequest{Tenant: "lab1", Id: id}))
	said = append(said, fmt.Sprint(got), fmt.Sprintf("%+v", f.tenantLog("lab1")), fmt.Sprintf("%+v", f.masterLog()), f.log.String())
	page, err := f.lab1Feed(t).ReadEvents(ctx, "", nil, tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		said = append(said, fmt.Sprintf("%+v", e.Payload))
	}
	for _, s := range said {
		if strings.Contains(s, givenUID) {
			t.Errorf("the given UID is in %.400s", s)
		}
	}
}

// testGetPreparedPatient guards GetPreparedPatient: reader; the record; one
// the tenant does not hold not found, and an id of another level refused.
func testGetPreparedPatient(t *testing.T) {
	f := newPreparedFixture(t)
	id := f.patient(t, f.writer, "pat-01").GetId()
	get := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.prepared.GetPreparedPatient, &v1.GetPreparedPatientRequest{Tenant: "lab1", Id: id})
		}
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: get(id), code: connect.CodeUnauthenticated},
		{name: "not there", as: f.lab1Reader, call: get(preparedPatientID), code: connect.CodeNotFound},
		{name: "a study's id", as: f.lab1Reader, call: get(preparedStudyID), code: connect.CodeInvalidArgument, msg: "id"},
		{name: "a masked key that did not make it", as: f.masked, call: get(id), code: connect.CodeNotFound},
		{name: "reader", as: f.lab1Reader, call: get(id), audit: changed(id, nil), check: func(t *testing.T, o outcome) {
			if p := o.res.(*v1.GetPreparedPatientResponse).GetPatient(); p.GetId() != id || p.GetLabel() != "pat-01" {
				t.Errorf("read %v", p)
			}
		}},
	})
}

// testGetPreparedStudy guards GetPreparedStudy: reader; the record without
// its UID; one the tenant does not hold not found.
func testGetPreparedStudy(t *testing.T) {
	f := newPreparedFixture(t)
	made := f.study(t, f.writer, "pat-01", "stu-01")
	id := made.GetStudy().GetId()
	get := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.prepared.GetPreparedStudy, &v1.GetPreparedStudyRequest{Tenant: "lab1", Id: id})
		}
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: get(id), code: connect.CodeUnauthenticated},
		{name: "not there", as: f.lab1Reader, call: get(preparedStudyID), code: connect.CodeNotFound},
		{name: "a masked key that did not make it", as: f.masked, call: get(id), code: connect.CodeNotFound},
		{name: "reader", as: f.lab1Reader, call: get(id), audit: changed(id, nil), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.GetPreparedStudyResponse)
			if r.GetStudy().GetId() != id || strings.Contains(fmt.Sprint(r), made.GetStudyInstanceUid()) {
				t.Errorf("read %v", r)
			}
		}},
	})
}

// testListPreparedPatients guards ListPreparedPatients: reader; the newest
// first, by state and label, in pages; a masked key its own alone.
func testListPreparedPatients(t *testing.T) {
	f := newPreparedFixture(t)
	f.patient(t, f.writer, "pat-01")
	f.patient(t, f.masked, "pat-02")
	f.patient(t, f.writer, "pat-03")
	list := func(mod func(*v1.ListPreparedPatientsRequest)) func(clients) outcome {
		r := &v1.ListPreparedPatientsRequest{Tenant: "lab1"}
		mod(r)
		return func(c clients) outcome { return call(c.prepared.ListPreparedPatients, r) }
	}
	all := func(*v1.ListPreparedPatientsRequest) {}
	labels := func(want ...string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			var got []string
			for _, p := range o.res.(*v1.ListPreparedPatientsResponse).GetPatients() {
				got = append(got, p.GetLabel())
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("listed %v, want %v", got, want)
			}
		}
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list(all), code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: list(all), check: labels("pat-03", "pat-02", "pat-01"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone}},
		{name: "one label", as: f.lab1Reader, call: list(func(r *v1.ListPreparedPatientsRequest) { r.PatientLabel = "pat-01" }), check: labels("pat-01")},
		{name: "filled", as: f.lab1Reader, call: list(func(r *v1.ListPreparedPatientsRequest) { r.State = v1.PreparedState_PREPARED_STATE_FILLED }), check: labels()},
		{name: "a page", as: f.lab1Reader, call: list(func(r *v1.ListPreparedPatientsRequest) { r.PageSize = 1 }), check: labels("pat-03")},
		{name: "a masked key", as: f.masked, call: list(all), check: labels("pat-02")},
		{name: "a state that is none", as: f.lab1Reader, call: list(func(r *v1.ListPreparedPatientsRequest) { r.State = 77 }), code: connect.CodeInvalidArgument, msg: "state"},
	})
}

// testListPreparedStudies guards ListPreparedStudies as the patients' list,
// and that no UID is in it.
func testListPreparedStudies(t *testing.T) {
	f := newPreparedFixture(t)
	uid := f.study(t, f.writer, "pat-01", "stu-01").GetStudyInstanceUid()
	f.study(t, f.masked, "pat-02", "stu-02")
	second := f.study(t, f.writer, "pat-01", "stu-03").GetStudy()
	list := func(mod func(*v1.ListPreparedStudiesRequest)) func(clients) outcome {
		r := &v1.ListPreparedStudiesRequest{Tenant: "lab1"}
		mod(r)
		return func(c clients) outcome { return call(c.prepared.ListPreparedStudies, r) }
	}
	all := func(*v1.ListPreparedStudiesRequest) {}
	labels := func(want ...string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			var got []string
			for _, s := range o.res.(*v1.ListPreparedStudiesResponse).GetStudies() {
				got = append(got, s.GetStudyLabel())
			}
			if strings.Join(got, ",") != strings.Join(want, ",") || strings.Contains(fmt.Sprint(o.res), uid) {
				t.Errorf("listed %v (%v), want %v and no UID", got, o.res, want)
			}
		}
	}
	next := ""
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list(all), code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: list(all), check: labels("stu-03", "stu-02", "stu-01"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone}},
		{name: "one patient's", as: f.lab1Reader, call: list(func(r *v1.ListPreparedStudiesRequest) { r.PatientLabel = second.GetPatientLabel() }), check: labels("stu-03", "stu-01")},
		{name: "a masked key", as: f.masked, call: list(all), check: labels("stu-02")},
		{name: "a page", as: f.lab1Reader, call: list(func(r *v1.ListPreparedStudiesRequest) { r.PageSize = 2 }), check: func(t *testing.T, o outcome) {
			labels("stu-03", "stu-02")(t, o)
			next = o.res.(*v1.ListPreparedStudiesResponse).GetNextPageToken()
		}},
	})
	f.run(t, []tcase{
		{name: "the next page", as: f.lab1Reader, call: list(func(r *v1.ListPreparedStudiesRequest) { r.PageSize, r.PageToken = 2, next }), check: labels("stu-01")},
		{name: "a page of another list", as: f.masked, call: list(func(r *v1.ListPreparedStudiesRequest) { r.PageToken = next }), code: connect.CodeInvalidArgument, msg: "page_token"},
	})
}

// testUpdatePreparedPatient guards UpdatePreparedPatient: writer; the label
// and the expiry changed by a mask, with the etag it was read with; the
// studies under it follow the label; the entry names the fields.
func testUpdatePreparedPatient(t *testing.T) {
	f := newPreparedFixture(t)
	st := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	id := st.GetPatientId()
	read := func() *v1.PreparedPatient {
		return mustCall[*v1.GetPreparedPatientResponse](t, "read", call(f.as(f.writer).prepared.GetPreparedPatient, &v1.GetPreparedPatientRequest{Tenant: "lab1", Id: id})).GetPatient()
	}
	etag := read().GetEtag()
	update := func(label, etag string, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.prepared.UpdatePreparedPatient, &v1.UpdatePreparedPatientRequest{Tenant: "lab1", Id: id, Label: label, Etag: etag, UpdateMask: mask(paths...)})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: update("pat-02", etag, "label"), code: connect.CodePermissionDenied},
		{name: "no etag", as: f.writer, call: update("pat-02", "", "label"), code: connect.CodeInvalidArgument, msg: "etag: is required"},
		{name: "the id", as: f.writer, call: update("pat-02", etag, "id"), code: connect.CodeInvalidArgument, msg: "does not change"},
		{name: "a masked key that did not make it", as: f.masked, call: update("pat-02", etag, "label"), code: connect.CodeNotFound},
		{name: "changed", as: f.writer, call: update("pat-02", etag, "label"), audit: changed(id, map[string]string{"update_mask": "label"}), check: func(t *testing.T, o outcome) {
			if p := o.res.(*v1.UpdatePreparedPatientResponse).GetPatient(); p.GetLabel() != "pat-02" || p.GetEtag() == etag || p.GetId() != id {
				t.Errorf("changed to %v", p)
			}
		}},
		{name: "changed since", as: f.writer, call: update("pat-03", etag, "label"), code: connect.CodeAborted, msg: "STALE_ETAG"},
	})
	got := mustCall[*v1.GetPreparedStudyResponse](t, "read the study", call(f.as(f.writer).prepared.GetPreparedStudy, &v1.GetPreparedStudyRequest{Tenant: "lab1", Id: st.GetId()}))
	if l := got.GetStudy().GetPatientLabel(); l != "pat-02" {
		t.Errorf("the study under the patient is of %q, want pat-02", l)
	}
}

// testUpdatePreparedStudy guards UpdatePreparedStudy: writer; the label and
// the expiry changed by a mask; the expiry within its bounds; the patient and
// the UID never.
func testUpdatePreparedStudy(t *testing.T) {
	f := newPreparedFixture(t)
	st := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	f.study(t, f.writer, "pat-01", "stu-02")
	ends := f.now().Add(48 * time.Hour)
	update := func(label, etag string, at time.Time, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.prepared.UpdatePreparedStudy, &v1.UpdatePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(), StudyLabel: label, Etag: etag,
				ExpireTime: timestamppb.New(at), UpdateMask: mask(paths...)})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: update("stu-03", st.GetEtag(), ends, "study_label"), code: connect.CodePermissionDenied},
		{name: "taken", as: f.writer, call: update("stu-02", st.GetEtag(), ends, "study_label"), code: connect.CodeAlreadyExists, msg: "label"},
		{name: "the UID", as: f.writer, call: update("", st.GetEtag(), ends, "study_instance_uid"), code: connect.CodeInvalidArgument, msg: "does not change"},
		{name: "ends too soon", as: f.writer, call: update("", st.GetEtag(), f.now(), "expire_time"), code: connect.CodeInvalidArgument, msg: "expire_time"},
		{name: "changed", as: f.writer, call: update("stu-03", st.GetEtag(), ends, "study_label", "expire_time"),
			audit: changed(st.GetId(), map[string]string{"update_mask": "study_label,expire_time"}), check: func(t *testing.T, o outcome) {
				if s := o.res.(*v1.UpdatePreparedStudyResponse).GetStudy(); s.GetStudyLabel() != "stu-03" || !s.GetExpireTime().AsTime().Equal(ends.Truncate(time.Microsecond)) {
					t.Errorf("changed to %v", s)
				}
			}},
	})
}

// testRemovePreparedPatient guards RemovePreparedPatient: writer; refused
// without a reason and while a study waits under the patient; the entry keeps
// the reason.
func testRemovePreparedPatient(t *testing.T) {
	f := newPreparedFixture(t)
	st := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	remove := func(id, reason string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.prepared.RemovePreparedPatient, &v1.RemovePreparedPatientRequest{Tenant: "lab1", Id: id, Reason: reason})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: remove(st.GetPatientId(), "typed wrong"), code: connect.CodePermissionDenied},
		{name: "no reason", as: f.writer, call: remove(st.GetPatientId(), ""), code: connect.CodeInvalidArgument, msg: "reason"},
		{name: "a study waits", as: f.writer, call: remove(st.GetPatientId(), "typed wrong"), code: connect.CodeFailedPrecondition},
	})
	id := f.patient(t, f.writer, "pat-02").GetId()
	f.run(t, []tcase{
		{name: "a masked key that did not make it", as: f.masked, call: remove(id, "typed wrong"), code: connect.CodeNotFound},
		{name: "removed", as: f.writer, call: remove(id, "typed wrong"), audit: changed(id, map[string]string{"reason": "typed wrong"})},
		{name: "again", as: f.writer, call: remove(id, "typed wrong"), code: connect.CodeNotFound},
	})
}

// testRemovePreparedStudy guards RemovePreparedStudy: writer; the study
// removed and its labels free again; the events of the three changes in the
// feed, by id and labels.
func testRemovePreparedStudy(t *testing.T) {
	f := newPreparedFixture(t)
	st := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	remove := func(c clients) outcome {
		return call(c.prepared.RemovePreparedStudy, &v1.RemovePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(), Reason: "not booked"})
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: remove, code: connect.CodePermissionDenied},
		{name: "a masked key that did not make it", as: f.masked, call: remove, code: connect.CodeNotFound},
		{name: "removed", as: f.writer, call: remove, audit: changed(st.GetId(), map[string]string{"reason": "not booked"})},
		{name: "again", as: f.writer, call: remove, code: connect.CodeNotFound},
	})
	second := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	want := []string{"study_prepared " + st.GetId() + " pat-01/stu-01", "prepared_removed " + st.GetId() + " pat-01/stu-01", "study_prepared " + second.GetId() + " pat-01/stu-01"}
	if got := f.eventsOf(t); strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("the feed tells %v, want %v", got, want)
	}
}

// TestMaskedKeyPreparesItsOwn guards a masked key's prepared records: it is
// refused a UID of its own before anything is looked up, is answered the one
// the server makes, changes and removes what it made, and is told in one
// sentence, whatever took a label, that it cannot have it, while the tenant's
// log keeps the real reason.
func TestMaskedKeyPreparesItsOwn(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	f.patient(t, f.writer, "pat-90")
	f.study(t, f.writer, "pat-91", "stu-01", withUID(givenUID))
	refusals := map[string]bool{}
	for what, uid := range map[string]string{"one the archive knows": givenUID, "one it does not": "1.2.3.4"} {
		o := prepareStudy("pat-01", "stu-01", withUID(uid))(f.as(f.masked))
		if o.code() != connect.CodePermissionDenied {
			t.Errorf("a masked key gave a UID, %s: %v", what, o.err)
		}
		refusals[o.message()] = true
	}
	if len(refusals) != 1 {
		t.Errorf("the refusals tell a known UID from another: %v", refusals)
	}
	made := f.study(t, f.masked, "pat-01", "stu-01")
	if !strings.HasPrefix(made.GetStudyInstanceUid(), "2.25.") {
		t.Errorf("a masked key was answered the UID %q, want the one made", made.GetStudyInstanceUid())
	}
	said := map[string]bool{}
	for what, ask := range map[string]func(clients) outcome{
		"a patient's label another prepared": preparePatient("pat-90"),
		"a study's label another prepared":   prepareStudy("pat-91", "stu-01"),
		"a label of its own":                 prepareStudy("pat-01", "stu-01"),
	} {
		o := ask(f.as(f.masked))
		if o.code() != connect.CodeAlreadyExists {
			t.Errorf("%s: %v, want ALREADY_EXISTS", what, o.err)
		}
		said[o.message()] = true
	}
	if len(said) != 1 {
		t.Errorf("the refusals tell who took a label: %v", said)
	}
	real := 0
	for _, e := range f.tenantLog("lab1") {
		if e.Outcome != master.OutcomeDone && strings.Contains(e.Reason, "the tenant already has") {
			real++
		}
	}
	if real != 3 {
		t.Errorf("the tenant's log keeps the real reason of %d refusals, want 3", real)
	}
	st := made.GetStudy()
	taken := f.study(t, f.masked, "pat-01", "stu-07").GetStudy()
	relabel := func(id, label, etag string) outcome {
		return call(f.as(f.masked).prepared.UpdatePreparedPatient, &v1.UpdatePreparedPatientRequest{Tenant: "lab1", Id: id, Label: label, Etag: etag, UpdateMask: mask("label")})
	}
	own := mustCall[*v1.ListPreparedPatientsResponse](t, "its own patient", call(f.as(f.masked).prepared.ListPreparedPatients,
		&v1.ListPreparedPatientsRequest{Tenant: "lab1", PatientLabel: "pat-01"})).GetPatients()[0]
	for what, o := range map[string]outcome{
		"a study given a label taken": call(f.as(f.masked).prepared.UpdatePreparedStudy, &v1.UpdatePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(),
			StudyLabel: taken.GetStudyLabel(), Etag: st.GetEtag(), UpdateMask: mask("study_label")}),
		"a patient given a label another has": relabel(own.GetId(), "pat-90", own.GetEtag()),
	} {
		if o.code() != connect.CodeFailedPrecondition || !strings.HasPrefix(o.message(), maskedChange) {
			t.Errorf("%s: %v, want the one refusal of a change", what, o.err)
		}
	}
	change := func(as caller, label string) outcome {
		return call(f.as(as).prepared.UpdatePreparedStudy, &v1.UpdatePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(), StudyLabel: label, Etag: st.GetEtag(), UpdateMask: mask("study_label")})
	}
	if o := change(f.otherMasked, "stu-02"); o.code() != connect.CodeNotFound {
		t.Errorf("another masked key changed it: %v, want NOT_FOUND", o.err)
	}
	mustCall[*v1.UpdatePreparedStudyResponse](t, "change its own", change(f.masked, "stu-02"))
	mustCall[*v1.RemovePreparedStudyResponse](t, "remove its own", call(f.as(f.masked).prepared.RemovePreparedStudy,
		&v1.RemovePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(), Reason: "not booked"}))
}

// TestMaskedKeyUnderAnothersPatient guards what a masked key learns of, and
// does to, a patient another prepared: no answer tells it the id of a study's
// patient; a study of its own does not move that patient's expiry, by a create
// or a change; and its own patient, under which another's study waits, is not
// removed: each refused in one sentence, the audit entry of the removal with
// its reason.
func TestMaskedKeyUnderAnothersPatient(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	ends := f.now().Add(72 * time.Hour).Truncate(time.Microsecond)
	theirs := f.study(t, f.writer, "pat-90", "stu-01", until(ends)).GetStudy()
	expiry := func() time.Time {
		t.Helper()
		return mustCall[*v1.GetPreparedPatientResponse](t, "read the patient", call(f.as(f.writer).prepared.GetPreparedPatient,
			&v1.GetPreparedPatientRequest{Tenant: "lab1", Id: theirs.GetPatientId()})).GetPatient().GetExpireTime().AsTime()
	}
	if o := prepareStudy("pat-90", "stu-02", until(ends.Add(time.Hour)))(f.as(f.masked)); o.code() != connect.CodeAlreadyExists || !strings.HasPrefix(o.message(), maskedCreate) {
		t.Errorf("a study that waits longer than another's patient: %v, want the one refusal", o.err)
	}
	st := f.study(t, f.masked, "pat-90", "stu-02", until(ends)).GetStudy()
	update := func(at time.Time) outcome {
		return call(f.as(f.masked).prepared.UpdatePreparedStudy, &v1.UpdatePreparedStudyRequest{Tenant: "lab1", Id: st.GetId(), Etag: st.GetEtag(),
			ExpireTime: timestamppb.New(at), UpdateMask: mask("expire_time")})
	}
	if o := update(ends.Add(time.Hour)); o.code() != connect.CodeFailedPrecondition || !strings.HasPrefix(o.message(), maskedChange) {
		t.Errorf("its expiry moved past the patient's: %v, want the one refusal", o.err)
	}
	if got := expiry(); !got.Equal(ends) {
		t.Errorf("another's patient waits until %v, want %v as before", got, ends)
	}
	got := mustCall[*v1.GetPreparedStudyResponse](t, "read", call(f.as(f.masked).prepared.GetPreparedStudy, &v1.GetPreparedStudyRequest{Tenant: "lab1", Id: st.GetId()})).GetStudy()
	listed := mustCall[*v1.ListPreparedStudiesResponse](t, "list", call(f.as(f.masked).prepared.ListPreparedStudies, &v1.ListPreparedStudiesRequest{Tenant: "lab1"})).GetStudies()
	changedTo := mustCall[*v1.UpdatePreparedStudyResponse](t, "an earlier expiry", update(ends.Add(-time.Hour))).GetStudy()
	for what, s := range map[string]*v1.PreparedStudy{"the create": st, "the read": got, "the list": listed[0], "the change": changedTo} {
		if s.GetId() != st.GetId() || s.GetPatientId() != "" {
			t.Errorf("%s answers a masked key %v, want its study without the patient's id", what, s)
		}
	}
	mine := f.patient(t, f.masked, "pat-01").GetId()
	f.study(t, f.writer, "pat-01", "stu-01")
	f.run(t, []tcase{{name: "a study of another waits under its patient", as: f.masked, call: func(c clients) outcome {
		return call(c.prepared.RemovePreparedPatient, &v1.RemovePreparedPatientRequest{Tenant: "lab1", Id: mine, Reason: "not booked"})
	}, code: connect.CodeFailedPrecondition, msg: maskedRemoval,
		audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"reason": "not booked"}}}})
}

// TestMaskedKeyIsToldOneRefusal guards the answer to a masked key whose record
// cannot be prepared for what others did: the label held by a delete that can
// be undone, named by one that is purged, given to files on their way, or past
// the bound of waiting records. Each is the same sentence and code, while
// another key is told which, or the masked key could ask label by label what
// was deleted and what is arriving.
func TestMaskedKeyIsToldOneRefusal(t *testing.T) {
	t.Parallel()
	a := newCorrectionArchive(t)
	a.deletePatient(t, a.other)
	gone := a.deletePatient(t, a.patient)
	mustCall[*v1.PurgeCorrectionResponse](t, "purge", purgeCall(gone.GetId())(a.as(a.lab1Admin)))
	a.waitCorrection(t, gone.GetId(), purged)
	f := newPreparedFixture(t)
	p := f.pipelineOf("lab1")
	r, _, err := p.OpenReception(ctx, "scanner1", "2.25.77", f.newID(), f.now())
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []tenant.ReceptionStep{{From: r.State, Event: reception.Quiet},
		{From: reception.Complete, Event: reception.Identify, PatientLabel: "pat-20", StudyLabel: "stu-01", Storage: "main"}} {
		step.ID, step.At = r.ID, f.now()
		if _, err := p.StepReception(ctx, step, nil); err != nil {
			t.Fatal(err)
		}
	}
	bounded := newPreparedFixture(t)
	bounded.study(t, bounded.writer, "pat-01", "stu-01")
	mustCall[*v1.SetSettingResponse](t, "bound", call(bounded.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "prepared.max-waiting",
		Scope: installation(), Value: "1"}}))
	archiveMasked, _ := a.maskedKey(a.onTenant("lab1", master.RoleWriter))
	archiveWriter, _ := a.key(a.onTenant("lab1", master.RoleWriter))
	for _, c := range []struct {
		what           string
		masked, writer clients
		ask            func(clients) outcome
		real           string
	}{
		{"a label a delete holds", a.as(archiveMasked), a.as(archiveWriter), preparePatient(a.other), "correction"},
		{"a label a purged delete names", a.as(archiveMasked), a.as(archiveWriter), preparePatient(a.patient), "deleted"},
		{"labels files are arriving under", f.as(f.masked), f.as(f.writer), prepareStudy("pat-20", "stu-01"), "being archived"},
		{"at the bound of patients", bounded.as(bounded.masked), bounded.as(bounded.writer), preparePatient("pat-02"), "prepared.max-waiting"},
		{"at the bound of studies", bounded.as(bounded.masked), bounded.as(bounded.writer), prepareStudy("pat-01", "stu-02"), "prepared.max-waiting"},
	} {
		if o := c.ask(c.writer); o.err == nil || !strings.Contains(o.message(), c.real) {
			t.Errorf("%s: another key is answered %v, want why (%s)", c.what, o.err, c.real)
		}
		if o := c.ask(c.masked); o.code() != connect.CodeAlreadyExists || !strings.HasPrefix(o.message(), maskedCreate) {
			t.Errorf("%s: a masked key is answered %v, want the one refusal", c.what, o.err)
		}
	}
}

// TestStudiesUnderOnePatientAreBounded guards the most studies the API lets
// wait under one patient: one more is refused, saying so, and one under
// another patient is not.
func TestStudiesUnderOnePatientAreBounded(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	p, now := f.pipelineOf("lab1"), f.now().UTC().Truncate(time.Microsecond)
	for n := range tenant.MaxStudiesUnderPatient {
		uid := fmt.Sprintf("2.25.%d", 1000+n)
		if _, err := p.CreatePreparedStudy(ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(), PatientLabel: "pat-01",
			UID: tenant.NewPreparedUID(fmt.Sprintf("%064x", 2*n), fmt.Sprintf("%064x", 2*n+1), uid, uid+".1"), Source: tenant.PreparedByAPI,
			Expires: now.Add(time.Hour), Now: now}, master.AuditEntry{ID: f.newID(), Time: now, Method: "prepared.create",
			Outcome: master.OutcomeDone}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if o := prepareStudy("pat-01", "stu-01")(f.as(f.writer)); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "1000 prepared studies wait under this patient") {
		t.Errorf("one more under the patient: %v, want it refused", o.err)
	}
	f.study(t, f.writer, "pat-02", "stu-01")
}

// TestWaitingRecordInTheCatalog guards the catalog's answer for the id of a
// record that waits: not found, with the reason PREPARED, so a platform that
// keeps the id tells it from one that was never made; none for an id no
// record has, nor to a masked key that did not make the record.
func TestWaitingRecordInTheCatalog(t *testing.T) {
	t.Parallel()
	f := newPreparedFixture(t)
	st := f.study(t, f.writer, "pat-01", "stu-01").GetStudy()
	study := func(as caller, id string) outcome {
		return call(f.as(as).catalog.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", Id: id})
	}
	patient := func(as caller, id string) outcome {
		return call(f.as(as).catalog.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", Id: id})
	}
	for _, c := range []struct {
		what string
		o    outcome
		want string
	}{
		{"the study", study(f.lab1Reader, st.GetId()), "PREPARED"},
		{"the patient", patient(f.lab1Reader, st.GetPatientId()), "PREPARED"},
		{"a study never made", study(f.lab1Reader, preparedStudyID), ""},
		{"a patient never made", patient(f.lab1Reader, preparedPatientID), ""},
		{"the study to a masked key", study(f.masked, st.GetId()), ""},
		{"the patient to a masked key", patient(f.masked, st.GetPatientId()), ""},
	} {
		if c.o.code() != connect.CodeNotFound {
			t.Errorf("%s: %v, want NOT_FOUND", c.what, c.o.err)
			continue
		}
		if got := reasonOf(t, c.o).Reason; (got == "PREPARED") != (c.want == "PREPARED") {
			t.Errorf("%s: the reason %q, want PREPARED: %v", c.what, got, c.want == "PREPARED")
		}
	}
}

// TestAcceptGivenLabelsIsAPersonsDecision guards accept_given_labels: a
// tenant's admin turns it on and off and reads it back, its entry naming the
// field; a masked admin turns it on neither by a change nor on a receiver it
// adds, and may turn it off; and a change that makes the receiver
// de-identify turns it off and says so in the entry.
func TestAcceptGivenLabelsIsAPersonsDecision(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "deid" de-identifies with alpha; "plain" archives as received
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	accept := func(as caller, name string, on bool) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: name, AcceptGivenLabels: on}, UpdateMask: mask("accept_given_labels")})
	}
	reads := func(name string) bool {
		return mustCall[*v1.GetReceiverResponse](t, "get "+name, call(f.as(local).receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: name})).GetReceiver().GetAcceptGivenLabels()
	}
	if o := accept(masked, "deid", true); o.code() != connect.CodePermissionDenied || reads("deid") {
		t.Errorf("a masked admin turned it on: %v", o.err)
	}
	r := dimseReceiver("agents", "main", 11123)
	r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "alpha", Version: 1}}
	r.AcceptGivenLabels = true
	if o := createReceiver("lab1", r)(f.as(masked)); o.code() != connect.CodePermissionDenied {
		t.Errorf("a masked admin added a receiver that accepts: %v", o.err)
	}
	for _, name := range []string{"deid", "plain"} {
		o := accept(f.lab1Admin, name, true)
		if o.err != nil || !reads(name) {
			t.Fatalf("an admin turning it on at %s: %v", name, o.err)
		}
		f.checkAudit(t, name+" turned on", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: name,
			details: map[string]string{"accept_given_labels_before": "false", "accept_given_labels_after": "true"}})
	}
	if o := accept(masked, "deid", false); o.err != nil || reads("deid") {
		t.Errorf("a masked admin turning it off: %v", o.err)
	}
	o := call(f.as(f.lab1Admin).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "plain", Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "alpha", Version: 1}}}, UpdateMask: mask("deidentification"), Force: true, ForceReason: "a test"})
	if o.err != nil || reads("plain") {
		t.Fatalf("a change that makes the receiver de-identify leaves it on: %v", o.err)
	}
	f.checkAudit(t, "made to de-identify", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "plain",
		details: map[string]string{"accept_given_labels_before": "true", "accept_given_labels_after": "false"}})
}
