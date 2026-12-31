// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The paths a change of a prepared record names.
const (
	pathPreparedLabel  = "label"
	pathPreparedStudy  = "study_label"
	pathPreparedExpiry = "expire_time"
)

// preparedFixed says why a change never names what identifies a record: a
// platform keeps the id, and files are matched by the UID.
const preparedFixed = "does not change: remove the record and prepare another"

// preparedPatientMask and preparedStudyMask are what an update_mask may name.
var (
	preparedPatientMask = maskRules{fields: []string{pathPreparedLabel, pathPreparedExpiry}, refused: map[string]string{"id": preparedFixed}}
	preparedStudyMask   = maskRules{fields: []string{pathPreparedStudy, pathPreparedExpiry},
		refused: map[string]string{"id": preparedFixed, "patient_id": preparedFixed, "patient_label": preparedFixed, "study_instance_uid": preparedFixed}}
)

// preparedChange reads a change of a record of the level: rules and labelPath
// are its mask's and its label's path.
func (c *core) preparedChange(ctx context.Context, d access.Decision, p tenant.Pipeline, level, id string, rules maskRules, labelPath string,
	mask *fieldmaskpb.FieldMask, etag, made string, given *timestamppb.Timestamp) (tenant.PreparedChange, error) {
	ch := tenant.PreparedChange{ID: id, OwnKey: ownPrepared(d), Now: c.now().UTC().Truncate(time.Microsecond)}
	if err := tenant.ValidateCatalogID(level, id); err != nil {
		return ch, fieldOf("id", err)
	}
	paths, err := rules.paths(mask)
	if err != nil {
		return ch, err
	}
	if etag == "" {
		return ch, invalid("etag", "is required: the etag the record was read with, so two people who change it do not overwrite each other")
	}
	if ch.IfUpdated, err = etagTime(etag); err != nil {
		return ch, err
	}
	if ch.SetLabel = slices.Contains(paths, labelPath); ch.SetLabel {
		ch.Label = made
		if err := tenant.ValidateLabel(level, made); err != nil {
			return ch, fieldOf(labelPath, err)
		}
	}
	if ch.SetExpires = slices.Contains(paths, pathPreparedExpiry); ch.SetExpires {
		ch.Expires, err = c.preparedExpiry(ctx, p, given, ch.Now)
	}
	return ch, err
}

// failPreparedChange is failPrepared of a change. One of the expiry alone is
// refused for others' records too: a patient another prepared, or a study of
// another's under the patient.
func (c *core) failPreparedChange(d access.Decision, st tenant.Store, err error) error {
	return c.failPrepared(d, st, access.Facts{}, messageMaskedPreparedChange, fault.Precondition, err)
}

// UpdatePreparedPatient changes the label or the expiry of a waiting patient.
func (s preparedService) UpdatePreparedPatient(ctx context.Context, req *v1.UpdatePreparedPatientRequest) (*v1.UpdatePreparedPatientResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceUpdatePreparedPatientProcedure)
	if err != nil {
		return nil, err
	}
	details := maskDetails(req.GetUpdateMask().GetPaths())
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	ch, err := c.preparedChange(ctx, d, p, "patient", req.GetId(), preparedPatientMask, pathPreparedLabel, req.GetUpdateMask(), req.GetEtag(),
		req.GetLabel(), req.GetExpireTime())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.UpdatePreparedPatient(ctx, ch, changeEntry(d, access.Facts{Details: details}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failPreparedChange(d, st, err)
	}
	return &v1.UpdatePreparedPatientResponse{Patient: preparedPatientMessage(out)}, nil
}

// UpdatePreparedStudy changes the label or the expiry of a waiting study.
func (s preparedService) UpdatePreparedStudy(ctx context.Context, req *v1.UpdatePreparedStudyRequest) (*v1.UpdatePreparedStudyResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceUpdatePreparedStudyProcedure)
	if err != nil {
		return nil, err
	}
	details := maskDetails(req.GetUpdateMask().GetPaths())
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	ch, err := c.preparedChange(ctx, d, p, "study", req.GetId(), preparedStudyMask, pathPreparedStudy, req.GetUpdateMask(), req.GetEtag(),
		req.GetStudyLabel(), req.GetExpireTime())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.UpdatePreparedStudy(ctx, ch, changeEntry(d, access.Facts{Details: details}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failPreparedChange(d, st, err)
	}
	return &v1.UpdatePreparedStudyResponse{Study: preparedStudyFor(d, out)}, nil
}

// RemovePreparedPatient removes a waiting patient. Who made a record never
// changes, so a masked key's own is checked before the removal, which judges
// the rest in its transaction.
func (s preparedService) RemovePreparedPatient(ctx context.Context, req *v1.RemovePreparedPatientRequest) (*v1.RemovePreparedPatientResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceRemovePreparedPatientProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return nil, c.failIn(d, st, fieldOf("reason", err))
	}
	if _, err := ownedPatient(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Details: map[string]string{detailReason: req.GetReason()}}
	if _, err := p.RemovePreparedPatient(ctx, req.GetId(), changeEntry(d, facts), c.roleGuard(d, master.RoleWriter)); err != nil {
		return nil, c.failPrepared(d, st, facts, messageMaskedPreparedRemoval, fault.Precondition, err)
	}
	return &v1.RemovePreparedPatientResponse{}, nil
}

// RemovePreparedStudy removes a waiting study, as RemovePreparedPatient does a
// patient.
func (s preparedService) RemovePreparedStudy(ctx context.Context, req *v1.RemovePreparedStudyRequest) (*v1.RemovePreparedStudyResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceRemovePreparedStudyProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return nil, c.failIn(d, st, fieldOf("reason", err))
	}
	if _, err := ownedStudy(ctx, d, p, req.GetId()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Details: map[string]string{detailReason: req.GetReason()}}
	if _, err := p.RemovePreparedStudy(ctx, req.GetId(), changeEntry(d, facts), c.roleGuard(d, master.RoleWriter)); err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	return &v1.RemovePreparedStudyResponse{}, nil
}

// waitingRecord returns err, a lookup in the catalog by the stable id, with
// the reason PREPARED when a record prepared with the id still waits: the id
// is right, and nothing is archived for it yet. Any other error, and one of a
// record a masked key did not make, is returned as it is.
func waitingRecord(ctx context.Context, d access.Decision, p tenant.Pipeline, id string, err error) error {
	if id == "" || fault.KindOf(err) != fault.NotFound {
		return err
	}
	level, _ := tenant.CatalogIDLevel(id)
	state, maker := tenant.PreparedState(""), ""
	switch level {
	case "patient":
		if got, gerr := p.PreparedPatient(ctx, id); gerr == nil {
			state, maker = got.State, got.KeyID
		}
	case "study":
		if got, gerr := p.PreparedStudy(ctx, id); gerr == nil {
			state, maker = got.State, got.KeyID
		}
	}
	if state != tenant.PreparedWaiting || notYours(d, level, maker) != nil {
		return err
	}
	return codes.WithReason(fault.Wrap(fault.NotFound, err, "the "+level+" is prepared and waits for its first files; nothing is archived for it yet"),
		fault.ReasonPrepared, nil, 0)
}
