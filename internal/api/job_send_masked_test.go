// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// sendBatchCall is a batch send of lab1.
func sendBatchCall(b *v1.SendBatchJob) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_SendBatch{SendBatch: b}})
	}
}

// setSettingCall is a call of SetSetting of a tenant's value.
func setSettingCall(tenantName, name, value string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: tenantScope(tenantName), Value: value}})
	}
}

// TestMaskedKeySendsOnlyToListedSenders guards the senders a masked key may
// send to: with mask.send-to empty, the default, every send job and batch
// send of a masked key is refused as choosing a destination, recorded in
// the installation's log with the mark, the sender and the mask's detail;
// with a sender listed, the key's send job, batch send by targets and batch
// send by a search to it are made and audited in the tenant's log with the
// same details, while a sender not listed stays refused; a listed sender
// marked allow-identified is refused, since it would send what was archived
// as received; a masked key's batch by a search finds nothing archived as
// received while the tenant's mask is off, and what the mask shows once it
// is on; a listed name the tenant does not hold is refused as for any
// caller; a masked key, even the tenant's admin, may neither set
// nor unset mask.send-to; and a plain operator sends to any sender.
func TestMaskedKeySendsOnlyToListedSenders(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	patient := d.study.GetPatientLabel()
	one := func(sender string) func(clients) outcome { return createJob(target(sender, patient)) }
	byTargets := func(sender string) func(clients) outcome {
		return sendBatchCall(&v1.SendBatchJob{Sender: sender, Targets: []*v1.SendTarget{{PatientLabel: patient}}})
	}
	bySearch := func(sender string) func(clients) outcome {
		return sendBatchCall(&v1.SendBatchJob{Sender: sender, Query: `Modality == "MR"`})
	}
	refused := func(sender string) *wantAudit {
		return &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", reason: "where archived data goes",
			details: map[string]string{access.DetailMasked: "true", access.DetailMask: access.MaskSendTo, "sender": sender}}
	}
	made := func(sender string) *wantAudit {
		return &wantAudit{log: "lab1", outcome: master.OutcomeDone,
			details: map[string]string{access.DetailMasked: "true", access.DetailMask: access.MaskSendTo, "sender": sender}}
	}
	var cases []tcase
	for name, c := range map[string]func(string) func(clients) outcome{"a send job": one, "a batch by targets": byTargets, "a batch by a search": bySearch} {
		cases = append(cases, tcase{name: name + " with nothing listed", as: masked, call: c("pacs"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination, audit: refused("pacs")})
	}
	f.run(t, cases)
	f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "spare")
	cases = nil
	for name, c := range map[string]func(string) func(clients) outcome{"a send job": one, "a batch by targets": byTargets, "a batch by a search": bySearch} {
		cases = append(cases, tcase{name: name + " to a sender not listed", as: masked, call: c("pacs"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination, audit: refused("pacs")})
		if name != "a batch by a search" {
			cases = append(cases, tcase{name: name + " to the listed sender", as: masked, call: c("spare"), audit: made("spare")})
		}
	}
	cases = append(cases, tcase{name: "a batch by a search, the mask off", as: masked, call: bySearch("spare"),
		code: connect.CodeNotFound, msg: "matches no row"})
	f.run(t, cases)
	f.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	f.run(t, []tcase{
		{name: "a batch by a search, the mask on", as: masked, call: bySearch("spare"), audit: made("spare")},
		{name: "a batch by a search of a field the mask hides", as: masked, call: sendBatchCall(&v1.SendBatchJob{Sender: "spare", Query: `PatientName prefix "A"`}),
			code: connect.CodePermissionDenied, msg: "may not be searched by this key"},
	})
	f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "spare,ghost")
	f.run(t, []tcase{
		{name: "a listed sender the tenant does not hold", as: masked, call: one("ghost"), code: connect.CodeFailedPrecondition, msg: "no sender named ghost"},
		{name: "a masked admin sets the list", as: maskedAdmin, call: setSettingCall("lab1", settings.MaskSendTo, "spare,pacs"),
			code: connect.CodePermissionDenied, msg: "decided by a person"},
		{name: "a masked admin empties the list", as: maskedAdmin, call: func(c clients) outcome {
			return call(c.settings.UnsetSetting, &v1.UnsetSettingRequest{Name: settings.MaskSendTo, Scope: tenantScope("lab1")})
		}, code: connect.CodePermissionDenied, msg: "decided by a person"},
		{name: "a plain operator sends where it chooses", as: d.operator, call: one("pacs")},
	})
	mustCall[*v1.UpdateSenderResponse](t, "mark spare", updateSender(marked("spare"), "allow_identified")(f.as(local)))
	f.run(t, []tcase{
		{name: "a listed sender marked allow-identified", as: masked, call: one("spare"),
			code: connect.CodePermissionDenied, msg: "allow-identified", audit: &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1",
				details: map[string]string{access.DetailMasked: "true", access.DetailMask: access.MaskSendTo, "sender": "spare"}}},
		{name: "a batch to a listed sender marked allow-identified", as: masked, call: byTargets("spare"),
			code: connect.CodePermissionDenied, msg: "allow-identified"},
	})
}

