// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"fmt"
	"sync"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// studyLinks is what the fake keeps for StudyLinkService: each tenant's links
// as the calls made them. The server's own rules (bounds, masked keys, what a
// link opens) are held by the API's own tests.
type studyLinks struct {
	mu    sync.Mutex
	links map[string][]*v1.StudyLink
	next  int
}

// studyLinkHandler is the fake's StudyLinkService.
type studyLinkHandler struct {
	nopacsv1connect.UnimplementedStudyLinkServiceHandler
	s *Server
}

var _ nopacsv1connect.StudyLinkServiceHandler = studyLinkHandler{}

// registerStudyLinks adds the fake's StudyLinkService.
func (s *Server) registerStudyLinks(srv *connect.Server) {
	nopacsv1connect.RegisterStudyLinkServiceHandler(srv, studyLinkHandler{s: s})
}

// AddStudyLink gives a tenant a link as one made earlier would be, for a test
// that needs one in a state the calls do not make (expired, of a study that
// is gone).
func (s *Server) AddStudyLink(tenant string, l *v1.StudyLink) {
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	s.keepStudyLink(tenant, proto.Clone(l).(*v1.StudyLink))
}

// keepStudyLink adds l to the tenant's links. The caller holds the lock.
func (s *Server) keepStudyLink(tenant string, l *v1.StudyLink) {
	if s.sl.links == nil {
		s.sl.links = map[string][]*v1.StudyLink{}
	}
	s.sl.links[tenant] = append(s.sl.links[tenant], l)
}

// linkedStudy returns the labels and the UID of the study a request names. A
// tenant the fake holds no study of answers any, so a command's help example
// still reaches the call it exercises; one that holds some refuses another.
func (s *Server) linkedStudy(tenant, study, uid string) (string, string, error) {
	if (study == "") == (uid == "") {
		return "", "", fault.New(fault.Invalid, "study: name the study once, by study or by study_uid")
	}
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	for _, x := range s.read.studies[tenant] {
		path := x.GetPatientLabel() + "/" + x.GetLabel()
		if path == study || uid != "" && x.GetStudyInstanceUid() == uid {
			return path, x.GetStudyInstanceUid(), nil
		}
	}
	if len(s.read.studies[tenant]) > 0 {
		return "", "", fault.New(fault.NotFound, "the tenant has no such study")
	}
	if uid == "" {
		return study, "2.25.1", nil
	}
	return "pat-01/stu-01", uid, nil
}

// CreateStudyLink keeps the link and answers its token, shown this once.
func (h studyLinkHandler) CreateStudyLink(_ context.Context, req *v1.CreateStudyLinkRequest) (*v1.CreateStudyLinkResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	study, uid, err := s.linkedStudy(req.GetTenant(), req.GetStudy(), req.GetStudyUid())
	if err != nil {
		return nil, err
	}
	life := 7 * 24 * time.Hour
	if d := req.GetLifetime(); d != nil {
		life = d.AsDuration()
	}
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	s.sl.next++
	l := &v1.StudyLink{Id: fmt.Sprintf("slink%04d", s.sl.next), State: v1.StudyLinkState_STUDY_LINK_STATE_OPEN, Study: study, StudyUid: uid, StudyId: "study-1",
		CreateTime: timestamppb.New(s.now()), ExpireTime: timestamppb.New(s.now().Add(life)), Description: req.GetDescription(), KeyId: s.CallerKeyID}
	s.keepStudyLink(req.GetTenant(), l)
	token := fmt.Sprintf("nopacslink_fake%04d", s.sl.next)
	return &v1.CreateStudyLinkResponse{Link: proto.Clone(l).(*v1.StudyLink), Token: token,
		LinkPath: "/study-links/" + req.GetTenant() + "/" + token + "/dicom-web", TenantPath: "/tenants/" + req.GetTenant() + "/dicom-web"}, nil
}

// findStudyLink returns the stored link of an id. The caller holds the lock.
func (s *Server) findStudyLink(tenant, id string) (*v1.StudyLink, error) {
	for _, l := range s.sl.links[tenant] {
		if l.GetId() == id {
			return l, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no such study link")
}

// GetStudyLink answers a link.
func (h studyLinkHandler) GetStudyLink(_ context.Context, req *v1.GetStudyLinkRequest) (*v1.GetStudyLinkResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.sl.mu.Lock()
	defer h.s.sl.mu.Unlock()
	l, err := h.s.findStudyLink(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetStudyLinkResponse{Link: proto.Clone(l).(*v1.StudyLink)}, nil
}

// ListStudyLinks answers the tenant's links, newest first, without those that
// ended unless asked.
func (h studyLinkHandler) ListStudyLinks(_ context.Context, req *v1.ListStudyLinksRequest) (*v1.ListStudyLinksResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	var out []*v1.StudyLink
	all := s.sl.links[req.GetTenant()]
	for i := len(all) - 1; i >= 0; i-- {
		switch l := all[i]; {
		case !req.GetIncludeEnded() && l.GetState() != v1.StudyLinkState_STUDY_LINK_STATE_OPEN:
		case req.GetStudy() != "" && l.GetStudy() != req.GetStudy():
		case req.GetKeyId() != "" && l.GetKeyId() != req.GetKeyId():
		default:
			out = append(out, proto.Clone(l).(*v1.StudyLink))
		}
	}
	return &v1.ListStudyLinksResponse{Links: out}, nil
}

// RevokeStudyLink ends a link; revoking one again changes nothing.
func (h studyLinkHandler) RevokeStudyLink(_ context.Context, req *v1.RevokeStudyLinkRequest) (*v1.RevokeStudyLinkResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	s.sl.mu.Lock()
	defer s.sl.mu.Unlock()
	l, err := s.findStudyLink(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	if l.GetRevokeTime() == nil {
		l.RevokeTime, l.State = timestamppb.New(s.now()), v1.StudyLinkState_STUDY_LINK_STATE_REVOKED
	}
	return &v1.RevokeStudyLinkResponse{Link: proto.Clone(l).(*v1.StudyLink)}, nil
}
