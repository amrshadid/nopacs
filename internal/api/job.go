// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageNoJob answers a job id the tenant does not have.
const messageNoJob = "the tenant has no job with this id"

// jobService is JobService: a tenant's jobs, which the store keeps and the
// server's sending carries out; a person makes one, reads it, cancels it
// and retries what it did not send.
type jobService struct{ c *core }

var _ nopacsv1connect.JobServiceHandler = jobService{}

// lookupJob reads a job, answering one the tenant does not have as NotFound
// with the contract's message.
func lookupJob(ctx context.Context, p tenant.Pipeline, id string) (tenant.Job, error) {
	j, err := p.Job(ctx, id)
	if fault.KindOf(err) == fault.NotFound {
		return j, fault.Wrap(fault.NotFound, err, messageNoJob)
	}
	return j, err
}

// jobViews turns jobs into the contract's messages, adding to a job in
// progress why it is not moving when its sender is disabled or down: the
// store does not know the server's view of a sender, so the phrase is
// added here, read once for each sender the jobs name. A sender that is
// gone, or cannot be read, adds nothing.
type jobViews struct {
	c          *core
	p          tenant.Pipeline
	tenantName string
	held       map[string]string
	// quota is the phrase of an import held back by the tenant's storage
	// quota, read once (quotaRead) for the jobs of one answer.
	quota     string
	quotaRead bool
	// masked says the answer is a masked key's; withheld, read once
	// (withheldRead) for the jobs of one answer, whether the tenant's
	// totals are withheld from it (countsWithheld).
	masked, withheld, withheldRead bool
}

// newJobViews returns the views of the jobs of the tenant named tenantName,
// whose pipeline is p, for the caller of d.
func (c *core) newJobViews(d access.Decision, p tenant.Pipeline, tenantName string) *jobViews {
	return &jobViews{c: c, p: p, tenantName: tenantName, held: map[string]string{}, masked: d.Masked()}
}

// message returns j as the contract writes it, its counts withheld from a
// masked key when they may count what it may not read (withholdJobCounts).
func (v *jobViews) message(ctx context.Context, j tenant.Job) *v1.Job {
	m := v.view(ctx, j)
	if v.masked && !jobCountsReadable(j) {
		if !v.withheldRead {
			v.withheld, v.withheldRead = v.c.countsWithheld(ctx, v.p), true
		}
		if v.withheld {
			withholdJobCounts(m)
		}
	}
	return m
}

