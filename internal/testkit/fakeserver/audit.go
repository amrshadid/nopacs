// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// auditHandler implements AuditService.
type auditHandler struct{ s *Server }

// ListAuditEntries answers a page of the entries added with AddAudit that
// match the scope and the filters, newest first as they were added, each
// marked read as the real server marks it: a done entry of a method the
// contract marks NO_SIDE_EFFECTS, or of an HTTP route that answers GET.
func (h auditHandler) ListAuditEntries(_ context.Context, req *v1.ListAuditEntriesRequest) (*v1.ListAuditEntriesResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant, installation, err := scopeOf(req.GetScope())
	if err != nil {
		return nil, err
	}
	if !installation {
		if err := s.checkTenant(tenant); err != nil {
			return nil, err
		}
	}
	if req.GetStartTime() != nil && req.GetEndTime() != nil && !req.GetEndTime().AsTime().After(req.GetStartTime().AsTime()) {
		return nil, fault.New(fault.Invalid, "end_time must be after start_time")
	}
	var entries []*v1.AuditEntry
	for _, e := range s.audit {
		read := e.GetOutcome() == v1.AuditOutcome_AUDIT_OUTCOME_DONE && (noSideEffects(e.GetMethod()) || strings.HasPrefix(e.GetMethod(), "GET "))
		switch {
		case e.GetTenant() != tenant:
		case req.GetKeyId() != "" && e.GetKeyId() != req.GetKeyId():
		case req.GetOutcome() != v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED && e.GetOutcome() != req.GetOutcome():
		case req.GetStartTime() != nil && e.GetTime().AsTime().Before(req.GetStartTime().AsTime()):
		case req.GetEndTime() != nil && !e.GetTime().AsTime().Before(req.GetEndTime().AsTime()):
		case req.GetRequestId() != "" && e.GetRequestId() != req.GetRequestId():
		case req.GetObjectPrefix() != "" && e.GetObject() != req.GetObjectPrefix() && !strings.HasPrefix(e.GetObject(), req.GetObjectPrefix()+"/"):
		case req.GetMethod() != "" && e.GetMethod() != fullMethod(req.GetMethod()):
		case req.GetExcludeReads() && read:
		default:
			m := proto.CloneOf(e)
			m.Read = read
			entries = append(entries, m)
		}
	}
	from, to, next, err := pageOf(len(entries), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListAuditEntriesResponse{Entries: entries[from:to], NextPageToken: next}, nil
}

// fullMethod reads a method filter as the real server does: a short form
// "Service/Method" of an API method is "/nopacs.v1.Service/Method"; any
// other name is compared as it is.
func fullMethod(m string) string {
	if !strings.HasPrefix(m, "/") && !strings.ContainsAny(m, ". ") && strings.Count(m, "/") == 1 {
		return "/nopacs.v1." + m
	}
	return m
}

// noSideEffects reports whether procedure is a method of the contract marked
// idempotency_level NO_SIDE_EFFECTS, as the real server reads it.
func noSideEffects(procedure string) bool {
	service, method, ok := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	if !ok {
		return false
	}
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	sd, isService := desc.(protoreflect.ServiceDescriptor)
	if err != nil || !isService || sd.Methods().ByName(protoreflect.Name(method)) == nil {
		return false
	}
	opts, ok := sd.Methods().ByName(protoreflect.Name(method)).Options().(*descriptorpb.MethodOptions)
	return ok && opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}
