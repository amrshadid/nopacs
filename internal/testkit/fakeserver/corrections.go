// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"fmt"
	"strings"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The fake's corrections: each tenant's, newest last, kept as answered. A
// delete's preview counts one instance per level of its target, and its
// token is the target written out, so a command's flow (preview, confirm,
// act) is what is exercised, not the server's rules, which the API's own
// tests hold.
type corrections struct {
	byTenant map[string][]*v1.Correction
	// findings are each tenant's scrub findings, as AddScrubFinding gave them.
	findings map[string][]*v1.ScrubFinding
	// batches are each batch job's targets, by tenant and job
	// (delete_batch.go).
	batches map[string][]*v1.DeleteBatchTarget
	// batchItem, when set, shapes each item of a batch preview: a test gives a
	// target holds, replicas or a retention minimum with it.
	batchItem func(*v1.DeleteBatchItem)
	// blocked are the ids of the corrections not ended that a delete of a
	// patient meets, by tenant and patient (BlockDelete).
	blocked map[string][]string
	next    int
}

// BlockDelete makes the preview of a delete of the patient list the corrections
// ids as blocking it, and the delete itself refuse, as the server does while a
// correction on the target is not yet purged.
func (s *Server) BlockDelete(tenant, patient string, ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corr.blocked == nil {
		s.corr.blocked = map[string][]string{}
	}
	s.corr.blocked[key(tenant, patient)] = ids
}

// correctionHandler is the fake's CorrectionService.
type correctionHandler struct{ s *Server }

var _ nopacsv1connect.CorrectionServiceHandler = correctionHandler{}

// registerCorrections adds the fake's CorrectionService.
func (s *Server) registerCorrections(srv *connect.Server) {
	nopacsv1connect.RegisterCorrectionServiceHandler(srv, correctionHandler{s})
}

// AddCorrection gives tenant a correction, as the server would have made it.
func (s *Server) AddCorrection(tenant string, c *v1.Correction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corr.byTenant == nil {
		s.corr.byTenant = map[string][]*v1.Correction{}
	}
	s.corr.byTenant[tenant] = append(s.corr.byTenant[tenant], proto.Clone(c).(*v1.Correction))
}

// beginCorrection takes the lock and checks the tenant and the reason.
func (s *Server) beginCorrection(tenant, reason string, needReason bool) error {
	if err := s.begin(tenant); err != nil {
		return err
	}
	if s.corr.byTenant == nil {
		s.corr.byTenant = map[string][]*v1.Correction{}
	}
	if needReason && (strings.TrimSpace(reason) == "" || len(reason) > 1024) {
		return fault.New(fault.Invalid, "reason: is 1 to 1024 bytes, not only spaces")
	}
	return nil
}

// newCorrection records a correction made now and returns it.
func (s *Server) newCorrection(tenant string, c *v1.Correction) *v1.Correction {
	s.corr.next++
	c.Id = fmt.Sprintf("01jd%022d", s.corr.next)
	c.CreateTime = timestamppb.New(s.now())
	c.Origin = v1.CorrectionOrigin_CORRECTION_ORIGIN_PERSON
	if c.Counts == nil {
		c.Counts = &v1.CorrectionCounts{}
	}
	s.corr.byTenant[tenant] = append(s.corr.byTenant[tenant], c)
	return c
}

// findCorrection returns a tenant's correction of that id.
func (s *Server) findCorrection(tenant, id string) (*v1.Correction, error) {
	for _, c := range s.corr.byTenant[tenant] {
		if c.GetId() == id {
			return c, nil
		}
	}
	return nil, fault.New(fault.NotFound, "the tenant has no correction with this id")
}

// tokenOf is the fake's confirm token of a target.
func tokenOf(t *v1.CorrectionTarget) string {
	return "fake." + t.GetPatientLabel() + "/" + t.GetStudyLabel() + "/" + t.GetSeriesLabel() + "/" + t.GetInstanceId()
}

