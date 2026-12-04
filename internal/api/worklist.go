// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// messageNoStep answers a step id the tenant does not have.
const messageNoStep = "the tenant has no worklist step with this id"

// messageWorklistMasked answers a masked key's change of how long the
// worklist keeps patients' values: how long originals are kept is a
// person's choice, as a storage quota is.
const messageWorklistMasked = "how long worklist steps are kept (worklist.keep, worklist.expire) is set by a person, never by a masked key"

// worklistService is WorklistService: a tenant's scheduled procedure steps,
// kept sealed in its store, which its DIMSE receivers answer.
type worklistService struct{ c *core }

var _ nopacsv1connect.WorklistServiceHandler = worklistService{}

// stepObject returns a step's id as an audit entry's object, recorded
// only when it is an id the server could have given.
func stepObject(id string) string { return jobObject(id) }

// stepMessage returns a step as the contract answers it to the caller of
// d; values set only when plain, its opened attributes, is given. Its
// removal time (worklist.expire after its start, while it waits) and its
// making time (an order is made shortly before its exam) tell when the
// patient is seen, so they are answered only to an operator whose key is
// not masked, as the values are.
func stepMessage(d access.Decision, s tenant.WorklistStep, plain *worklist.Step) *v1.WorklistStep {
	m := &v1.WorklistStep{Id: s.ID, Status: v1.WorklistStepStatus(word("WORKLIST_STEP_STATUS_", string(s.Status), v1.WorklistStepStatus_value)),
		Modality: s.Modality, StationAeTitles: s.Stations, UpdateTime: timestamppb.New(s.Updated), Etag: tenant.ETag(s.Updated), Arrived: !s.Arrived.IsZero()}
	if mayReadPaths(d) {
		m.CreateTime, m.RemoveTime = timestamppb.New(s.Created), timestamppb.New(s.RemoveAt)
	}
	if plain != nil {
		m.Attributes, m.StudyInstanceUid = plain.JSON, plain.StudyUID
		m.ScheduledStartDate, m.ScheduledStartTime = s.StartDate, s.StartTime
	}
	return m
}

// stepRow returns the row a step's attributes make for the tenant: its
// clear columns, join keys and sealed value; its status, times and removal
// are the caller's.
func (c *core) stepRow(ctx context.Context, d access.Decision, tenantName, id string, s worklist.Step) (tenant.WorklistStep, error) {
	ref, _ := d.Tenant()
	key, err := c.reg.UIDKey(ctx, tenantName)
	if err != nil {
		return tenant.WorklistStep{}, err
	}
	joinKey, asReceived := worklist.JoinKeys(key, s.StudyUID)
	clear(key)
	sealed, err := place.SealWorklistStep(c.keys, ref.ID, id, []byte(s.JSON))
	if err != nil {
		return tenant.WorklistStep{}, err
	}
	return tenant.WorklistStep{ID: id, Status: tenant.WorklistScheduled, Modality: s.Modality, Stations: s.Stations,
		StartDate: s.StartDate, StartTime: s.StartTime, JoinKey: joinKey, JoinKeyAsReceived: asReceived, Sealed: sealed}, nil
}

// stepRemoval returns when a waiting step of these attributes is removed:
// worklist.expire after its scheduled start, or, for a start that has
// already passed by that much, worklist.keep from now, so a late order
// still reaches its modality.
func (c *core) stepRemoval(ctx context.Context, p tenant.Pipeline, s worklist.Step, now time.Time) (time.Time, error) {
	v := c.values().OnTenant(p)
	expire, err := v.WorklistExpire(ctx)
	if err != nil {
		return time.Time{}, err
	}
	keep, err := v.WorklistKeep(ctx)
	if err != nil {
		return time.Time{}, err
	}
	at := tenant.ParseStartTime(s.StartDate, s.StartTime).Add(expire)
	if !at.After(now) {
		at = now.Add(keep)
	}
	return at, nil
}

