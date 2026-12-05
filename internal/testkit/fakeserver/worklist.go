// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// worklist is what the fake keeps for WorklistService: each tenant's steps,
// by tenant and id, in the order made. Only the flows are exercised (a step
// made from DICOM JSON, listed without its values, its values shown to an
// operator that is not masked, canceled), not the server's rules, which the
// API's own tests hold.
type worklist struct {
	steps map[string]*v1.WorklistStep
	order []string
	next  int
}

// worklistHandler is the fake's WorklistService.
type worklistHandler struct {
	nopacsv1connect.UnimplementedWorklistServiceHandler
	s *Server
}

var _ nopacsv1connect.WorklistServiceHandler = worklistHandler{}

// registerWorklist adds the fake's WorklistService.
func (s *Server) registerWorklist(srv *connect.Server) {
	nopacsv1connect.RegisterWorklistServiceHandler(srv, worklistHandler{s: s})
}

// The DICOM JSON keys of PS3.4 Table K.6-1 the fake reads a step's columns
// from: the Scheduled Procedure Step Sequence, and in its item the Modality,
// the Scheduled Station AE Titles and the start date and time.
const (
	tagSPS       = "00400100"
	tagModality  = "00080060"
	tagStation   = "00400001"
	tagStartDate = "00400002"
	tagStartTime = "00400003"
	tagStudyUID  = "0020000D"
)

// AddStep puts a step in a tenant's worklist as the server keeps it, its
// values given whole; a step with no id is given the next.
func (s *Server) AddStep(tenant string, st *v1.WorklistStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putStep(tenant, proto.CloneOf(st))
}

// putStep keeps a step under its tenant, giving it an id when it has none.
// The caller holds s.mu.
func (s *Server) putStep(tenant string, st *v1.WorklistStep) {
	if s.wl.steps == nil {
		s.wl.steps = map[string]*v1.WorklistStep{}
	}
	if st.GetId() == "" {
		s.wl.next++
		st.Id = fmt.Sprintf("st-%04d", s.wl.next)
	}
	if _, ok := s.wl.steps[key(tenant, st.GetId())]; !ok {
		s.wl.order = append(s.wl.order, key(tenant, st.GetId()))
	}
	s.wl.steps[key(tenant, st.GetId())] = st
}

// stepFrom reads the columns of a step from its DICOM JSON, refusing a
// document that is not JSON or names no modality, in the server's words.
func stepFrom(attrs string) (*v1.WorklistStep, error) {
	var doc map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if err := json.Unmarshal([]byte(attrs), &doc); err != nil {
		return nil, fault.New(fault.Invalid, "attributes: is not DICOM JSON (PS3.18 F.2)")
	}
	st := &v1.WorklistStep{Attributes: attrs}
	if v := doc[tagStudyUID].Value; len(v) > 0 {
		_ = json.Unmarshal(v[0], &st.StudyInstanceUid)
	}
	sps := doc[tagSPS].Value
	if len(sps) == 0 {
		return nil, fault.New(fault.Invalid, "attributes: the Scheduled Procedure Step Sequence (0040,0100) has no item")
	}
	var item map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if err := json.Unmarshal(sps[0], &item); err != nil {
		return nil, fault.New(fault.Invalid, "attributes: the Scheduled Procedure Step Sequence item is not DICOM JSON")
	}
	if v := item[tagModality].Value; len(v) > 0 {
		_ = json.Unmarshal(v[0], &st.Modality)
	}
	if st.GetModality() == "" {
		return nil, fault.New(fault.Invalid, "attributes: Modality (0008,0060) is missing from the Scheduled Procedure Step Sequence item")
	}
	for _, raw := range item[tagStation].Value {
		var t string
		if json.Unmarshal(raw, &t) == nil && t != "" {
			st.StationAeTitles = append(st.StationAeTitles, t)
		}
	}
	if v := item[tagStartDate].Value; len(v) > 0 {
		_ = json.Unmarshal(v[0], &st.ScheduledStartDate)
	}
	if v := item[tagStartTime].Value; len(v) > 0 {
		_ = json.Unmarshal(v[0], &st.ScheduledStartTime)
	}
	return st, nil
}

// withoutValues is a step as every method but GetStep answers it: without
// its values or scheduled start, and to a masked caller without the times
// that tell when the patient is seen. The caller holds s.mu.
func (s *Server) withoutValues(st *v1.WorklistStep) *v1.WorklistStep {
	out := proto.CloneOf(st)
	out.Attributes, out.StudyInstanceUid, out.ScheduledStartDate, out.ScheduledStartTime = "", "", "", ""
	if s.masked {
		out.CreateTime, out.RemoveTime = nil, nil
	}
	return out
}