// view returns j as the contract writes it, with what its kind's own rows
// add.
func (v *jobViews) view(ctx context.Context, j tenant.Job) *v1.Job {
	if j.Kind == tenant.JobDispose {
		m := jobMessage(j, "")
		if dp, ok := v.p.(tenant.Disposal); ok {
			if dj, err := dp.DisposeJob(ctx, j.ID); err == nil {
				m.Kind = &v1.Job_Dispose{Dispose: disposeJobMessage(dj)}
			}
		}
		return m
	}
	if j.Kind == tenant.JobDeleteBatch {
		m := jobMessage(j, "")
		if db, ok := v.p.(tenant.DeleteBatches); ok {
			if bj, err := db.DeleteBatchJob(ctx, j.ID); err == nil {
				m.Kind = &v1.Job_DeleteBatch{DeleteBatch: &v1.DeleteBatchJob{Reason: bj.Reason, Targets: bj.Targets}}
				m.Paused = bj.Paused && !j.State.Ended()
			}
		}
		return m
	}
	if j.Kind == tenant.JobSearchBackfill {
		m := jobMessage(j, "")
		if sb, ok := v.p.(tenant.SearchBackfills); ok {
			if bj, err := sb.SearchBackfillJob(ctx, j.ID); err == nil {
				m.Kind = &v1.Job_SearchBackfill{SearchBackfill: &v1.SearchBackfillJob{Fields: bj.Fields, SeriesSkipped: bj.Skipped}}
			}
		}
		return m
	}
	if j.Kind == tenant.JobTopicsBatch {
		m := jobMessage(j, "")
		if tb, ok := v.p.(tenant.TopicBatches); ok {
			if tj, err := tb.TopicsBatchJob(ctx, j.ID); err == nil {
				m.Kind = &v1.Job_TopicsBatch{TopicsBatch: topicsBatchJobMessage(tj)}
			}
		}
		return m
	}
	if j.Kind == tenant.JobDeidCoverage {
		m := jobMessage(j, "")
		if cj, err := v.p.DeidCoverageJob(ctx, j.ID); err == nil {
			m.Kind = &v1.Job_DeidCoverage{DeidCoverage: &v1.DeidCoverageJob{SeriesSkipped: cj.Skipped, InstancesRead: cj.Instances, InstancesRecorded: cj.Recorded}}
		}
		return m
	}
	if j.Kind.IsQR() {
		m := jobMessage(j, "")
		if qj, err := v.p.QRJob(ctx, j.ID); err == nil {
			if j.Kind == tenant.JobQRMove {
				m.Kind = &v1.Job_QrMove{QrMove: qrJobMessage(qj)}
			} else {
				m.Kind = &v1.Job_QrGet{QrGet: qrJobMessage(qj)}
			}
		}
		return m
	}
	if j.Kind == tenant.JobRetrieve {
		m := jobMessage(j, "")
		retrieveView(ctx, v.p, j, m, v.c.now())
		return m
	}
	if j.Kind == tenant.JobReplicate {
		return jobMessage(j, replicaHeld(ctx, v.p, j))
	}
	if j.Kind == tenant.JobImport && !j.State.Ended() && j.Reason == "" {
		// An import waits while its tenant is at its storage quota: its
		// files are refused for now and its units look again later. Read
		// once for the jobs of one answer.
		if !v.quotaRead {
			v.quota, v.quotaRead = v.c.quotaHeld(ctx, v.p), true
		}
		return jobMessage(j, v.quota)
	}
	if j.State.Ended() || j.Reason != "" || j.Sender == "" {
		return jobMessage(j, "")
	}
	phrase, seen := v.held[j.Sender]
	if !seen {
		if s, err := v.p.Sender(ctx, j.Sender); err == nil {
			switch {
			case !s.Enabled:
				phrase = reasonSenderDisabled
			case v.c.senders.SenderHealth(v.tenantName, s).State == tenant.SenderDown:
				phrase = reasonSenderDown
			}
		}
		v.held[j.Sender] = phrase
	}
	return jobMessage(j, phrase)
}

// CreateJob makes a send job of a patient, a study or a series, by labels,
// to a sender the tenant has; or a deid job of a patient, a study, a series
// or the whole tenant. The server makes its id.
func (s jobService) CreateJob(ctx context.Context, req *v1.CreateJobRequest) (*v1.CreateJobResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateJob)
}

