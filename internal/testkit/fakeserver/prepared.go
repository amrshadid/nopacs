// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// preparedRecords is what the fake keeps for PreparedService: each tenant's
// records in the order made. Only the flows are exercised (a record made,
// read, listed, changed and removed), not the server's rules, which the API's
// own tests hold.
type preparedRecords struct {
	patients []preparedOf[*v1.PreparedPatient]
	studies  []preparedOf[*v1.PreparedStudy]
	next     int
	// lose says the next study prepared is made and its answer lost.
	lose bool
}

// preparedOf is a record of a tenant.
type preparedOf[T any] struct {
	tenant string
	r      T
}

// preparedHandler is the fake's PreparedService.
type preparedHandler struct {
	nopacsv1connect.UnimplementedPreparedServiceHandler
	s *Server
}

var _ nopacsv1connect.PreparedServiceHandler = preparedHandler{}

// nextID returns the next id of a prefix, in the server's form, and the etag
// of the record as it is then. The caller holds s.mu.
func (p *preparedRecords) nextID(prefix string) (id, etag string) {
	p.next++
	return fmt.Sprintf("%saaaaaaaaaaaaaa%c%c", prefix, 'a'+p.next/26%26, 'a'+p.next%26), fmt.Sprintf("etag-%d", p.next)
}

// expiry is when a record made now ends: what the request gave, or the
// setting's default of 180 days.
func (s *Server) expiry(given *timestamppb.Timestamp) *timestamppb.Timestamp {
	if given != nil {
		return given
	}
	return timestamppb.New(s.now().Add(180 * 24 * time.Hour))
}

// AddPreparedStudy puts a study, as given, among a tenant's prepared records.
func (s *Server) AddPreparedStudy(tenant string, st *v1.PreparedStudy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prep.studies = append(s.prep.studies, preparedOf[*v1.PreparedStudy]{tenant, st})
}

// AddPreparedPatient puts a patient, as given, among a tenant's prepared
// records.
func (s *Server) AddPreparedPatient(tenant string, p *v1.PreparedPatient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prep.patients = append(s.prep.patients, preparedOf[*v1.PreparedPatient]{tenant, p})
}

// LosePreparedAnswer makes the next study prepared, and then loses the answer:
// the caller is told of a failure and cannot know the study was made.
func (s *Server) LosePreparedAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prep.lose = true
}