// CreateStep keeps a step made from its DICOM JSON, scheduled, and answers
// it without its values, with its Study Instance UID (one is given when the
// document names none).
func (h worklistHandler) CreateStep(_ context.Context, req *v1.CreateStepRequest) (*v1.CreateStepResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	st, err := stepFrom(req.GetAttributes())
	if err != nil {
		return nil, err
	}
	if st.GetStudyInstanceUid() == "" {
		st.StudyInstanceUid = "2.25.1000"
	}
	now := s.now()
	st.Status, st.CreateTime, st.UpdateTime = v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED, timestamppb.New(now), timestamppb.New(now)
	st.RemoveTime = timestamppb.New(now.Add(30 * 24 * time.Hour))
	s.putStep(req.GetTenant(), st)
	uid := st.GetStudyInstanceUid()
	if s.masked {
		uid = ""
	}
	return &v1.CreateStepResponse{Step: s.withoutValues(st), StudyInstanceUid: uid}, nil
}

// step returns the tenant's step of that id, or NotFound. The caller holds
// s.mu.
func (s *Server) step(tenant, id string) (*v1.WorklistStep, error) {
	st, ok := s.wl.steps[key(tenant, id)]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no step with this id")
	}
	return st, nil
}

// stepEnded says whether a step is changed no more.
func stepEnded(st *v1.WorklistStep) bool {
	switch st.GetStatus() {
	case v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED, v1.WorklistStepStatus_WORKLIST_STEP_STATUS_DISCONTINUED,
		v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED:
		return true
	}
	return false
}

// UpdateStep replaces a step's attributes whole.
func (h worklistHandler) UpdateStep(_ context.Context, req *v1.UpdateStepRequest) (*v1.UpdateStepResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	old, err := s.step(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	if stepEnded(old) {
		return nil, fault.New(fault.Precondition, "the step ended; it is changed no more")
	}
	st, err := stepFrom(req.GetAttributes())
	if err != nil {
		return nil, err
	}
	st.Id, st.Status, st.CreateTime, st.RemoveTime, st.UpdateTime = old.GetId(), old.GetStatus(), old.GetCreateTime(), old.GetRemoveTime(), timestamppb.New(s.now())
	if st.GetStudyInstanceUid() == "" {
		st.StudyInstanceUid = old.GetStudyInstanceUid()
	}
	s.putStep(req.GetTenant(), st)
	return &v1.UpdateStepResponse{Step: s.withoutValues(st)}, nil
}

// CancelStep cancels a step; one canceled already is answered as it is.
func (h worklistHandler) CancelStep(_ context.Context, req *v1.CancelStepRequest) (*v1.CancelStepResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	st, err := s.step(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	switch st.GetStatus() {
	case v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED, v1.WorklistStepStatus_WORKLIST_STEP_STATUS_DISCONTINUED:
		return nil, fault.New(fault.Precondition, "the step was completed or discontinued; it cannot be canceled")
	case v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED:
	default:
		st.Status, st.UpdateTime = v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED, timestamppb.New(s.now())
	}
	return &v1.CancelStepResponse{Step: s.withoutValues(st)}, nil
}

// GetStep answers one step with its values, refusing a masked key.
func (h worklistHandler) GetStep(_ context.Context, req *v1.GetStepRequest) (*v1.GetStepResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedOriginals); err != nil {
		return nil, err
	}
	st, err := s.step(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetStepResponse{Step: proto.CloneOf(st)}, nil
}

// ListSteps answers the tenant's steps at a status (every one when none is
// named), in the order made, a page at a time, with the count at each status.
func (h worklistHandler) ListSteps(_ context.Context, req *v1.ListStepsRequest) (*v1.ListStepsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	uid := req.GetStudyInstanceUid()
	if uid != "" {
		// The server's filter: an operator's, refused a masked key, and one
		// page of the steps not canceled.
		if err := s.refuseMasked(messageMaskedOriginals); err != nil {
			return nil, err
		}
		if req.GetPageToken() != "" {
			return nil, fault.New(fault.Invalid, "page_token: is empty with study_instance_uid")
		}
	}
	var keys []string
	counts := map[v1.WorklistStepStatus]int64{}
	for _, k := range s.wl.order {
		st := s.wl.steps[k]
		if k != key(req.GetTenant(), st.GetId()) {
			continue
		}
		counts[st.GetStatus()]++
		if uid != "" && (st.GetStudyInstanceUid() != uid || st.GetStatus() == v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED) {
			continue
		}
		if req.GetStatus() == v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED || req.GetStatus() == st.GetStatus() {
			keys = append(keys, k)
		}
	}
	page, next := keys, ""
	if uid == "" {
		var err error
		if page, next, err = pageOfKeys(keys, req.GetPageSize(), req.GetPageToken()); err != nil {
			return nil, err
		}
	}
	out := &v1.ListStepsResponse{NextPageToken: next}
	for _, k := range page {
		out.Steps = append(out.Steps, s.withoutValues(s.wl.steps[k]))
	}
	statuses := make([]v1.WorklistStepStatus, 0, len(counts))
	for st := range counts {
		statuses = append(statuses, st)
	}
	slices.Sort(statuses)
	for _, st := range statuses {
		out.Counts = append(out.Counts, &v1.WorklistStatusCount{Status: st, Steps: counts[st]})
	}
	return out, nil
}
