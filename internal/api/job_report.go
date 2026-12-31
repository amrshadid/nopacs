// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxReportStudies is the most studies a page of a report answers: each
// lists at most 1000 missing UIDs of at most 64 bytes, so 50 stay within
// the contract's 4 MB a page.
const maxReportStudies = 50

// retrieveJobMessage returns a retrieve job's own part as the contract
// writes it.
func retrieveJobMessage(rj tenant.RetrieveJob) *v1.RetrieveJob {
	return &v1.RetrieveJob{Node: rj.Node, Receiver: rj.Receiver, Method: methodMessage(rj.Method), Studies: rj.StudyCount(),
		VerifyInstances: rj.Verify, Reason: rj.Reason, AsReceived: rj.AsReceived, Dropped: rj.Dropped}
}

// retrieveStudyMessage returns one study's report as the contract writes
// it: archived UIDs and labels only.
func retrieveStudyMessage(s tenant.RetrieveStudy) *v1.RetrieveStudyReport {
	m := &v1.RetrieveStudyReport{
		Unit: int32(s.Unit), ArchivedStudyInstanceUid: s.ArchivedStudyUID, //nolint:gosec // G115: 0 to 999.
		State:    enumOf[v1.RetrieveStudyState](v1.RetrieveStudyState_value, "RETRIEVE_STUDY_STATE_", string(s.State)),
		Expected: s.Expected, NodeCompleted: s.NodeCompleted, NodeFailed: s.NodeFailed, NodeWarning: s.NodeWarning,
		NodeFailedUids: s.NodeFailedUIDs, NodeStatus: s.NodeStatus, Received: s.Received, Archived: s.Archived,
		Duplicate: s.Duplicate, Quarantined: s.Quarantined, Receptions: s.Receptions, PatientLabel: s.PatientLabel,
		StudyLabel: s.StudyLabel, MissingInstanceUids: s.Missing, MissingNotListed: s.MissingNotListed, Differs: s.Differs,
		Detail: s.Detail, Foreign: s.Foreign, Dropped: s.Dropped,
	}
	reasons := make([]tenant.QuarantineReason, 0, len(s.QuarantinedByReason))
	for r := range s.QuarantinedByReason {
		reasons = append(reasons, r)
	}
	slices.SortFunc(reasons, func(a, b tenant.QuarantineReason) int {
		if d := s.QuarantinedByReason[b] - s.QuarantinedByReason[a]; d != 0 {
			if d > 0 {
				return 1
			}
			return -1
		}
		if a < b {
			return -1
		}
		return 1
	})
	for _, r := range reasons {
		m.QuarantinedByReason = append(m.QuarantinedByReason, &v1.RetrieveQuarantineCount{
			Reason: enumOf[v1.QuarantineReason](v1.QuarantineReason_value, "QUARANTINE_REASON_", string(r)), Files: s.QuarantinedByReason[r]})
	}
	return m
}

// GetJobReport answers a page of a job's report: a retrieve job's studies.
func (s jobService) GetJobReport(ctx context.Context, req *v1.GetJobReportRequest) (*v1.GetJobReportResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.JobServiceGetJobReportProcedure)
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
	j, err := lookupJob(ctx, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if j.Kind == tenant.JobSend {
		return s.sendReport(ctx, d, st, p, j, req.GetTenant(), page)
	}
	if j.Kind != tenant.JobRetrieve {
		return nil, c.failIn(d, st, precondition("the job is of kind "+string(j.Kind)+", which keeps no report"))
	}
	rdb, ok := st.(tenant.Retrieves)
	if !ok {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's store keeps no retrieves"))
	}
	// A study's report lists at most 1000 missing UIDs, about 70 KB, so a
	// page of at most maxReportStudies stays within the contract's 4 MB.
	page.Limit = min(page.Limit, maxReportStudies)
	studyUIDs, next, err := rdb.ListRetrieveStudies(ctx, req.GetId(), page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	rj, err := rdb.RetrieveJob(ctx, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// Through a receiver that archives as received, a study's archived UIDs
	// are the node's originals, which a masked key is never answered, as
	// the catalog withholds such a study's identifiers.
	withhold := rj.AsReceived && d.Masked()
	rep := &v1.RetrieveReport{}
	for _, studyUID := range studyUIDs {
		m := retrieveStudyMessage(studyUID)
		if withhold {
			m.ArchivedStudyInstanceUid, m.MissingInstanceUids, m.Withheld = "", nil, true
		}
		rep.Studies = append(rep.Studies, m)
	}
	jm := c.newJobViews(d, p, req.GetTenant()).message(ctx, j)
	c.done(d, st)
	return &v1.GetJobReportResponse{Job: jm, Report: &v1.GetJobReportResponse_Retrieve{Retrieve: rep}, NextPageToken: next}, nil
}

// retrieveView adds a retrieve job's own part to its message, read from
// the store; a store that cannot answer leaves the kind's part empty.
func retrieveView(ctx context.Context, p tenant.Pipeline, j tenant.Job, m *v1.Job, now time.Time) {
	m.Kind = &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Receiver: j.Receiver}}
	if rdb, ok := p.(tenant.Retrieves); ok {
		if rj, err := rdb.RetrieveJob(ctx, j.ID); err == nil {
			m.Kind = &v1.Job_Retrieve{Retrieve: retrieveJobMessage(rj)}
		}
		retrieveHeld(ctx, rdb, j, m, now)
	}
}

// retrieveHeld says in m, the message of the retrieve job j, that its node
// holds the studies not yet begun, when it does, and until when. Both are
// computed at each read from the node as it is stored and never kept: a
// window changed or removed shows at once, and nothing is left behind once
// the wait is over.
func retrieveHeld(ctx context.Context, rdb tenant.Retrieves, j tenant.Job, m *v1.Job, now time.Time) {
	if j.State.Ended() {
		return
	}
	if hold, err := rdb.RetrieveHold(ctx, j.ID, now); err == nil && hold.Held() {
		m.Reason, m.GetRetrieve().WaitsUntil = hold.Reason, timestamp(hold.Until)
	}
}

// sendReport answers a page of a send job's report: the revision each
// replaced instance it sent was sent as. A masked key is never answered an
// instance's UID, since the report names no place to judge whether the
// tenant archived the instance as received.
func (s jobService) sendReport(ctx context.Context, d access.Decision, st tenant.Store, p tenant.Pipeline, j tenant.Job, name string, page master.Page) (*v1.GetJobReportResponse, error) {
	c := s.c
	rdb, ok := st.(tenant.JobRevisions)
	if !ok {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's store keeps no job revisions"))
	}
	items, next, err := rdb.ListJobRevisions(ctx, j.ID, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	rep := &v1.SendReport{Revisions: make([]*v1.SentRevision, 0, len(items))}
	for _, it := range items {
		m := &v1.SentRevision{SopInstanceUid: it.SOPInstanceUID, Revision: int32(it.Revision)} //nolint:gosec // G115: a revision is a small count.
		if d.Masked() {
			m.SopInstanceUid, m.Withheld = "", true
		}
		rep.Revisions = append(rep.Revisions, m)
	}
	jm := c.newJobViews(d, p, name).message(ctx, j)
	c.done(d, st)
	return &v1.GetJobReportResponse{Job: jm, Report: &v1.GetJobReportResponse_Send{Send: rep}, NextPageToken: next}, nil
}
