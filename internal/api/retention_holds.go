// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// holdMessage returns a hold as the contract writes it.
func holdMessage(h tenant.Hold) *v1.Hold {
	state := v1.HoldState_HOLD_STATE_ACTIVE
	if h.State == tenant.HoldReleased {
		state = v1.HoldState_HOLD_STATE_RELEASED
	}
	return &v1.Hold{Id: h.ID, Target: &v1.HoldTarget{PatientLabel: h.Target.Patient, StudyLabel: h.Target.Study, SeriesLabel: h.Target.Series,
		WholeTenant: h.Target.WholeTenant}, Reason: h.Reason, State: state, PlacedByKeyId: h.PlacedBy, PlaceTime: timestamp(h.Placed),
		ReleaseReason: h.ReleaseReason, ReleasedByKeyId: h.ReleasedBy, ReleaseTime: timestamp(h.Released), FoundOnStorage: h.FoundOnStorage,
		Storages: h.Storages, StoragesPending: h.StoragesPending}
}

// GetHold answers one hold, with its reason.
func (s retentionService) GetHold(ctx context.Context, req *v1.GetHoldRequest) (*v1.GetHoldResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RetentionServiceGetHoldProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := correctionID(req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if tenant.ValidateHoldID(req.GetId()) != nil {
		return nil, c.failIn(d, st, fault.New(fault.NotFound, messageNoHold))
	}
	hs, err := holdsOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	h, err := hs.Hold(ctx, req.GetId())
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoHold)
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetHoldResponse{Hold: holdMessage(h)}, nil
}

// ListHolds answers a page of a tenant's holds, newest first.
func (s retentionService) ListHolds(ctx context.Context, req *v1.ListHoldsRequest) (*v1.ListHoldsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RetentionServiceListHoldsProcedure)
	if err != nil {
		return nil, err
	}
	states := make([]string, 0, len(req.GetStates()))
	for _, s := range req.GetStates() {
		states = append(states, s.String())
	}
	facts := access.Facts{Details: map[string]string{detailStates: clip(joinDetail(states), 256), detailPatient: req.GetPatientLabel()}}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	patient, err := byID(ctx, p, "patient_id", req.GetPatientId(), labelsOf(req.GetPatientLabel(), "", ""), patientLevel...)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	f := tenant.HoldFilter{Patient: patient.Patient}
	if len(req.GetStates()) > tenant.MaxHoldStates {
		return nil, c.failWith(d, st, facts, invalid("states", "names at most 16 states"))
	}
	for _, s := range req.GetStates() {
		switch s {
		case v1.HoldState_HOLD_STATE_ACTIVE:
			f.States = append(f.States, tenant.HoldActive)
		case v1.HoldState_HOLD_STATE_RELEASED:
			f.States = append(f.States, tenant.HoldReleased)
		default:
			return nil, c.failWith(d, st, facts, invalid("states", "names active or released, never HOLD_STATE_UNSPECIFIED"))
		}
	}
	if err := f.Validate(); err != nil {
		return nil, c.failWith(d, st, facts, fieldOf("patient_label", err))
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	hs, err := holdsOf(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	items, next, err := hs.ListHolds(ctx, f, page)
	if err != nil {
		return nil, c.failWith(d, st, facts, listError(err, page.Cursor))
	}
	c.record(d, st, master.OutcomeDone, "", facts)
	out := &v1.ListHoldsResponse{Holds: make([]*v1.Hold, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Holds = append(out.Holds, holdMessage(it))
	}
	return out, nil
}