// jobAnswers returns what a masked operator of lab1 is answered of its own
// send jobs to a sender lab1 lists for it (made with the rig on its first
// call): the answers of a send job of each patient, of a batch send by a
// search the mask lets it name and of one it does not, and of reading
// those jobs back (GetJob, ListJobs, ListJobFailures, GetJobReport).
func (r *maskRig) jobAnswers(t *testing.T) []answer {
	t.Helper()
	r.sendOnce.Do(func() {
		r.f.setSetting(installation(), settings.SenderDestinations, testDestinations)
		(&senderFixture{r.f}).addedSenders(t, dimseTo("research", "pacs.lab.example", 104))
		r.f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "research")
		r.sender, _ = r.f.maskedKey(r.f.onTenant("lab1", master.RoleOperator))
	})
	var out []answer
	jobs := r.f.as(r.sender).jobs
	var ids []string
	add := func(from string, o outcome) {
		if o.err != nil {
			out = append(out, answer{from, o.err.Error()})
			return
		}
		out = append(out, answer{from, fmt.Sprint(o.res)})
		if res, ok := o.res.(*v1.CreateJobResponse); ok {
			for _, j := range append(res.GetJobs(), res.GetJob()) {
				ids = append(ids, j.GetId())
			}
		}
	}
	for _, s := range r.studies(t, r.f.lab1Reader) {
		add("CreateJob send", createJob(target("research", s.GetPatientLabel(), s.GetLabel()))(r.f.as(r.sender)))
	}
	add("CreateJob batch search", sendBatchCall(&v1.SendBatchJob{Sender: "research", Query: `Modality == "MR"`, Level: "study"})(r.f.as(r.sender)))
	add("CreateJob batch hidden field", sendBatchCall(&v1.SendBatchJob{Sender: "research", Query: `PatientName prefix "Quo"`})(r.f.as(r.sender)))
	if len(ids) < 2 {
		t.Fatalf("the masked key made %d send jobs, so their answers prove nothing: %v", len(ids), out)
	}
	add("ListJobs", call(jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"}))
	for _, id := range ids {
		add("GetJob", call(jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: id}))
		add("ListJobFailures", call(jobs.ListJobFailures, &v1.ListJobFailuresRequest{Tenant: "lab1", Id: id, IncludeWarnings: true}))
		add("GetJobReport", call(jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: "lab1", Id: id}))
	}
	return out
}

