// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestCreateJobSendBatch guards a batch send: one send job per target, its
// ids the batch's followed by -1, -2, the same target named twice kept
// once; the entry names the count and the targets, and a search's fields
// but never its value; a masked key is refused as for one send; both
// targets and a query, neither, a level without a query, a target not held
// (by its place), a search that matches nothing and more targets than
// job.send-batch-max are refused; the same request sent again with its
// idempotency key answers every job of the batch, and another batch under
// the key is refused.
func TestCreateJobSendBatch(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	s0 := d.series
	sub, ses, series := s0.GetPatientLabel(), s0.GetStudyLabel(), s0.GetLabel()
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	batch := func(b *v1.SendBatchJob, requestID string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", IdempotencyKey: requestID, Kind: &v1.CreateJobRequest_SendBatch{SendBatch: b}})
		}
	}
	targets := []*v1.SendTarget{{PatientLabel: sub}, {PatientLabel: sub, StudyLabel: ses}, {PatientLabel: sub, StudyLabel: ses, SeriesLabel: series},
		{PatientLabel: sub, StudyLabel: ses}}
	var first []string
	ids := func(o outcome) []string {
		var out []string
		for _, j := range o.res.(*v1.CreateJobResponse).GetJobs() {
			out = append(out, j.GetId())
		}
		return out
	}
	f.run(t, []tcase{
		{name: "a masked key", as: masked, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets}, ""), code: connect.CodePermissionDenied},
		{name: "a reader", as: f.lab1Reader, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets}, ""), code: connect.CodePermissionDenied},
		{name: "targets and a query", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets, Query: `Modality == "MR"`}, ""),
			code: connect.CodeInvalidArgument, msg: "send_batch.query"},
		{name: "neither", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs"}, ""), code: connect.CodeInvalidArgument, msg: "send_batch.targets"},
		{name: "a level without a query", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets, Level: "study"}, ""),
			code: connect.CodeInvalidArgument, msg: "send_batch.level"},
		{name: "a target not held", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: []*v1.SendTarget{{PatientLabel: sub}, {PatientLabel: "nosuchsubject"}}}, ""),
			code: connect.CodeNotFound, msg: "target 2"},
		{name: "a search that matches nothing", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Query: `Modality == "XA"`}, ""),
			code: connect.CodeNotFound, msg: "matches no row"},
		{name: "targets", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets}, "batch-1"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"kind": "send_batch", "sender": "pacs", "source": "targets",
				"jobs": "3", "targets": sub + "," + sub + "/" + ses + "," + sub + "/" + ses + "/" + series}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateJobResponse)
				first = ids(o)
				base, ok := strings.CutSuffix(res.GetJob().GetId(), "-1")
				if len(first) != 3 || !ok || first[1] != base+"-2" || first[2] != base+"-3" || res.GetJobs()[2].GetSend().GetSeriesLabel() != series ||
					res.GetJobs()[1].GetState() != v1.JobState_JOB_STATE_QUEUED {
					t.Errorf("a batch of three targets made %v", res.GetJobs())
				}
			}},
		{name: "the same request again", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets}, "batch-1"),
			check: func(t *testing.T, o outcome) {
				if got := ids(o); strings.Join(got, " ") != strings.Join(first, " ") {
					t.Errorf("the repeat answered %v, want the batch's %v", got, first)
				}
			}},
		{name: "another batch under the same key", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "spare", Targets: targets[:1]}, "batch-1"),
			code: connect.CodeFailedPrecondition, msg: "IDEMPOTENCY_KEY_REUSED"},
		{name: "a search", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Query: `has series (Modality == "MR")`, Level: "study"}, ""),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"source": "search", "level": "study", "fields": "Modality",
				"jobs": "1", "targets": sub + "/" + ses}},
			check: func(t *testing.T, o outcome) {
				es := entriesOf(f.tenantLog("lab1"), o.requestID)
				for _, e := range es {
					for k, v := range e.Details {
						if strings.Contains(v, `"MR"`) || strings.Contains(v, "MR\"") {
							t.Errorf("the entry keeps the search's value in %s=%q", k, v)
						}
					}
				}
			}},
	})
	f.setSetting(installation(), settings.JobSendBatchMax, "2")
	f.run(t, []tcase{
		{name: "more targets than the setting", as: d.operator, call: batch(&v1.SendBatchJob{Sender: "pacs", Targets: targets}, ""),
			code: connect.CodeFailedPrecondition, msg: "job.send-batch-max"},
	})
}

// TestPauseSendJob guards pausing a send job: an operator pauses and
// resumes it; paused, it answers paused with the reason "paused", which
// gives way to its sender's state once resumed; a masked key may not
// resume it, and a reader may not pause it.
func TestPauseSendJob(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	job := mustCall[*v1.CreateJobResponse](t, "CreateJob", createJob(target("spare", d.series.GetPatientLabel()))(f.as(d.operator))).GetJob().GetId()
	pause := func(c clients) outcome { return call(c.jobs.PauseJob, &v1.PauseJobRequest{Tenant: "lab1", Id: job}) }
	resume := func(c clients) outcome { return call(c.jobs.ResumeJob, &v1.ResumeJobRequest{Tenant: "lab1", Id: job}) }
	f.run(t, []tcase{
		{name: "a reader", as: f.lab1Reader, call: pause, code: connect.CodePermissionDenied},
		{name: "an operator pauses", as: d.operator, call: pause, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: job},
			check: func(t *testing.T, o outcome) {
				if j := o.res.(*v1.PauseJobResponse).GetJob(); !j.GetPaused() || j.GetReason() != "paused" || j.GetState() != v1.JobState_JOB_STATE_QUEUED {
					t.Errorf("the paused send job is %v", j)
				}
			}},
		{name: "read paused", as: f.lab1Reader, call: func(c clients) outcome {
			return call(c.jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: job})
		}, check: func(t *testing.T, o outcome) {
			if !o.res.(*v1.GetJobResponse).GetJob().GetPaused() {
				t.Error("GetJob of a paused send job does not say paused")
			}
		}},
		{name: "a masked key resumes to a sender not listed for it", as: masked, call: resume, code: connect.CodePermissionDenied,
			msg: access.MessageMaskedDestination},
		{name: "an operator resumes", as: d.operator, call: resume, check: func(t *testing.T, o outcome) {
			if j := o.res.(*v1.ResumeJobResponse).GetJob(); j.GetPaused() || j.GetReason() != "sender disabled" {
				t.Errorf("the resumed send job is %v", j)
			}
		}},
	})
}