// Delete answers a preview, or makes the delete its token was given for.
func (h correctionHandler) Delete(_ context.Context, req *v1.DeleteRequest) (*v1.DeleteResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	t := req.GetTarget()
	if t.GetPatientLabel() == "" {
		return nil, fault.New(fault.Invalid, "target: names a patient")
	}
	counts := &v1.CorrectionCounts{Patients: 1, Studies: 1, Series: 1, Instances: 1, Bytes: 1024}
	prev := &v1.DeletePreview{Counts: counts, Storages: []string{"main"}, Confirm: tokenOf(t), PurgeTime: timestamppb.New(s.now().AddDate(0, 0, 7)),
		StoragePurges:  []*v1.StoragePurge{{Storage: "main", Expected: v1.ObjectDisposition_OBJECT_DISPOSITION_REMOVED, Why: "directory"}},
		HeldAfterPurge: []string{t.GetPatientLabel()}, BlockedByCorrections: s.corr.blocked[key(req.GetTenant(), t.GetPatientLabel())]}
	if req.GetValidateOnly() {
		return &v1.DeleteResponse{Preview: prev}, nil
	}
	if len(prev.GetBlockedByCorrections()) > 0 {
		return nil, fault.New(fault.Precondition, "a correction on the target is prepared or not yet purged: "+strings.Join(prev.GetBlockedByCorrections(), ", "))
	}
	if req.GetConfirm() != tokenOf(t) {
		return nil, fault.New(fault.Precondition, "the confirm token is not one this server's preview gave, or the target changed since")
	}
	c := s.newCorrection(req.GetTenant(), &v1.Correction{Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		Target: t, Reason: req.GetReason(), Counts: counts, CommitTime: timestamppb.New(s.now()), PurgeTime: prev.GetPurgeTime(),
		Holds:             []*v1.HeldValue{{Kind: v1.HeldValueKind_HELD_VALUE_KIND_PATIENT, Value: t.GetPatientLabel()}},
		OverrideRetention: req.GetOverrideRetention(), OverrideReason: req.GetOverrideReason()})
	prev.Confirm = ""
	return &v1.DeleteResponse{Preview: prev, Correction: c}, nil
}

// Edit answers an edit's preview, one instance per target whose every
// attribute is present, or records the edit committed; its token is the
// target written out, as a delete's.
func (h correctionHandler) Edit(_ context.Context, req *v1.EditRequest) (*v1.EditResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedWrite); err != nil {
		return nil, err
	}
	t := req.GetTarget()
	if t.GetPatientLabel() == "" || len(req.GetChanges()) == 0 {
		return nil, fault.New(fault.Invalid, "target: names a patient, and changes names an attribute")
	}
	if req.GetShowValues() && !req.GetValidateOnly() {
		return nil, fault.New(fault.Invalid, "show_values: is asked only with validate_only")
	}
	in := &v1.EditPreviewInstance{PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel(), SeriesLabel: t.GetSeriesLabel(),
		InstanceId: "1.2.3.4", Revision: 1}
	for _, c := range req.GetChanges() {
		a := &v1.EditPreviewAttribute{Attribute: c.GetAttribute(), Present: true, Known: true, NewValue: c.GetValue(), Remove: c.GetRemove()}
		if req.GetShowValues() {
			a.OldValue = "old"
		}
		in.Attributes = append(in.Attributes, a)
	}
	// The fake's profile takes InstitutionName out, as the basic profile
	// does: a preview warns of it in the server's words.
	var warnings []string
	for _, c := range req.GetChanges() {
		if c.GetAttribute() == "InstitutionName" && !c.GetRemove() {
			warnings = append(warnings, "the tenant's profile basic@1 takes InstitutionName (0008,0080) out (remove): "+
				"an edit does not put back what de-identification takes out")
		}
	}
	if req.GetValidateOnly() {
		return &v1.EditResponse{Preview: &v1.EditPreview{Instances: []*v1.EditPreviewInstance{in}, Storages: []string{"main"},
			IssueTime: timestamppb.New(s.now()), Confirm: tokenOf(t), Warnings: warnings}}, nil
	}
	if req.GetConfirm() != tokenOf(t) {
		return nil, fault.New(fault.Precondition, "the confirm token is not this server's preview of the same edit")
	}
	// An edit whose target changed between the preview and the edit is
	// recorded abandoned with its reason, as the server answers it.
	for _, c := range req.GetChanges() {
		if c.GetValue() == "target-changes" {
			ab := s.newCorrection(req.GetTenant(), &v1.Correction{Kind: v1.CorrectionKind_CORRECTION_KIND_EDIT, State: v1.CorrectionState_CORRECTION_STATE_ABANDONED,
				Target: t, Reason: req.GetReason(), EndTime: timestamppb.New(s.now()),
				StateReason: "the target changed before the publish"})
			return &v1.EditResponse{Correction: ab}, nil
		}
	}
	c := s.newCorrection(req.GetTenant(), &v1.Correction{Kind: v1.CorrectionKind_CORRECTION_KIND_EDIT, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		Target: t, Reason: req.GetReason(), Counts: &v1.CorrectionCounts{Series: 1, Instances: 1}, CommitTime: timestamppb.New(s.now()),
		PurgeTime: timestamppb.New(s.now().AddDate(0, 0, 7))})
	return &v1.EditResponse{Correction: c}, nil
}

