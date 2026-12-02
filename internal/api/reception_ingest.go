package api

import (
	"context"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ingestSummaryMessage returns what a reception brought as the contract
// writes it. It holds labels, codes and counts only, so a masked key is
// answered the same as any reader.
func ingestSummaryMessage(s tenant.IngestSummary) *v1.IngestSummary {
	out := &v1.IngestSummary{ScansTruncated: s.ScansTruncated, RuleSet: s.RuleSet, Profile: s.Profile, ProfileVersion: s.ProfileVersion,
		Mpps: mppsSummaryMessage(s.MPPS)}
	for _, sc := range s.Scans {
		out.Scans = append(out.Scans, &v1.IngestScan{Label: sc.Label, InstancesArchivedNow: sc.InstancesArchivedNow,
			InstancesInScanNow: sc.InstancesInScanNow, Bytes: sc.Bytes})
	}
	for _, q := range s.Quarantined {
		out.Quarantined = append(out.Quarantined, &v1.IngestQuarantine{Code: reasons[q.Code], Files: q.Files})
	}
	return out
}

// receptionCountsMessage returns a reception's counts as the contract
// writes them.
func receptionCountsMessage(c tenant.ReceptionCounts) *v1.ReceptionCounts {
	return &v1.ReceptionCounts{
		FilesReceived: c.FilesReceived, BytesReceived: c.BytesReceived, FilesArchived: c.FilesArchived,
		BytesArchived: c.BytesArchived, FilesDuplicate: c.FilesDuplicate, BytesDuplicate: c.BytesDuplicate,
		FilesQuarantined: c.FilesQuarantined, BytesQuarantined: c.BytesQuarantined, FilesReleased: c.FilesReleased,
	}
}

// GetSessionIngest answers every arrival of a session, each with what it
// brought: the read behind the session_settled event.
func (s receptionService) GetSessionIngest(ctx context.Context, req *v1.GetSessionIngestRequest) (*v1.GetSessionIngestResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceptionServiceGetSessionIngestProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if req.GetId() != "" {
		req = proto.CloneOf(req)
		if err := fillLabels(ctx, p, "id", &req.Id, &req.SubjectLabel, &req.SessionLabel, nil, sessionLevel...); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if err := tenant.ValidateLabel("subject", req.GetSubjectLabel()); err != nil {
		return nil, c.failIn(d, st, fieldOf("subject_label", err))
	}
	if err := tenant.ValidateLabel("session", req.GetSessionLabel()); err != nil {
		return nil, c.failIn(d, st, fieldOf("session_label", err))
	}
	got, err := p.SessionIngest(ctx, req.GetSubjectLabel(), req.GetSessionLabel())
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, label.Path{Subject: req.GetSubjectLabel(), Session: req.GetSessionLabel()}, err))
	}
	c.done(d, st)
	out := &v1.GetSessionIngestResponse{ArrivalsTruncated: got.Truncated, Settled: true}
	for _, a := range got.Arrivals {
		r := a.Reception
		if !r.State.Ended() {
			out.Settled = false
		}
		out.Arrivals = append(out.Arrivals, &v1.SessionArrival{
			Reception: r.ID, Receiver: r.Receiver, Arrival: int32(r.Arrival), FirstArrival: r.Arrival == 1, //nolint:gosec // G115: an arrival number, far below 2^31.
			Step: stepOf(r.State), Counts: receptionCountsMessage(r.Counts), StartTime: timestamp(r.Started), EndTime: timestamp(r.Ended),
			Failure: r.Failure, RetryOf: r.RetryOf, Summary: ingestSummaryMessage(a.Summary),
		})
	}
	return out, nil
}