// parseStep reads a request's attributes as a step, an Invalid error naming
// the field otherwise.
func parseStep(text string) (worklist.Step, error) {
	if strings.TrimSpace(text) == "" {
		return worklist.Step{}, invalid("attributes", "is required: the step's attributes as DICOM JSON")
	}
	s, err := worklist.ParseStep(text)
	if err != nil {
		return s, invalid("attributes", fault.Message(err))
	}
	return s, nil
}

// CreateStep adds a step to a tenant's worklist, sealed, and answers it
// without its values.
func (s worklistService) CreateStep(ctx context.Context, req *v1.CreateStepRequest) (*v1.CreateStepResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateStep)
}

// serveCreateStep serves CreateStep once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s worklistService) serveCreateStep(ctx context.Context, req *v1.CreateStepRequest) (*v1.CreateStepResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WorklistServiceCreateStepProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	// A request sent again with its id is answered the step the first made,
	// so a system that retries an order whose answer it lost makes no
	// second step a modality would be offered.
	if d, err = c.withIdempotencyKey(d, req, req.GetIdempotencyKey()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if first, err := c.repeatOf(ctx, d, st, req); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := c.repeatedStep(ctx, d, p, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return out, nil
	}
	step, err := parseStep(req.GetAttributes())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	id := c.newID()
	row, err := c.stepRow(ctx, d, req.GetTenant(), id, step)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	row.Created = now
	if row.RemoveAt, err = c.stepRemoval(ctx, p, step, now); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.CreateWorklistStep(ctx, row, changeEntry(d, access.Facts{Object: id, Details: map[string]string{detailModality: step.Modality}}),
		c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	resp := &v1.CreateStepResponse{Step: stepMessage(d, out, nil)}
	if !d.Masked() {
		resp.StudyInstanceUid = step.StudyUID
	}
	return resp, nil
}

// repeatedStep answers a repeated CreateStep as the first was answered: the
// step it made, without its values, and its Study Instance UID unless the
// key is masked, read from the sealed step. A step removed since answers
// not found.
func (c *core) repeatedStep(ctx context.Context, d access.Decision, p tenant.Pipeline, id string) (*v1.CreateStepResponse, error) {
	row, err := p.WorklistStep(ctx, id)
	if err != nil {
		return nil, stepError(err)
	}
	resp := &v1.CreateStepResponse{Step: stepMessage(d, row, nil)}
	if d.Masked() {
		return resp, nil
	}
	ref, _ := d.Tenant()
	plain, err := place.OpenWorklistStep(c.keys, ref.ID, row.ID, row.Sealed)
	if err != nil {
		return nil, err
	}
	opened, err := worklist.ParseStep(string(plain))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a kept step could not be read")
	}
	resp.StudyInstanceUid = opened.StudyUID
	return resp, nil
}