// Relabel records a relabel, switched at once.
func (h correctionHandler) Relabel(_ context.Context, req *v1.RelabelRequest) (*v1.RelabelResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c := s.newCorrection(req.GetTenant(), &v1.Correction{Kind: v1.CorrectionKind_CORRECTION_KIND_RELABEL, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		Target: req.GetTarget(), ToLabel: req.GetToLabel(), Reason: req.GetReason(), CommitTime: timestamppb.New(s.now())})
	return &v1.RelabelResponse{Correction: c}, nil
}

// Replace records a replace of the quarantined file named.
func (h correctionHandler) Replace(_ context.Context, req *v1.ReplaceRequest) (*v1.ReplaceResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	f, err := s.arch.findFile(req.GetTenant(), req.GetQuarantinedFile())
	if err != nil {
		return nil, err
	}
	c := s.newCorrection(req.GetTenant(), &v1.Correction{Kind: v1.CorrectionKind_CORRECTION_KIND_REPLACE, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		QuarantinedFile: f.GetId(), Reason: req.GetReason(), OldRevision: 1, NewRevision: 2, CommitTime: timestamppb.New(s.now()),
		Target: &v1.CorrectionTarget{PatientLabel: "S1", StudyLabel: "E1", SeriesLabel: "T1", InstanceId: f.GetSopInstanceUid()}})
	f.State = v1.QuarantineState_QUARANTINE_STATE_RELEASED
	return &v1.ReplaceResponse{Correction: c}, nil
}

// ListCorrections answers a tenant's corrections, newest first, in one page.
func (h correctionHandler) ListCorrections(_ context.Context, req *v1.ListCorrectionsRequest) (*v1.ListCorrectionsResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), "", false)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := &v1.ListCorrectionsResponse{Corrections: []*v1.Correction{}}
	all := s.corr.byTenant[req.GetTenant()]
	for i := len(all) - 1; i >= 0; i-- {
		c := all[i]
		if len(req.GetKinds()) > 0 && !containsEnum(req.GetKinds(), c.GetKind()) || len(req.GetStates()) > 0 && !containsEnum(req.GetStates(), c.GetState()) {
			continue
		}
		listed := proto.Clone(c).(*v1.Correction)
		listed.Holds = nil
		out.Corrections = append(out.Corrections, listed)
	}
	return out, nil
}

// containsEnum reports whether v is among values.
func containsEnum[E comparable](values []E, v E) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

// GetCorrection answers one correction.
func (h correctionHandler) GetCorrection(_ context.Context, req *v1.GetCorrectionRequest) (*v1.GetCorrectionResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), "", false)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c, err := s.findCorrection(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetCorrectionResponse{Correction: c}, nil
}