// serveCreateJob serves CreateJob once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s jobService) serveCreateJob(ctx context.Context, req *v1.CreateJobRequest) (*v1.CreateJobResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.JobServiceCreateJobProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), createJobDetails(req))
	if err != nil {
		return nil, err
	}
	// Who the caller is decides first, so a masked key is refused, and
	// recorded, the same whatever else the request holds.
	var masked map[string]string
	if sender, sends := sendsTo(req); sends {
		if masked, err = c.maskedSend(ctx, d, p, st, sender); err != nil {
			// A refusal goes to the installation's log, as the check's own
			// do: a refused caller causes no write in a tenant's database.
			facts := access.Facts{TenantName: req.GetTenant(), Details: withDetails(createJobDetails(req), masked)}
			return nil, c.failWith(d, refusalSink(err, st), facts, err)
		}
	}
	// A request that only validates makes nothing, so it neither claims an
	// idempotency key nor is answered by one; only a deid job has a preview.
	if req.GetValidateOnly() {
		if req.GetDeid() == nil {
			return nil, c.failIn(d, st, invalid("validate_only", "is for a deid job only: no other kind has a preview"))
		}
		return s.createDeidJob(ctx, d, p, st, req)
	}
	// A request sent again with its id is answered the job the first made,
	// whatever its kind.
	if d, err = c.withIdempotencyKey(d, req, req.GetIdempotencyKey()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if first, err := c.repeatOf(ctx, d, st, req); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" && req.GetSendBatch() != nil {
		out, err := s.repeatedBatch(ctx, d, p, req.GetTenant(), first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return out, nil
	} else if first != "" {
		out, err := lookupJob(ctx, p, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateJobResponse{Job: hideImportPaths(d, c.newJobViews(d, p, req.GetTenant()).message(ctx, out))}, nil
	}
	if req.GetImportJob() != nil {
		return s.createImportJob(ctx, d, p, st, req)
	}
	if req.GetRebuild() != nil {
		return s.createRebuildJob(ctx, d, p, st, req)
	}
	if req.GetDeid() != nil {
		return s.createDeidJob(ctx, d, p, st, req)
	}
	if req.GetScrub() != nil {
		return s.createScrubJob(ctx, d, p, st, req)
	}
	if req.GetSendBatch() != nil {
		return s.createSendBatch(ctx, d, p, st, req, masked)
	}
	send := req.GetSend()
	if send == nil {
		return nil, c.failIn(d, st, invalid("send", "is required: the kind of the job, send or deid"))
	}
	if send.GetReception() != "" || send.GetReceiver() != "" {
		return nil, c.failIn(d, st, invalid("send.reception", "and send.receiver are set by the server for a forward, and are empty here"))
	}
	if err := senderName("send.sender", send.GetSender()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	target, err := byID(ctx, p, "send.id", send.GetId(), labelsOf(send.GetPatientLabel(), send.GetStudyLabel(), send.GetSeriesLabel()), anyLevel...)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	nj := tenant.NewJob{
		ID: id, Sender: send.GetSender(), Created: c.now(),
		Target: tenant.JobTarget{PatientLabel: target.Patient, StudyLabel: target.Study, SeriesLabel: target.Series},
	}
	if err := nj.Target.Validate(); err != nil {
		return nil, c.failIn(d, st, fieldOf("send", err))
	}
	if err := nj.Validate(); err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Object: id}
	if masked != nil {
		facts.Details = withDetails(createJobDetails(req), masked)
	}
	out, err := p.CreateJob(ctx, nj, changeEntry(d, facts), c.roleGuard(d, master.RoleOperator))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.sendersChanged(req.GetTenant())
	return &v1.CreateJobResponse{Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, out)}, nil
}

