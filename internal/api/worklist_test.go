// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// stepJSON is a synthetic scheduled procedure step of Table K.6-1's type 1
// keys, its patient invented, with the Patient ID given.
func stepJSON(patientID string) string {
	id := ""
	if patientID != "" {
		id = `"00100020":{"vr":"LO","Value":["` + patientID + `"]},`
	}
	return `{"00100010":{"vr":"PN","Value":[{"Alphabetic":"DOE^JANE"}]},` + id +
		`"00401001":{"vr":"SH","Value":["RP001"]},"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["CT"]},` +
		`"00400001":{"vr":"AE","Value":["CT1"]},"00400002":{"vr":"DA","Value":["20261201"]},"00400003":{"vr":"TM","Value":["093000"]},` +
		`"00400009":{"vr":"SH","Value":["SPS001"]}}]}}`
}

// worklistFixture is lab1 with a writer and a masked key of each role
// WorklistService asks.
type worklistFixture struct {
	*fixture
	writer, maskedWriter, maskedOperator caller
}

// newWorklistFixture returns the fixture.
func newWorklistFixture(t *testing.T) *worklistFixture {
	t.Helper()
	f := &worklistFixture{fixture: newFixture(t)}
	f.writer, _ = f.key(f.onTenant("lab1", master.RoleWriter))
	f.maskedWriter, _ = f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	f.maskedOperator, _ = f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	return f
}

// createStep is a call of CreateStep on lab1.
func createStep(attributes string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.worklist.CreateStep, &v1.CreateStepRequest{Tenant: "lab1", Attributes: attributes})
	}
}

// made makes a step as the writer and returns its id.
func (f *worklistFixture) made(t *testing.T) string {
	t.Helper()
	r := mustCall[*v1.CreateStepResponse](t, "create a step", createStep(stepJSON("PAT001"))(f.as(f.writer)))
	return r.GetStep().GetId()
}

// testCreateStep guards CreateStep: writer; a step made scheduled, answered
// without its values but with its Study Instance UID, filled under 2.25; a
// masked writer is answered no UID; attributes that are not DICOM JSON, or
// lack a type 1 key, are refused naming the attribute and never a value;
// the audit entry names the step and its modality.
func testCreateStep(t *testing.T) {
	f := newWorklistFixture(t)
	ok := createStep(stepJSON("PAT001"))
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: ok, code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: ok, code: connect.CodePermissionDenied},
		{name: "not JSON", as: f.writer, call: createStep("{"), code: connect.CodeInvalidArgument, msg: "attributes"},
		{name: "no Patient ID", as: f.writer, call: createStep(stepJSON("")), code: connect.CodeInvalidArgument, msg: "Patient ID (0010,0020)"},
		{name: "made", as: f.writer, call: ok, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"modality": "CT"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.CreateStepResponse)
				s := r.GetStep()
				if s.GetStatus() != v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED || s.GetModality() != "CT" ||
					strings.Join(s.GetStationAeTitles(), ",") != "CT1" || s.GetAttributes() != "" || s.GetId() == "" {
					t.Errorf("made as %v", s)
				}
				if !strings.HasPrefix(r.GetStudyInstanceUid(), "2.25.") {
					t.Errorf("Study Instance UID %q, want one filled under 2.25", r.GetStudyInstanceUid())
				}
			}},
		{name: "a masked writer", as: f.maskedWriter, call: ok, check: func(t *testing.T, o outcome) {
			if uid := o.res.(*v1.CreateStepResponse).GetStudyInstanceUid(); uid != "" {
				t.Errorf("a masked key was answered the Study Instance UID %q", uid)
			}
		}},
	})
	o := createStep(stepJSON(""))(f.as(f.writer))
	if strings.Contains(o.message(), "DOE") {
		t.Errorf("a refusal carried a value of the step: %q", o.message())
	}
}