// UndoCorrection undoes a committed delete.
func (h correctionHandler) UndoCorrection(_ context.Context, req *v1.UndoCorrectionRequest) (*v1.UndoCorrectionResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c, err := s.findCorrection(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	switch {
	case c.GetState() == v1.CorrectionState_CORRECTION_STATE_UNDONE:
	case c.GetKind() == v1.CorrectionKind_CORRECTION_KIND_DELETE && c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED:
		c.State, c.UndoReason, c.EndTime, c.PurgeTime, c.Holds = v1.CorrectionState_CORRECTION_STATE_UNDONE, req.GetReason(), timestamppb.New(s.now()), nil, nil
	default:
		return nil, fault.New(fault.Precondition, "the correction is neither a committed delete nor a prepared relabel")
	}
	return &v1.UndoCorrectionResponse{Correction: c}, nil
}

// PurgeCorrection purges a committed correction at once.
func (h correctionHandler) PurgeCorrection(_ context.Context, req *v1.PurgeCorrectionRequest) (*v1.PurgeCorrectionResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), "", false)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c, err := s.findCorrection(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	switch c.GetState() {
	case v1.CorrectionState_CORRECTION_STATE_PURGED:
	case v1.CorrectionState_CORRECTION_STATE_COMMITTED:
		c.State, c.EndTime = v1.CorrectionState_CORRECTION_STATE_PURGED, timestamppb.New(s.now())
		c.Counts.ObjectsOwned, c.Counts.ObjectsRemoved, c.Counts.BytesRemoved = 3, 3, c.GetCounts().GetBytes()
		c.Dispositions = []*v1.StorageDisposition{{Storage: "main", ObjectsRemoved: 3}}
	default:
		return nil, fault.New(fault.Precondition, "the correction is not committed")
	}
	return &v1.PurgeCorrectionResponse{Correction: c}, nil
}

// AllowArrivals lets one value of a purged delete arrive again.
func (h correctionHandler) AllowArrivals(_ context.Context, req *v1.AllowArrivalsRequest) (*v1.AllowArrivalsResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), req.GetReason(), true)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c, err := s.findCorrection(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	if c.GetState() != v1.CorrectionState_CORRECTION_STATE_PURGED {
		return nil, fault.New(fault.Precondition, "a delete's arrivals are allowed once it is purged")
	}
	kept := c.Holds[:0]
	found := false
	for _, v := range c.GetHolds() {
		if proto.Equal(v, req.GetValue()) {
			found = true
			continue
		}
		kept = append(kept, v)
	}
	if !found && !c.GetArrivalsAllowed() {
		return nil, fault.New(fault.Precondition, "the delete does not hold this value")
	}
	c.Holds, c.ArrivalsAllowed = kept, len(kept) == 0
	return &v1.AllowArrivalsResponse{Correction: c}, nil
}

// ResolveInstances answers revision 1 of an instance the tenant's catalog
// holds (AddSeries) as current, with its checksum and labels, and every other
// pair unknown: the fake makes no revision past the first.
func (h correctionHandler) ResolveInstances(_ context.Context, req *v1.ResolveInstancesRequest) (*v1.ResolveInstancesResponse, error) {
	s := h.s
	err := s.beginCorrection(req.GetTenant(), "", false)
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	held := s.heldInstances(req.GetTenant())
	out := &v1.ResolveInstancesResponse{}
	for _, m := range req.GetMembers() {
		r := &v1.ResolvedInstance{Member: m, Disposition: v1.InstanceDisposition_INSTANCE_DISPOSITION_UNKNOWN}
		if f, ok := held[m.GetInstanceId()]; ok && m.GetRevision() == 1 {
			r.Disposition, r.CurrentRevision, r.Sha256 = v1.InstanceDisposition_INSTANCE_DISPOSITION_CURRENT, 1, f.GetSha256()
			r.PatientLabel, r.StudyLabel, r.SeriesLabel = f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel()
		}
		out.Instances = append(out.Instances, r)
	}
	return out, nil
}

// heldInstances returns the instances of a tenant's catalog by id, each as
// an archived file with its labels and checksum.
func (s *Server) heldInstances(tenant string) map[string]*v1.ArchivedFile {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	out := map[string]*v1.ArchivedFile{}
	for _, sc := range s.read.seriesList[tenant] {
		for _, in := range s.read.insts[tenant+"/"+sc.GetPatientLabel()+"/"+sc.GetStudyLabel()+"/"+sc.GetLabel()] {
			out[in.ID] = &v1.ArchivedFile{InstanceId: in.ID, PatientLabel: sc.GetPatientLabel(), StudyLabel: sc.GetStudyLabel(),
				SeriesLabel: sc.GetLabel(), Sha256: in.sha(), Revision: 1}
		}
	}
	return out
}

// Corrections returns copies of a tenant's corrections as the fake holds them
// now, oldest first, so a test can show what a screen's change sent.
func (s *Server) Corrections(tenant string) []*v1.Correction {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*v1.Correction, 0, len(s.corr.byTenant[tenant]))
	for _, c := range s.corr.byTenant[tenant] {
		out = append(out, proto.Clone(c).(*v1.Correction))
	}
	return out
}