// patientOf and studyOf return the tenant's record of an id. The caller holds
// s.mu.
func (p *preparedRecords) patientOf(tenant, id string) (*v1.PreparedPatient, error) {
	for _, o := range p.patients {
		if o.tenant == tenant && o.r.GetId() == id {
			return o.r, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no patient is prepared under that id")
}

func (p *preparedRecords) studyOf(tenant, id string) (*v1.PreparedStudy, error) {
	for _, o := range p.studies {
		if o.tenant == tenant && o.r.GetId() == id {
			return o.r, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no study is prepared under that id")
}

// putPatient prepares a patient, or returns the one that waits under the
// label. The caller holds s.mu.
func (s *Server) putPatient(tenant, label string, expires *timestamppb.Timestamp) *v1.PreparedPatient {
	for _, o := range s.prep.patients {
		if o.tenant == tenant && o.r.GetLabel() == label {
			return o.r
		}
	}
	now := timestamppb.New(s.now())
	p := &v1.PreparedPatient{Label: label, State: v1.PreparedState_PREPARED_STATE_WAITING, Source: v1.PreparedSource_PREPARED_SOURCE_API,
		CreateTime: now, UpdateTime: now, ExpireTime: s.expiry(expires)}
	p.Id, p.Etag = s.prep.nextID("pat_")
	s.prep.patients = append(s.prep.patients, preparedOf[*v1.PreparedPatient]{tenant, p})
	return p
}

// CreatePreparedPatient prepares a patient.
func (h preparedHandler) CreatePreparedPatient(_ context.Context, req *v1.CreatePreparedPatientRequest) (*v1.CreatePreparedPatientResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkTenant(req.GetTenant()); err != nil {
		return nil, err
	}
	if req.GetLabel() == "" {
		return nil, fault.New(fault.Invalid, "label: is required")
	}
	return &v1.CreatePreparedPatientResponse{Patient: proto.CloneOf(s.putPatient(req.GetTenant(), req.GetLabel(), req.GetExpireTime()))}, nil
}

// CreatePreparedStudy prepares a study and its patient, and answers the UID
// its files are to carry when the request gave none.
func (h preparedHandler) CreatePreparedStudy(_ context.Context, req *v1.CreatePreparedStudyRequest) (*v1.CreatePreparedStudyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkTenant(req.GetTenant()); err != nil {
		return nil, err
	}
	if req.GetPatientLabel() == "" {
		return nil, fault.New(fault.Invalid, "patient_label: is required")
	}
	given := req.GetStudyInstanceUid() != ""
	if given {
		if err := s.refuseMasked("a masked key gives no Study Instance UID"); err != nil {
			return nil, err
		}
	}
	p, now := s.putPatient(req.GetTenant(), req.GetPatientLabel(), req.GetExpireTime()), timestamppb.New(s.now())
	st := &v1.PreparedStudy{PatientId: p.GetId(), PatientLabel: p.GetLabel(), StudyLabel: req.GetStudyLabel(), State: v1.PreparedState_PREPARED_STATE_WAITING,
		Source: v1.PreparedSource_PREPARED_SOURCE_API, UidGiven: given, CreateTime: now, UpdateTime: now, ExpireTime: s.expiry(req.GetExpireTime())}
	st.Id, st.Etag = s.prep.nextID("stu_")
	s.prep.studies = append(s.prep.studies, preparedOf[*v1.PreparedStudy]{req.GetTenant(), st})
	out := &v1.CreatePreparedStudyResponse{Study: proto.CloneOf(st)}
	if !given {
		out.StudyInstanceUid = fmt.Sprintf("2.25.%d", 1000+s.prep.next)
	}
	if s.prep.lose {
		s.prep.lose = false
		return nil, fault.New(fault.Internal, "the answer was lost")
	}
	return out, nil
}

// GetPreparedPatient answers one prepared patient.
func (h preparedHandler) GetPreparedPatient(_ context.Context, req *v1.GetPreparedPatientRequest) (*v1.GetPreparedPatientResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	p, err := h.s.prep.patientOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetPreparedPatientResponse{Patient: proto.CloneOf(p)}, nil
}

// GetPreparedStudy answers one prepared study.
func (h preparedHandler) GetPreparedStudy(_ context.Context, req *v1.GetPreparedStudyRequest) (*v1.GetPreparedStudyResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	st, err := h.s.prep.studyOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetPreparedStudyResponse{Study: proto.CloneOf(st)}, nil
}

// wanted reports whether a record of the state and patient passes a list's
// filter.
func wanted(state, want v1.PreparedState, patient, only string) bool {
	return (want == v1.PreparedState_PREPARED_STATE_UNSPECIFIED || state == want) && (only == "" || patient == only)
}

// ListPreparedPatients answers a tenant's prepared patients in one page, the
// newest first.
func (h preparedHandler) ListPreparedPatients(_ context.Context, req *v1.ListPreparedPatientsRequest) (*v1.ListPreparedPatientsResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkTenant(req.GetTenant()); err != nil {
		return nil, err
	}
	out := &v1.ListPreparedPatientsResponse{}
	for _, o := range slices.Backward(s.prep.patients) {
		if o.tenant == req.GetTenant() && wanted(o.r.GetState(), req.GetState(), o.r.GetLabel(), req.GetPatientLabel()) {
			out.Patients = append(out.Patients, proto.CloneOf(o.r))
		}
	}
	return out, nil
}

// ListPreparedStudies answers a tenant's prepared studies in one page, the
// newest first.
func (h preparedHandler) ListPreparedStudies(_ context.Context, req *v1.ListPreparedStudiesRequest) (*v1.ListPreparedStudiesResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkTenant(req.GetTenant()); err != nil {
		return nil, err
	}
	out := &v1.ListPreparedStudiesResponse{}
	for _, o := range slices.Backward(s.prep.studies) {
		if o.tenant == req.GetTenant() && wanted(o.r.GetState(), req.GetState(), o.r.GetPatientLabel(), req.GetPatientLabel()) {
			out.Studies = append(out.Studies, proto.CloneOf(o.r))
		}
	}
	return out, nil
}

// changeable refuses a change of a record that no longer waits, or that was
// changed since the etag given.
func changeable(state v1.PreparedState, etag, given string) error {
	if etag != given {
		return fault.New(fault.Aborted, "STALE_ETAG: the record was changed since it was read; read it again")
	}
	if state != v1.PreparedState_PREPARED_STATE_WAITING {
		return fault.New(fault.Precondition, "the record no longer waits for files")
	}
	return nil
}

// knownPaths refuses a mask path that names no field that can change, as the
// server does.
func knownPaths(paths []string, known ...string) error {
	for _, p := range paths {
		if !slices.Contains(known, p) {
			return fault.New(fault.Invalid, "update_mask: "+p+" names no field that can change")
		}
	}
	return nil
}

// UpdatePreparedPatient changes a waiting patient's label or expiry.
func (h preparedHandler) UpdatePreparedPatient(_ context.Context, req *v1.UpdatePreparedPatientRequest) (*v1.UpdatePreparedPatientResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.prep.patientOf(req.GetTenant(), req.GetId())
	if err == nil {
		err = changeable(p.GetState(), p.GetEtag(), req.GetEtag())
	}
	if err == nil {
		err = knownPaths(req.GetUpdateMask().GetPaths(), "label", "expire_time")
	}
	if err != nil {
		return nil, err
	}
	if slices.Contains(req.GetUpdateMask().GetPaths(), "label") {
		p.Label = req.GetLabel()
		for _, o := range s.prep.studies {
			if o.r.GetPatientId() == p.GetId() {
				o.r.PatientLabel = req.GetLabel()
			}
		}
	}
	if slices.Contains(req.GetUpdateMask().GetPaths(), "expire_time") {
		p.ExpireTime = s.expiry(req.GetExpireTime())
	}
	p.UpdateTime = timestamppb.New(s.now())
	_, p.Etag = s.prep.nextID("pat_")
	return &v1.UpdatePreparedPatientResponse{Patient: proto.CloneOf(p)}, nil
}

// UpdatePreparedStudy changes a waiting study's label or expiry.
func (h preparedHandler) UpdatePreparedStudy(_ context.Context, req *v1.UpdatePreparedStudyRequest) (*v1.UpdatePreparedStudyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.prep.studyOf(req.GetTenant(), req.GetId())
	if err == nil {
		err = changeable(st.GetState(), st.GetEtag(), req.GetEtag())
	}
	if err == nil {
		err = knownPaths(req.GetUpdateMask().GetPaths(), "study_label", "expire_time")
	}
	if err != nil {
		return nil, err
	}
	if slices.Contains(req.GetUpdateMask().GetPaths(), "study_label") {
		st.StudyLabel = req.GetStudyLabel()
	}
	if slices.Contains(req.GetUpdateMask().GetPaths(), "expire_time") {
		st.ExpireTime = s.expiry(req.GetExpireTime())
	}
	st.UpdateTime = timestamppb.New(s.now())
	_, st.Etag = s.prep.nextID("stu_")
	return &v1.UpdatePreparedStudyResponse{Study: proto.CloneOf(st)}, nil
}

// RemovePreparedPatient removes a waiting patient no study waits under.
func (h preparedHandler) RemovePreparedPatient(_ context.Context, req *v1.RemovePreparedPatientRequest) (*v1.RemovePreparedPatientResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.prep.patientOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	for _, o := range s.prep.studies {
		if o.r.GetPatientId() == p.GetId() && o.r.GetState() == v1.PreparedState_PREPARED_STATE_WAITING {
			return nil, fault.New(fault.Precondition, "prepared studies still wait under the patient: remove them first")
		}
	}
	s.prep.patients = slices.DeleteFunc(s.prep.patients, func(o preparedOf[*v1.PreparedPatient]) bool { return o.r == p })
	return &v1.RemovePreparedPatientResponse{}, nil
}

// RemovePreparedStudy removes a waiting study.
func (h preparedHandler) RemovePreparedStudy(_ context.Context, req *v1.RemovePreparedStudyRequest) (*v1.RemovePreparedStudyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.prep.studyOf(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	s.prep.studies = slices.DeleteFunc(s.prep.studies, func(o preparedOf[*v1.PreparedStudy]) bool { return o.r == st })
	return &v1.RemovePreparedStudyResponse{}, nil
}