// TestCreateStepRequestIDMakesOneStep guards CreateStep's request_id: the
// same id sent again by the same key with the same attributes answers the
// step the first made, with its Study Instance UID, and makes no second
// step, while other attributes under it are refused IDEMPOTENCY_KEY_REUSED; another key's same id, and another id, make their own; an
// id that breaks the rule is invalid.
func TestCreateStepRequestIDMakesOneStep(t *testing.T) {
	t.Parallel()
	f := newWorklistFixture(t)
	create := func(as caller, id, patient string) outcome {
		return call(f.as(as).worklist.CreateStep, &v1.CreateStepRequest{Tenant: "lab1", Attributes: stepJSON(patient), IdempotencyKey: id})
	}
	first := mustCall[*v1.CreateStepResponse](t, "first", create(f.writer, "order-8841", "PAT001"))
	again := create(f.writer, "order-8841", "PAT001")
	second := mustCall[*v1.CreateStepResponse](t, "again", again)
	if second.GetStep().GetId() != first.GetStep().GetId() || second.GetStudyInstanceUid() != first.GetStudyInstanceUid() {
		t.Errorf("a repeat answered step %s (%s), the first was %s (%s)", second.GetStep().GetId(), second.GetStudyInstanceUid(),
			first.GetStep().GetId(), first.GetStudyInstanceUid())
	}
	f.checkAudit(t, "a repeat", again.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: first.GetStep().GetId(),
		details: map[string]string{"repeated": "true"}})
	// Other attributes under the same id are another order, refused rather
	// than answered the first order's step.
	if o := create(f.writer, "order-8841", "PAT002"); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("other attributes under the first id: %v, want IDEMPOTENCY_KEY_REUSED", o.err)
	}
	steps := func() int {
		return len(mustCall[*v1.ListStepsResponse](t, "list", call(f.as(local).worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1"})).GetSteps())
	}
	if n := steps(); n != 1 {
		t.Errorf("after a repeat the worklist holds %d steps, want 1", n)
	}
	other, _ := f.key(f.onTenant("lab1", master.RoleWriter))
	if r := mustCall[*v1.CreateStepResponse](t, "another key", create(other, "order-8841", "PAT001")); r.GetStep().GetId() == first.GetStep().GetId() {
		t.Errorf("another key's same id answered the first key's step")
	}
	if r := mustCall[*v1.CreateStepResponse](t, "another id", create(f.writer, "order-8842", "PAT001")); r.GetStep().GetId() == first.GetStep().GetId() {
		t.Errorf("another id answered the first step")
	}
	if n := steps(); n != 3 {
		t.Errorf("the worklist holds %d steps, want 3", n)
	}
	if o := create(f.writer, "has space", "PAT001"); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.message(), "idempotency_key") {
		t.Errorf("an idempotency_key with a space answers %v", o.err)
	}
}

// testUpdateStep guards UpdateStep: writer; the attributes replaced; a step
// that does not exist; a step canceled is changed no more.
func testUpdateStep(t *testing.T) {
	f := newWorklistFixture(t)
	id := f.made(t)
	update := func(id, attributes string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.worklist.UpdateStep, &v1.UpdateStepRequest{Tenant: "lab1", Id: id, Attributes: attributes})
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: update(id, stepJSON("PAT002")), code: connect.CodePermissionDenied},
		{name: "not there", as: f.writer, call: update("nothing1", stepJSON("PAT002")), code: connect.CodeNotFound},
		{name: "changed", as: f.writer, call: update(id, stepJSON("PAT002")), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: id}},
	})
	mustCall[*v1.CancelStepResponse](t, "cancel", call(f.as(f.writer).worklist.CancelStep, &v1.CancelStepRequest{Tenant: "lab1", Id: id}))
	f.run(t, []tcase{
		{name: "canceled", as: f.writer, call: update(id, stepJSON("PAT003")), code: connect.CodeFailedPrecondition},
	})
}

// testCancelStep guards CancelStep: writer; a step canceled, and canceled
// again answered as it is; a step that does not exist.
func testCancelStep(t *testing.T) {
	f := newWorklistFixture(t)
	id := f.made(t)
	cancel := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.worklist.CancelStep, &v1.CancelStepRequest{Tenant: "lab1", Id: id})
		}
	}
	canceled := func(t *testing.T, o outcome) {
		if s := o.res.(*v1.CancelStepResponse).GetStep(); s.GetStatus() != v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED {
			t.Errorf("canceled as %v", s)
		}
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: cancel(id), code: connect.CodePermissionDenied},
		{name: "not there", as: f.writer, call: cancel("nothing1"), code: connect.CodeNotFound},
		{name: "canceled", as: f.writer, call: cancel(id), check: canceled, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: id}},
		{name: "again", as: f.writer, call: cancel(id), check: canceled},
	})
}

