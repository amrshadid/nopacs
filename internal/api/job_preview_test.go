// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestDeidJobValidateOnly guards CreateJob of a deid job with validate_only:
// it answers the series, instances and bytes the job would read, equal to
// what the catalog holds for the series, the study and the whole tenant,
// makes no job and claims no idempotency key; a target the tenant does not
// hold is not found, a reader is refused as a creation is, and a kind other
// than deid is invalid.
func TestDeidJobValidateOnly(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	validate := func(j *v1.DeidJob) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_Deid{Deid: j}, ValidateOnly: true, IdempotencyKey: "preview-1"})
		}
	}
	check := v1.DeidJobMode_DEID_JOB_MODE_CHECK
	f.run(t, []tcase{
		{name: "a reader", as: f.lab1Reader, call: validate(&v1.DeidJob{Mode: check}), code: connect.CodePermissionDenied},
		{name: "a mode is required as for the creation", as: d.operator, call: validate(&v1.DeidJob{}), code: connect.CodeInvalidArgument, msg: "deid.mode"},
		{name: "a patient not held", as: d.operator, call: validate(&v1.DeidJob{Mode: check, PatientLabel: "pat-none"}), code: connect.CodeNotFound},
		{name: "another kind", as: d.operator, call: func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", ValidateOnly: true,
				Kind: &v1.CreateJobRequest_Send{Send: target("pacs", d.study.GetPatientLabel())}})
		}, code: connect.CodeInvalidArgument, msg: "validate_only"},
		{name: "a series", as: d.operator,
			call:  validate(&v1.DeidJob{Mode: check, PatientLabel: d.series.GetPatientLabel(), StudyLabel: d.series.GetStudyLabel(), SeriesLabel: d.series.GetLabel()}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"kind": "deid", "validate_only": "true"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateJobResponse)
				p := res.GetPreview()
				if res.GetJob() != nil || p.GetSeries() != 1 || p.GetInstances() != d.series.GetInstanceCount() || p.GetBytes() != d.series.GetSizeBytes() || p.GetBytes() == 0 {
					t.Errorf("preview %v, job %v; the catalog reads %v", p, res.GetJob(), d.series)
				}
			}},
		{name: "the whole tenant", as: d.operator, call: validate(&v1.DeidJob{Mode: check}),
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.CreateJobResponse).GetPreview()
				if p.GetSeries() != 1 || p.GetInstances() != d.series.GetInstanceCount() || p.GetBytes() != d.series.GetSizeBytes() {
					t.Errorf("the whole tenant's preview is %v, want the one series %v", p, d.series)
				}
			}},
		{name: "no job was made", as: d.operator, call: func(c clients) outcome {
			return call(c.jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"})
		}, check: func(t *testing.T, o outcome) {
			if n := len(o.res.(*v1.ListJobsResponse).GetJobs()); n != 0 {
				t.Errorf("%d jobs after previews only", n)
			}
		}},
		{name: "the key was not claimed: the same key makes the job", as: d.operator,
			call: func(c clients) outcome {
				return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_Deid{Deid: &v1.DeidJob{Mode: check}}, IdempotencyKey: "preview-1"})
			}, check: func(t *testing.T, o outcome) {
				if res := o.res.(*v1.CreateJobResponse); res.GetJob().GetId() == "" || res.GetPreview() != nil {
					t.Errorf("the real creation answered %v", res)
				}
			}},
	})
}