// TestMaskedKeyRetriesAndResumesOnlyToAllowedSenders guards the senders a
// masked key's retry or resume of a send job may send to, as its new send
// job may: a paused job to a sender listed in mask.send-to and unmarked
// goes on, a person's as its own; a sender taken off the list since the job
// was made is refused as choosing a destination, and a listed sender marked
// allow-identified since is refused for its mark, each recorded refused in
// the installation's log with the mask's details, the job staying paused; a
// masked reader resumes nothing; a job of a kind that does not pause is
// refused for its kind; a job a masked key makes is kept as the masked
// key's; and a plain operator retries and resumes such a job, its retry kept
// as the masked key's, so the server still judges it as it sends.
func TestMaskedKeyRetriesAndResumesOnlyToAllowedSenders(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	patient := d.study.GetPatientLabel()
	// spare is disabled, so the jobs to it wait queued and send nothing.
	f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "spare")
	maskedJob := func() string {
		return mustCall[*v1.CreateJobResponse](t, "a masked key's job", createJob(target("spare", patient))(f.as(masked))).GetJob().GetId()
	}
	toRetry, toResume := maskedJob(), maskedJob()
	p := f.pipelineOf("lab1")
	if j, err := p.Job(ctx, toRetry); err != nil || !j.Masked {
		t.Fatalf("a masked key's job made through the API reads %+v, %v; want it the masked key's", j, err)
	}
	plain := d.makeJob(t, "pacs", patient)
	if j, err := p.Job(ctx, plain.GetId()); err != nil || j.Masked {
		t.Fatalf("a person's job reads %+v, %v; want it no masked key's", j, err)
	}
	mustCall[*v1.CancelJobResponse](t, "cancel", cancelJob(toRetry)(f.as(d.operator)))
	mustCall[*v1.PauseJobResponse](t, "pause", pauseCall(toResume)(f.as(d.operator)))
	persons := d.makeJob(t, "spare", patient).GetId()
	mustCall[*v1.PauseJobResponse](t, "pause a person's job", pauseCall(persons)(f.as(d.operator)))
	scrub := mustCall[*v1.CreateJobResponse](t, "a scrub", call(f.as(local).jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
		Kind: &v1.CreateJobRequest_Scrub{Scrub: &v1.ScrubJob{}}})).GetJob().GetId()
	goesOn := func(t *testing.T, o outcome) {
		if j := o.res.(*v1.ResumeJobResponse).GetJob(); j.GetPaused() {
			t.Errorf("the resumed job is %v", j)
		}
	}
	refusedAs := func(reason, id string) *wantAudit {
		return &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", reason: reason, object: id,
			details: map[string]string{access.DetailMasked: "true", access.DetailMask: access.MaskSendTo, "sender": "spare"}}
	}
	f.run(t, []tcase{
		{name: "a masked reader resumes", as: maskedReader, call: resumeCall(toResume), code: connect.CodePermissionDenied},
		{name: "a resume to a sender listed and unmarked", as: masked, call: resumeCall(toResume),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: toResume, details: map[string]string{access.DetailMasked: "true"}}, check: goesOn},
		{name: "a resume of a person's job to it", as: masked, call: resumeCall(persons), check: goesOn},
		{name: "a resume of a person's job to another sender", as: masked, call: resumeCall(plain.GetId()),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination},
		{name: "a resume of a job that does not pause", as: masked, call: resumeCall(scrub), code: connect.CodeFailedPrecondition, msg: "only a send job or a batch delete job pauses"},
	})
	mustCall[*v1.PauseJobResponse](t, "pause again", pauseCall(toResume)(f.as(masked)))
	f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "pacs")
	f.run(t, []tcase{
		{name: "a retry to a sender taken off the list", as: masked, call: retryJob(toRetry),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination, audit: refusedAs("where archived data goes", toRetry)},
		{name: "a resume to a sender taken off the list", as: masked, call: resumeCall(toResume),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination, audit: refusedAs("where archived data goes", toResume)},
	})
	f.setSetting(tenantScope("lab1"), settings.MaskSendTo, "spare")
	mustCall[*v1.UpdateSenderResponse](t, "mark spare", updateSender(marked("spare"), "allow_identified")(f.as(local)))
	f.run(t, []tcase{
		{name: "a retry to a listed sender marked since", as: masked, call: retryJob(toRetry),
			code: connect.CodePermissionDenied, msg: "allow-identified", audit: refusedAs("", toRetry)},
		{name: "a resume to a listed sender marked since", as: masked, call: resumeCall(toResume),
			code: connect.CodePermissionDenied, msg: "allow-identified", audit: refusedAs("", toResume)},
		{name: "the job refused a resume", as: d.operator, call: getJob(toResume), check: func(t *testing.T, o outcome) {
			if !o.res.(*v1.GetJobResponse).GetJob().GetPaused() {
				t.Error("a job whose resume was refused is no longer paused")
			}
		}},
		{name: "a plain operator resumes it", as: d.operator, call: resumeCall(toResume)},
	})
	retried := mustCall[*v1.RetryJobResponse](t, "a plain operator retries it", retryJob(toRetry)(f.as(d.operator))).GetRetry().GetId()
	if j, err := p.Job(ctx, retried); err != nil || !j.Masked {
		t.Errorf("a plain operator's retry of a masked key's job reads %+v, %v; want it the masked key's still", j, err)
	}
}
