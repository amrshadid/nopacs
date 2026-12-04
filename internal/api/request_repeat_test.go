// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestCreateJobRequestID guards CreateJob's idempotency key: the same
// request with the same key answers the job the first request made, makes
// no second job, and records the repeat; another request under the key is
// refused IDEMPOTENCY_KEY_REUSED; another key's same key makes its own job;
// a key that is not valid is refused.
func TestCreateJobRequestID(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	s0 := d.series
	create := func(sender, id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", IdempotencyKey: id,
				Kind: &v1.CreateJobRequest_Send{Send: target(sender, s0.GetPatientLabel())}})
		}
	}
	var first string
	jobID := func(o outcome) string { return o.res.(*v1.CreateJobResponse).GetJob().GetId() }
	d.f.run(t, []tcase{
		{name: "first", as: d.operator, call: create("pacs", "retry-1"), check: func(t *testing.T, o outcome) { first = jobID(o) }},
		{name: "again", as: d.operator, call: create("pacs", "retry-1"), check: func(t *testing.T, o outcome) {
			if got := jobID(o); got != first || o.res.(*v1.CreateJobResponse).GetJob().GetSend().GetSender() != "pacs" {
				t.Errorf("the repeat answered job %s to %s, want the first, %s", got, o.res.(*v1.CreateJobResponse).GetJob().GetSend().GetSender(), first)
			}
			es := entriesOf(d.f.tenantLog("lab1"), o.requestID)
			if len(es) != 1 || es[0].Object != first || es[0].Details["repeated"] != "true" || es[0].Details["client_request_id"] != "retry-1" {
				t.Errorf("the repeat's entry: %+v", es)
			}
		}},
		{name: "another request, the same id", as: d.operator, call: create("spare", "retry-1"), code: connect.CodeFailedPrecondition,
			msg: "IDEMPOTENCY_KEY_REUSED"},
		{name: "another key, the same id", as: d.f.lab1Admin, call: create("pacs", "retry-1"), check: func(t *testing.T, o outcome) {
			if jobID(o) == first {
				t.Error("another key's request was answered the first key's job")
			}
		}},
		{name: "an id that is not valid", as: d.operator, call: create("pacs", "no spaces"), code: connect.CodeInvalidArgument, msg: "idempotency_key"},
	})
	res := call(d.f.as(d.operator).jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"})
	n := 0
	for _, j := range res.res.(*v1.ListJobsResponse).GetJobs() {
		if j.GetCreatedByKeyId() == d.operatorID {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the operator's key made %d jobs, want 1", n)
	}
}

// TestCreateKeyRequestID guards CreateKey's idempotency key: a repeat makes no
// second key and answers the first without its secret.
func TestCreateKeyRequestID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var first *v1.CreateKeyResponse
	f.run(t, []tcase{
		{name: "first", as: f.instAdmin, call: createKey(&v1.CreateKeyRequest{Holder: "robot", IdempotencyKey: "k-1"}),
			check: func(t *testing.T, o outcome) { first = o.res.(*v1.CreateKeyResponse) }},
		{name: "again", as: f.instAdmin, call: createKey(&v1.CreateKeyRequest{Holder: "robot", IdempotencyKey: "k-1"}),
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.CreateKeyResponse)
				if r.GetKey().GetId() != first.GetKey().GetId() || r.GetSecret() != "" || first.GetSecret() == "" {
					t.Errorf("the repeat: key %s, secret %q; the first: %s", r.GetKey().GetId(), r.GetSecret(), first.GetKey().GetId())
				}
			}},
	})
}
