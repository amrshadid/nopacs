// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestListStepsByStudyInstanceUID guards the Study Instance UID filter of
// ListSteps: an operator is answered the steps of that UID not canceled and
// no others; a reader and a masked operator are refused it, and a masked key
// is refused the same way for a UID the tenant holds and one it does not,
// so the filter cannot be used to probe for an order; a malformed UID, and a
// page token with the filter, are invalid.
func TestListStepsByStudyInstanceUID(t *testing.T) {
	t.Parallel()
	f := newWorklistFixture(t)
	made := func() (id, uid string) {
		r := mustCall[*v1.CreateStepResponse](t, "create a step", createStep(stepJSON("PAT001"))(f.as(f.writer)))
		g := mustCall[*v1.GetStepResponse](t, "read the step", call(f.as(f.lab1Operator).worklist.GetStep, &v1.GetStepRequest{Tenant: "lab1", Id: r.GetStep().GetId()}))
		return r.GetStep().GetId(), g.GetStep().GetStudyInstanceUid()
	}
	idA, uidA := made()
	idB, uidB := made()
	if uidA == "" || uidA == uidB {
		t.Fatalf("two steps were given the UIDs %q and %q", uidA, uidB)
	}
	mustCall[*v1.CancelStepResponse](t, "cancel", call(f.as(f.writer).worklist.CancelStep, &v1.CancelStepRequest{Tenant: "lab1", Id: idB}))
	by := func(uid string, status v1.WorklistStepStatus, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1", StudyInstanceUid: uid, Status: status, PageToken: token})
		}
	}
	only := func(want ...string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			t.Helper()
			r := o.res.(*v1.ListStepsResponse)
			if len(r.GetSteps()) != len(want) || r.GetNextPageToken() != "" {
				t.Fatalf("listed %v, want the steps %v in one page", r.GetSteps(), want)
			}
			for i, s := range r.GetSteps() {
				if s.GetId() != want[i] || s.GetAttributes() != "" || s.GetStudyInstanceUid() != "" {
					t.Errorf("listed %v, want step %s without its values", s, want[i])
				}
			}
		}
	}
	absent := "2.25.1234567890123456789012345678901234567"
	f.run(t, []tcase{
		{name: "an operator, a UID held", as: f.lab1Operator, call: by(uidA, 0, ""), check: only(idA),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone}},
		{name: "an operator, a status that holds it", as: f.lab1Operator,
			call: by(uidA, v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED, ""), check: only(idA)},
		{name: "an operator, another status", as: f.lab1Operator,
			call: by(uidA, v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED, ""), check: only()},
		{name: "an operator, a canceled step's UID", as: f.lab1Operator, call: by(uidB, 0, ""), check: only()},
		{name: "an operator, a UID not held", as: f.lab1Operator, call: by(absent, 0, ""), check: only()},
		{name: "an operator, a malformed UID", as: f.lab1Operator, call: by("not a uid", 0, ""), code: connect.CodeInvalidArgument},
		{name: "an operator, a page token", as: f.lab1Operator, call: by(uidA, 0, "token"), code: connect.CodeInvalidArgument},
		{name: "a reader", as: f.lab1Reader, call: by(uidA, 0, ""), code: connect.CodePermissionDenied},
		{name: "a masked operator, a UID held", as: f.maskedOperator, call: by(uidA, 0, ""), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "a masked operator, a UID not held", as: f.maskedOperator, call: by(absent, 0, ""), code: connect.CodePermissionDenied, audit: maskedRefusal()},
	})
	// The refusal says nothing that tells the two apart.
	held := call(f.as(f.maskedOperator).worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1", StudyInstanceUid: uidA})
	none := call(f.as(f.maskedOperator).worklist.ListSteps, &v1.ListStepsRequest{Tenant: "lab1", StudyInstanceUid: absent})
	if held.err == nil || none.err == nil || held.err.Error() != none.err.Error() {
		t.Errorf("a masked key's refusals differ: %v / %v", held.err, none.err)
	}
}
