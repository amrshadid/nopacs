// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testDecideQuarantinedFiles guards a decision on many held files: a
// masked key and a reader are refused; a reject without a reason, a
// filter naming a state, and a confirm without a token are invalid; a
// token not from a preview, or from a preview the held files changed
// since, is refused and decides nothing; a confirm decides exactly the
// files its preview counted, each with its own entry naming the call's
// count, and hands each rejected file's bytes to the pipeline; a release
// releases each.
func testDecideQuarantinedFiles(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	for range 3 {
		f.heldFile(t, "scanner1", false)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	decide := func(d v1.QuarantineDecision, reason string, preview bool, confirm string, filter *v1.ListQuarantinedFilesRequest) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.quarantine.DecideQuarantinedFiles, &v1.DecideQuarantinedFilesRequest{Tenant: "lab1", Decision: d, Reason: reason,
				ValidateOnly: preview, Confirm: confirm, Filter: filter})
		}
	}
	reject, release := v1.QuarantineDecision_QUARANTINE_DECISION_REJECT, v1.QuarantineDecision_QUARANTINE_DECISION_RELEASE
	var token string
	f.run(t, []tcase{
		{name: "a masked key", as: masked, call: decide(reject, "x", true, "", nil), code: connect.CodePermissionDenied},
		{name: "a reader", as: f.lab1Reader, call: decide(reject, "x", true, "", nil), code: connect.CodePermissionDenied},
		{name: "no decision", as: f.lab1Operator, call: decide(v1.QuarantineDecision_QUARANTINE_DECISION_UNSPECIFIED, "x", true, "", nil),
			code: connect.CodeInvalidArgument, msg: "decision"},
		{name: "a reject without a reason", as: f.lab1Operator, call: decide(reject, "", true, "", nil), code: connect.CodeInvalidArgument, msg: "reason"},
		{name: "a filter naming a state", as: f.lab1Operator, call: decide(reject, "x", true, "", &v1.ListQuarantinedFilesRequest{State: v1.QuarantineState_QUARANTINE_STATE_HELD}),
			code: connect.CodeInvalidArgument, msg: "filter"},
		{name: "a confirm without a token", as: f.lab1Operator, call: decide(reject, "x", false, "", nil), code: connect.CodeInvalidArgument, msg: "confirm"},
		{name: "a token no preview gave", as: f.lab1Operator, call: decide(reject, "x", false, "q1.made-up", nil), code: connect.CodeFailedPrecondition},
		{name: "a preview", as: f.lab1Operator, call: decide(reject, "re-sent by mistake", true, "", &v1.ListQuarantinedFilesRequest{Receiver: "scanner1"}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"decision": "reject", "validate_only": "true", "files": "3"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.DecideQuarantinedFilesResponse)
				token = res.GetConfirm()
				if res.GetFiles() != 3 || res.GetMore() || token == "" || res.GetDecided() != 0 {
					t.Errorf("the preview answered %v", res)
				}
				if _, r := f.parts.removals(); len(r) != 0 {
					t.Errorf("a preview removed bytes: %v", r)
				}
			}},
	})
	f.heldFile(t, "scanner1", false)
	f.run(t, []tcase{
		{name: "the held files changed since", as: f.lab1Operator, call: func(c clients) outcome {
			return decide(reject, "re-sent by mistake", false, token, &v1.ListQuarantinedFilesRequest{Receiver: "scanner1"})(c)
		}, code: connect.CodeFailedPrecondition, msg: "preview again"},
		{name: "another reason than the preview's", as: f.lab1Operator, call: func(c clients) outcome {
			return decide(reject, "another reason", true, "", &v1.ListQuarantinedFilesRequest{Receiver: "scanner1"})(c)
		}, check: func(t *testing.T, o outcome) { token = o.res.(*v1.DecideQuarantinedFilesResponse).GetConfirm() }},
		{name: "confirmed", as: f.lab1Operator, call: func(c clients) outcome {
			return decide(reject, "another reason", false, token, &v1.ListQuarantinedFilesRequest{Receiver: "scanner1"})(c)
		}, check: func(t *testing.T, o outcome) {
			res := o.res.(*v1.DecideQuarantinedFilesResponse)
			if res.GetFiles() != 4 || res.GetDecided() != 4 || len(res.GetFailures()) != 0 {
				t.Errorf("the confirm answered %v", res)
			}
			if _, r := f.parts.removals(); len(r) != 4 {
				t.Errorf("the confirm handed over %d removals, want 4", len(r))
			}
			es := entriesOf(f.tenantLog("lab1"), o.requestID)
			if len(es) != 4 {
				t.Fatalf("the confirm wrote %d entries, want one per file", len(es))
			}
			for _, e := range es {
				if e.Object == "" || e.Details["files"] != "4" || len(e.Details["files_sha256"]) != 64 || e.Details["decision"] != "reject" {
					t.Errorf("an entry of the confirm: %+v", e)
				}
			}
		}},
	})
	for range 2 {
		f.heldFile(t, "scanner1", false)
	}
	pv := mustCall[*v1.DecideQuarantinedFilesResponse](t, "preview", decide(release, "", true, "", nil)(f.as(f.lab1Operator)))
	res := mustCall[*v1.DecideQuarantinedFilesResponse](t, "release", decide(release, "", false, pv.GetConfirm(), nil)(f.as(f.lab1Operator)))
	if pv.GetFiles() != 2 || res.GetDecided() != 2 {
		t.Errorf("a release previewed %d and decided %d, want 2 and 2 (%v)", pv.GetFiles(), res.GetDecided(), res.GetFailures())
	}
	left := mustCall[*v1.ListQuarantinedFilesResponse](t, "list", call(f.as(f.lab1Operator).quarantine.ListQuarantinedFiles,
		&v1.ListQuarantinedFilesRequest{Tenant: "lab1", State: v1.QuarantineState_QUARANTINE_STATE_HELD}))
	if len(left.GetFiles()) != 0 {
		t.Errorf("%d files are still held after the decisions", len(left.GetFiles()))
	}
}