// GetJob answers one job, with its counts now.
func (s jobService) GetJob(ctx context.Context, req *v1.GetJobRequest) (*v1.GetJobResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.JobServiceGetJobProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := serverID("id", req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := noJobFor(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := lookupJob(ctx, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	var tallies []tenant.JobTally
	if out.Kind == tenant.JobDeid || out.Kind == tenant.JobScrub || out.Kind == tenant.JobRebuild || out.Kind == tenant.JobRepair ||
		out.Kind == tenant.JobDeleteBatch {
		if tallies, err = p.JobTallies(ctx, out.ID); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	m := hideImportPaths(d, c.newJobViews(d, p, req.GetTenant()).message(ctx, out))
	if err := s.withImportMap(ctx, d, p, out, m); err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	for _, t := range tallies {
		m.Tallies = append(m.Tallies, &v1.JobTally{Key: t.Key, Count: t.Count})
	}
	if m.GetCounts().GetCountsWithheld() {
		// The tallies count the same work as the counts withheld.
		withholdJobCounts(m)
	}
	return &v1.GetJobResponse{Job: m}, nil
}

// jobFilter returns the filter a listing asks for, checked.
func jobFilter(r *v1.ListJobsRequest) (tenant.JobFilter, error) {
	f := tenant.JobFilter{Sender: r.GetSender(), InProgress: r.GetInProgress()}
	if f.Sender != "" {
		if err := senderName("sender", f.Sender); err != nil {
			return f, err
		}
	}
	if len(r.GetStates()) > maxStateFilter {
		return f, invalid("states", "names at most 16 states")
	}
	for _, s := range r.GetStates() {
		js, ok := jobStateOf(s)
		if !ok {
			return f, invalid("states", "names only states the contract defines, never JOB_STATE_UNSPECIFIED")
		}
		f.States = append(f.States, js)
	}
	var err error
	if f.Since, err = filterTime("start_time", r.GetStartTime()); err != nil {
		return f, err
	}
	if f.Until, err = filterTime("end_time", r.GetEndTime()); err != nil {
		return f, err
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return f, invalid("end_time", "is after start_time")
	}
	return f, f.Validate()
}

// ListJobs answers a page of a tenant's jobs, newest first, filtered by
// state, sender and time.
func (s jobService) ListJobs(ctx context.Context, req *v1.ListJobsRequest) (*v1.ListJobsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.JobServiceListJobsProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), jobFilterDetails(req))
	if err != nil {
		return nil, err
	}
	filter, err := jobFilter(req)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A job a masked key may not see is left out by the store itself, so a
	// page is full and its token leads to jobs the key may read.
	filter.HideUnmaskedTopicsBatch = d.Masked()
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListJobs(ctx, filter, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	views := c.newJobViews(d, p, req.GetTenant())
	out := &v1.ListJobsResponse{Jobs: make([]*v1.Job, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Jobs = append(out.Jobs, hideImportPaths(d, views.message(ctx, it)))
	}
	return out, nil
}

// CancelJob ends a queued or running job as canceled; a job canceled
// already is answered as it stands.
func (s jobService) CancelJob(ctx context.Context, req *v1.CancelJobRequest) (*v1.CancelJobResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.JobServiceCancelJobProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := serverID("id", req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := noJobFor(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.CancelJob(ctx, req.GetId(), c.now(), changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleOperator))
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoJob)
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.sendersChanged(req.GetTenant())
	if out.Kind == tenant.JobRebuild {
		// A replace canceled no longer holds the tenant's receivers: they
		// are told at once, not at the supervisor's next round.
		c.receiversChanged(req.GetTenant())
	}
	return &v1.CancelJobResponse{Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, out)}, nil
}

// RetryJob makes a new job of what an ended job did not send; a job
// retried already is answered as it stands, with the job made then.
func (s jobService) RetryJob(ctx context.Context, req *v1.RetryJobRequest) (*v1.RetryJobResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.JobServiceRetryJobProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := serverID("id", req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := noJobFor(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// An import job's retry reads the file system and the receiver as a
	// new import job does, so it has its own path. A masked key's retry of
	// a send job chooses where data goes again, so it is judged as a new
	// send job is.
	j, jerr := p.Job(ctx, req.GetId())
	if readFailsClosed(d.Masked(), jerr) {
		if fault.KindOf(jerr) == fault.NotFound {
			jerr = fault.Wrap(fault.NotFound, jerr, messageNoJob)
		}
		return nil, c.failIn(d, st, jerr)
	}
	if jerr == nil && j.Kind == tenant.JobImport {
		return s.retryImportJob(ctx, d, p, st, req)
	} else if jerr == nil {
		if err := c.refuseMaskedSendOf(ctx, d, p, st, req.GetTenant(), j); err != nil {
			return nil, err
		}
	}
	newID := c.newID()
	if master.ValidateID("job id", newID) != nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	ended, retry, err := p.RetryJob(ctx, req.GetId(), newID, c.now(), changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleOperator))
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoJob)
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.sendersChanged(req.GetTenant())
	views := c.newJobViews(d, p, req.GetTenant())
	return &v1.RetryJobResponse{Job: views.message(ctx, ended), Retry: views.message(ctx, retry)}, nil
}

// ListJobFailures answers a page of the instances a job refused and, with
// include_warnings, those sent with a warning.
func (s jobService) ListJobFailures(ctx context.Context, req *v1.ListJobFailuresRequest) (*v1.ListJobFailuresResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.JobServiceListJobFailuresProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := serverID("id", req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := noJobFor(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListJobFailures(ctx, req.GetId(), req.GetIncludeWarnings(), page)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoJob)
	}
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListJobFailuresResponse{Failures: make([]*v1.JobFailure, 0, len(items)), NextPageToken: next}
	w := withholderFor(ctx, d, p)
	for _, it := range items {
		out.Failures = append(out.Failures, w.jobFailure(it))
	}
	return out, nil
}

// readFailsClosed reports whether a failed read of the job a retry names ends
// the retry. A masked key's retry is judged by the job's kind and sender, so a
// read that failed leaves nothing to judge by and the retry is refused; any
// other caller's retry goes on to the port, which answers a missing job itself.
func readFailsClosed(masked bool, err error) bool {
	return masked && err != nil
}