// UpdateStep replaces a step's attributes whole.
func (s worklistService) UpdateStep(ctx context.Context, req *v1.UpdateStepRequest) (*v1.UpdateStepResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WorklistServiceUpdateStepProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if master.ValidateID("id", req.GetId()) != nil {
		return nil, c.failIn(d, st, invalid("id", "is a step's id as CreateStep answered it"))
	}
	step, err := parseStep(req.GetAttributes())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	row, err := c.stepRow(ctx, d, req.GetTenant(), req.GetId(), step)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A change with IfUpdated set is made only while the stored step has it,
	// in the store's transaction.
	ifUpdated, err := etagTime(req.GetEtag())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	if row.RemoveAt, err = c.stepRemoval(ctx, p, step, now); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.UpdateWorklistStep(ctx, tenant.WorklistStepChange{Step: row, IfUpdated: ifUpdated, Now: now},
		changeEntry(d, access.Facts{Details: map[string]string{detailModality: step.Modality}}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failIn(d, st, stepError(err))
	}
	return &v1.UpdateStepResponse{Step: stepMessage(d, out, nil)}, nil
}

// stepError answers a step the tenant does not have with the contract's
// message.
func stepError(err error) error {
	if fault.KindOf(err) == fault.NotFound {
		return fault.Wrap(fault.NotFound, err, messageNoStep)
	}
	return err
}

// CancelStep cancels a step, removed worklist.keep later.
func (s worklistService) CancelStep(ctx context.Context, req *v1.CancelStepRequest) (*v1.CancelStepResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WorklistServiceCancelStepProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if master.ValidateID("id", req.GetId()) != nil {
		return nil, c.failIn(d, st, invalid("id", "is a step's id as CreateStep answered it"))
	}
	keep, err := c.values().OnTenant(p).WorklistKeep(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	out, err := p.SetWorklistStepStatus(ctx, tenant.WorklistStatusChange{ID: req.GetId(), Status: tenant.WorklistCanceled, RemoveAt: now.Add(keep), Now: now},
		changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failIn(d, st, stepError(err))
	}
	return &v1.CancelStepResponse{Step: stepMessage(d, out, nil)}, nil
}

// GetStep answers one step with its values, to an operator that is not a
// masked key (the requirement refuses one).
func (s worklistService) GetStep(ctx context.Context, req *v1.GetStepRequest) (*v1.GetStepResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.WorklistServiceGetStepProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if master.ValidateID("id", req.GetId()) != nil {
		return nil, c.failIn(d, st, invalid("id", "is a step's id as CreateStep answered it"))
	}
	if err := d.RefuseOriginals(); err != nil {
		return nil, c.failIn(d, st, err)
	}
	row, err := p.WorklistStep(ctx, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, stepError(err))
	}
	ref, _ := d.Tenant()
	plain, err := place.OpenWorklistStep(c.keys, ref.ID, row.ID, row.Sealed)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	opened, err := worklist.ParseStep(string(plain))
	if err != nil {
		return nil, c.failIn(d, st, fault.Wrap(fault.Internal, err, "a kept step could not be read"))
	}
	c.done(d, st)
	return &v1.GetStepResponse{Step: stepMessage(d, row, &opened)}, nil
}

// ListSteps answers a page of a tenant's steps without their values, and
// the counts by status.
func (s worklistService) ListSteps(ctx context.Context, req *v1.ListStepsRequest) (*v1.ListStepsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.WorklistServiceListStepsProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	status := tenant.WorklistStepStatus("")
	if req.GetStatus() != v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED {
		status = tenant.WorklistStepStatus(strings.ToLower(strings.TrimPrefix(req.GetStatus().String(), "WORKLIST_STEP_STATUS_")))
		if !status.Valid() {
			return nil, c.failIn(d, st, invalid("status", "is one of the contract's step statuses"))
		}
	}
	var items []tenant.WorklistStep
	next := ""
	if uid := req.GetStudyInstanceUid(); uid != "" {
		if err := tenant.ValidateStudyUID(uid); err != nil {
			return nil, c.failIn(d, st, fieldOf("study_instance_uid", err))
		}
		if req.GetPageToken() != "" {
			return nil, c.failIn(d, st, invalid("page_token", "is empty with study_instance_uid"))
		}
		if items, err = c.stepsOfStudy(ctx, d, p, req.GetTenant(), uid, status); err != nil {
			return nil, c.failIn(d, st, err)
		}
	} else if items, next, err = p.ListWorklistSteps(ctx, status, page); err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	counts, err := p.WorklistCounts(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	out := &v1.ListStepsResponse{Steps: make([]*v1.WorklistStep, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Steps = append(out.Steps, stepMessage(d, it, nil))
	}
	for _, s := range tenant.WorklistStepStatuses() {
		if n := counts[s]; n > 0 {
			out.Counts = append(out.Counts, &v1.WorklistStatusCount{
				Status: v1.WorklistStepStatus(word("WORKLIST_STEP_STATUS_", string(s), v1.WorklistStepStatus_value)), Steps: n})
		}
	}
	return out, nil
}
