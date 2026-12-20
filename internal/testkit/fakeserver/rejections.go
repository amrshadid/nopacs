// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"strings"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// rejectionData is what the fake keeps for the RejectionService: each
// tenant's rejections in the order they were added, and each one's targets.
type rejectionData struct {
	byTenant map[string][]*v1.Rejection
	targets  map[string][]*v1.RejectionTarget
}

// rejectionHandler is the fake's RejectionService: the answers the contract
// says over rejections a test adds, since a note's detection and its deletes
// are the server's and proven there. A masked caller is answered not found
// for every rejection, as the server answers it.
type rejectionHandler struct {
	nopacsv1connect.UnimplementedRejectionServiceHandler
	s *Server
}

// registerRejections adds the RejectionService.
func (s *Server) registerRejections(srv *connect.Server) {
	nopacsv1connect.RegisterRejectionServiceHandler(srv, rejectionHandler{s: s})
}

// AddRejection adds a rejection, with its targets, to a tenant.
func (s *Server) AddRejection(tenantName string, r *v1.Rejection, targets ...*v1.RejectionTarget) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rej.byTenant == nil {
		s.rej.byTenant, s.rej.targets = map[string][]*v1.Rejection{}, map[string][]*v1.RejectionTarget{}
	}
	s.rej.byTenant[tenantName] = append(s.rej.byTenant[tenantName], r)
	s.rej.targets[key(tenantName, r.GetId())] = targets
}

// rejectionOf answers the rejection id of a tenant, or not found; the caller
// holds the lock.
func (h rejectionHandler) rejectionOf(tenantName, id string) (*v1.Rejection, error) {
	if !h.s.masked {
		for _, r := range h.s.rej.byTenant[tenantName] {
			if r.GetId() == id {
				return r, nil
			}
		}
	}
	return nil, fault.New(fault.NotFound, "no rejection "+id)
}

// ListRejections lists a tenant's rejections, newest first, all on one page.
func (h rejectionHandler) ListRejections(_ context.Context, req *v1.ListRejectionsRequest) (*v1.ListRejectionsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.masked {
		return nil, fault.New(fault.NotFound, "no rejection")
	}
	out := &v1.ListRejectionsResponse{Rejections: []*v1.Rejection{}}
	all := s.rej.byTenant[req.GetTenant()]
	for i := len(all) - 1; i >= 0; i-- {
		out.Rejections = append(out.Rejections, proto.Clone(all[i]).(*v1.Rejection))
	}
	return out, nil
}

// GetRejection answers one rejection and all its targets on one page.
func (h rejectionHandler) GetRejection(_ context.Context, req *v1.GetRejectionRequest) (*v1.GetRejectionResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r, err := h.rejectionOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetRejectionResponse{Rejection: proto.Clone(r).(*v1.Rejection), Targets: s.rej.targets[key(req.GetTenant(), r.GetId())]}, nil
}

// UndoRejection marks an applied rejection undone; one already undone is
// answered as it stands.
func (h rejectionHandler) UndoRejection(_ context.Context, req *v1.UndoRejectionRequest) (*v1.UndoRejectionResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetReason()) == "" || len(req.GetReason()) > 1024 {
		return nil, fault.New(fault.Invalid, "reason: is 1 to 1024 bytes, not only spaces")
	}
	r, err := h.rejectionOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	switch r.GetState() {
	case v1.RejectionState_REJECTION_STATE_UNDONE:
	case v1.RejectionState_REJECTION_STATE_APPLIED:
		r.State, r.Changed = v1.RejectionState_REJECTION_STATE_UNDONE, timestamppb.New(s.now())
	default:
		return nil, fault.New(fault.Precondition, "the rejection is not applied")
	}
	return &v1.UndoRejectionResponse{Rejection: proto.Clone(r).(*v1.Rejection)}, nil
}
