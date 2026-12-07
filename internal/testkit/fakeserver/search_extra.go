// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
)

// extraFillJob makes the queued search backfill job an add or a removal of an
// extra attribute starts, with a few series to read.
func (s *Server) extraFillJob(tenant, keyword string) *v1.Job {
	j := &v1.Job{Id: s.newJobID(tenant), Kind: &v1.Job_SearchBackfill{SearchBackfill: &v1.SearchBackfillJob{Fields: []string{keyword}}},
		State: v1.JobState_JOB_STATE_QUEUED, Counts: &v1.JobCounts{Series: 4, Instances: 4, Listed: true},
		CreateTime: timestamppb.New(s.now()), StateTime: timestamppb.New(s.now())}
	s.arch.jobs[key(tenant, j.GetId())] = j
	return j
}

// searchBackfillRunning says a search backfill job of the tenant has not
// ended.
func (s *Server) searchBackfillRunning(tenant string) bool {
	for _, k := range forTenant(s.arch.jobs, tenant) {
		if j := s.arch.jobs[k]; j.GetSearchBackfill() != nil && !jobEnded(j.GetState()) {
			return true
		}
	}
	return false
}

// AddSearchAttribute checks the attribute as the server does (a public
// attribute of the data dictionary the search tables do not hold), adds it
// building to the attributes ListSearchAttributes answers, and makes its fill
// job.
func (h searchHandler) AddSearchAttribute(_ context.Context, req *v1.AddSearchAttributeRequest) (*v1.AddSearchAttributeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	x, err := search.CheckExtra(req.GetAttribute())
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, err.Error())
	}
	for _, a := range s.srch.attributes {
		if a.GetField() == x.Keyword {
			return nil, fault.New(fault.Conflict, x.Keyword+" is an extra search attribute of the tenant already")
		}
	}
	if s.searchBackfillRunning(req.GetTenant()) {
		return nil, fault.New(fault.Precondition, "the tenant has a search backfill job not ended; one runs at a time")
	}
	a := &v1.SearchAttribute{Field: x.Keyword, Kind: x.Kind, Multi: true, Extra: true, State: search.ExtraBuilding,
		Description: "An attribute the tenant added to its search.", Example: "VALUE"}
	s.srch.attributes = append(s.srch.attributes, a)
	j := s.extraFillJob(req.GetTenant(), x.Keyword)
	return &v1.AddSearchAttributeResponse{Attribute: proto.Clone(a).(*v1.SearchAttribute), Job: proto.Clone(j).(*v1.Job)}, nil
}

// RemoveSearchAttribute makes an extra attribute removing and makes the job
// that deletes it; an attribute that is not an extra one is not found.
func (h searchHandler) RemoveSearchAttribute(_ context.Context, req *v1.RemoveSearchAttributeRequest) (*v1.RemoveSearchAttributeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	for _, a := range s.srch.attributes {
		if a.GetField() != req.GetAttribute() || !a.GetExtra() {
			continue
		}
		if s.searchBackfillRunning(req.GetTenant()) {
			return nil, fault.New(fault.Precondition, "the tenant has a search backfill job not ended; one runs at a time")
		}
		a.State, a.Ready = search.ExtraRemoving, false
		return &v1.RemoveSearchAttributeResponse{Job: proto.Clone(s.extraFillJob(req.GetTenant(), a.GetField())).(*v1.Job)}, nil
	}
	return nil, fault.New(fault.NotFound, req.GetAttribute()+" is not an extra search attribute of the tenant")
}