// testGetStep guards GetStep: operator, never a masked key; the step with
// its attributes, Study Instance UID and scheduled start.
func testGetStep(t *testing.T) {
	f := newWorklistFixture(t)
	id := f.made(t)
	get := func(id string) func(clients) outcome {
		return func(c clients) outcome { return call(c.worklist.GetStep, &v1.GetStepRequest{Tenant: "lab1", Id: id}) }
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: get(id), code: connect.CodePermissionDenied},
		{name: "a writer", as: f.writer, call: get(id), code: connect.CodePermissionDenied},
		{name: "a masked operator", as: f.maskedOperator, call: get(id), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "not there", as: f.lab1Operator, call: get("nothing1"), code: connect.CodeNotFound},
		{name: "operator", as: f.lab1Operator, call: get(id), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: id},
			check: func(t *testing.T, o outcome) {
				s := o.res.(*v1.GetStepResponse).GetStep()
				if !strings.Contains(s.GetAttributes(), "DOE^JANE") || !strings.Contains(s.GetAttributes(), "PAT001") ||
					!strings.HasPrefix(s.GetStudyInstanceUid(), "2.25.") || s.GetScheduledStartDate() != "20261201" ||
					!strings.Contains(s.GetAttributes(), "00081110") {
					t.Errorf("read as %v", s)
				}
			}},
	})
}

// TestStepTimesAreAnOperatorsToSee guards a step's making and removal
// times, which tell when its patient is seen (a waiting step is removed
// worklist.expire after its start): left out of what ListSteps, CreateStep
// and CancelStep answer a reader, a writer or a masked operator, answered
// to an operator whose key is not masked; and worklist.keep and
// worklist.expire, how long originals stay, refused to a masked admin.
func TestStepTimesAreAnOperatorsToSee(t *testing.T) {
	t.Parallel()
	f := newWorklistFixture(t)
	made := mustCall[*v1.CreateStepResponse](t, "create a step", createStep(stepJSON("PAT001"))(f.as(f.writer)))
	if s := made.GetStep(); s.GetRemoveTime() != nil || s.GetCreateTime() != nil {
		t.Errorf("a writer was answered the step's times: %v", s)
	}
	list := func(as caller) *v1.WorklistStep {
		t.Helper()
		r := mustCall[*v1.ListStepsResponse](t, "list", call(f.as(as).worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1"}))
		if len(r.GetSteps()) != 1 {
			t.Fatalf("listed %v", r)
		}
		return r.GetSteps()[0]
	}
	for name, as := range map[string]caller{"a reader": f.lab1Reader, "a masked operator": f.maskedOperator} {
		if s := list(as); s.GetRemoveTime() != nil || s.GetCreateTime() != nil {
			t.Errorf("%s was answered the step's times: %v", name, s)
		}
	}
	if s := list(f.lab1Operator); s.GetRemoveTime() == nil || s.GetCreateTime() == nil {
		t.Errorf("an operator was not answered the step's times: %v", s)
	}
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	for _, name := range []string{"worklist.keep", "worklist.expire"} {
		o := call(f.as(maskedAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: tenantScope("lab1"), Value: "2d"}})
		if o.code() != connect.CodePermissionDenied {
			t.Errorf("a masked admin set %s: %v", name, o.err)
		}
		if o := call(f.as(f.lab1Admin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: tenantScope("lab1"), Value: "2d"}}); o.err != nil {
			t.Errorf("an admin set %s: %v", name, o.err)
		}
	}
}

// testListSteps guards ListSteps: reader; the steps without their values
// or start, a status filter, and the counts by status.
func testListSteps(t *testing.T) {
	f := newWorklistFixture(t)
	f.made(t)
	second := f.made(t)
	mustCall[*v1.CancelStepResponse](t, "cancel", call(f.as(f.writer).worklist.CancelStep, &v1.CancelStepRequest{Tenant: "lab1", Id: second}))
	list := func(status v1.WorklistStepStatus) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1", Status: status})
		}
	}
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: list(0), code: connect.CodePermissionDenied},
		{name: "every status", as: f.lab1Reader, call: list(0), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone}, check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListStepsResponse)
			if len(r.GetSteps()) != 2 || len(r.GetCounts()) != 2 {
				t.Fatalf("listed %v", r)
			}
			for _, s := range r.GetSteps() {
				if s.GetAttributes() != "" || s.GetStudyInstanceUid() != "" || s.GetScheduledStartDate() != "" {
					t.Errorf("a listed step carried a value: %v", s)
				}
			}
		}},
		{name: "canceled", as: f.lab1Reader, call: list(v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED), check: func(t *testing.T, o outcome) {
			if r := o.res.(*v1.ListStepsResponse); len(r.GetSteps()) != 1 || r.GetSteps()[0].GetId() != second {
				t.Errorf("canceled steps %v", r.GetSteps())
			}
		}},
	})
}
