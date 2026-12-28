// SPDX-License-Identifier: Apache-2.0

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
	out := &v1.IngestSummary{SeriesTruncated: s.SeriesTruncated, RuleSet: s.RuleSet, Profile: s.Profile, ProfileVersion: s.ProfileVersion,
		Mpps: mppsSummaryMessage(s.MPPS)}
	for _, sc := range s.Series {
		out.Series = append(out.Series, &v1.IngestSeries{Label: sc.Label, Id: sc.ID, InstancesArchivedNow: sc.InstancesArchivedNow,
			InstancesInSeriesNow: sc.InstancesInSeriesNow, Bytes: sc.Bytes})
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

// GetStudyIngest answers every arrival of a study, each with what it
// brought: the read behind the study_settled event.
func (s receptionService) GetStudyIngest(ctx context.Context, req *v1.GetStudyIngestRequest) (*v1.GetStudyIngestResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceptionServiceGetStudyIngestProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if req.GetId() != "" {
		req = proto.CloneOf(req)
		if err := fillLabels(ctx, p, "id", &req.Id, &req.PatientLabel, &req.StudyLabel, nil, studyLevel...); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if err := tenant.ValidateLabel("patient", req.GetPatientLabel()); err != nil {
		return nil, c.failIn(d, st, fieldOf("patient_label", err))
	}
	if err := tenant.ValidateLabel("study", req.GetStudyLabel()); err != nil {
		return nil, c.failIn(d, st, fieldOf("study_label", err))
	}
	got, err := p.StudyIngest(ctx, req.GetPatientLabel(), req.GetStudyLabel())
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, label.Path{Patient: req.GetPatientLabel(), Study: req.GetStudyLabel()}, err))
	}
	c.done(d, st)
	// Settled counts every arrival, the ones past those listed too: a 51st
	// arrival still receiving keeps the study open.
	out := &v1.GetStudyIngestResponse{ArrivalsTruncated: got.Truncated, Settled: got.Unended == 0}
	for _, a := range got.Arrivals {
		r := a.Reception
		out.Arrivals = append(out.Arrivals, &v1.StudyArrival{
			Reception: r.ID, Receiver: r.Receiver, Arrival: int32(r.Arrival), FirstArrival: r.Arrival == 1, //nolint:gosec // G115: an arrival number, far below 2^31.
			Step: stepOf(r.State), Counts: receptionCountsMessage(r.Counts), StartTime: timestamp(r.Started), EndTime: timestamp(r.Ended),
			Failure: r.Failure, RetryOf: r.RetryOf, Summary: ingestSummaryMessage(a.Summary),
		})
	}
	return out, nil
}
