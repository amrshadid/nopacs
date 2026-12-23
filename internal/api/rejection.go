// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// rejectionService is RejectionService: the rejection notes a tenant
// received under a receiver's policy (tenant.Rejections), and their undo.
type rejectionService struct{ c *core }

var _ nopacsv1connect.RejectionServiceHandler = rejectionService{}

// rejections returns st's rejections.
func rejections(st tenant.Store) (tenant.Rejections, error) {
	rs, ok := st.(tenant.Rejections)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no rejections")
	}
	return rs, nil
}

// errNoRejection answers an id the tenant does not hold, and every request
// of a masked key: a rejection's targets and caller cover rows a masked key
// may not see.
var errNoRejection = fault.New(fault.NotFound, "the tenant has no rejection with this id")

// errNoRejectionShown is errNoRejection for a list, which names no id.
var errNoRejectionShown = fault.New(fault.NotFound, "the tenant has no rejection this key is shown: a masked key is shown none")

// The contract's rejection titles, states and outcomes.
var (
	rejectionTitles = map[tenant.RejectionTitle]v1.RejectionTitle{
		tenant.TitleQuality:       v1.RejectionTitle_REJECTION_TITLE_QUALITY,
		tenant.TitlePatientSafety: v1.RejectionTitle_REJECTION_TITLE_PATIENT_SAFETY,
		tenant.TitleWorklist:      v1.RejectionTitle_REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY,
		tenant.TitleRetention:     v1.RejectionTitle_REJECTION_TITLE_RETENTION_EXPIRED,
		tenant.TitleWithdrawn:     v1.RejectionTitle_REJECTION_TITLE_WITHDRAWN,
	}
	rejectionScopes = map[tenant.RejectionScope]v1.RejectionScope{
		tenant.ScopeReceiver: v1.RejectionScope_REJECTION_SCOPE_RECEIVER,
		tenant.ScopeTenant:   v1.RejectionScope_REJECTION_SCOPE_TENANT,
	}
	rejectionStates = map[tenant.RejectionState]v1.RejectionState{
		tenant.RejectionApplying: v1.RejectionState_REJECTION_STATE_APPLYING,
		tenant.RejectionApplied:  v1.RejectionState_REJECTION_STATE_APPLIED,
		tenant.RejectionUndone:   v1.RejectionState_REJECTION_STATE_UNDONE,
		tenant.RejectionIgnored:  v1.RejectionState_REJECTION_STATE_IGNORED,
	}
	rejectionOutcomes = map[tenant.RejectionOutcome]v1.RejectionOutcome{
		tenant.RejectionPending:          v1.RejectionOutcome_REJECTION_OUTCOME_PENDING,
		tenant.RejectionTargetApplied:    v1.RejectionOutcome_REJECTION_OUTCOME_APPLIED,
		tenant.RejectionNotFound:         v1.RejectionOutcome_REJECTION_OUTCOME_NOT_FOUND,
		tenant.RejectionOtherStudy:       v1.RejectionOutcome_REJECTION_OUTCOME_OTHER_STUDY,
		tenant.RejectionOtherReceiver:    v1.RejectionOutcome_REJECTION_OUTCOME_OTHER_RECEIVER,
		tenant.RejectionHeld:             v1.RejectionOutcome_REJECTION_OUTCOME_HELD,
		tenant.RejectionRetentionMinimum: v1.RejectionOutcome_REJECTION_OUTCOME_RETENTION_MINIMUM,
		tenant.RejectionTargetUndone:     v1.RejectionOutcome_REJECTION_OUTCOME_UNDONE,
		tenant.RejectionBlocked:          v1.RejectionOutcome_REJECTION_OUTCOME_BLOCKED,
	}
)

// rejectionCountsMessage returns counts by outcome in the contract's order,
// leaving out those of none and the targets not yet decided.
func rejectionCountsMessage(counts map[tenant.RejectionOutcome]int64) []*v1.RejectionOutcomeCount {
	out := []*v1.RejectionOutcomeCount{}
	for _, o := range tenant.RejectionOutcomes() {
		if n := counts[o]; n > 0 && o != tenant.RejectionUndecided {
			out = append(out, &v1.RejectionOutcomeCount{Outcome: rejectionOutcomes[o], Count: n})
		}
	}
	return out
}

// rejectionMessage returns a rejection as the contract writes it.
func rejectionMessage(r tenant.Rejection) *v1.Rejection {
	return &v1.Rejection{Id: r.ID, Title: rejectionTitles[r.Title], NoteInstanceUid: r.NoteInstanceUID, Receiver: r.Receiver,
		CallerAeTitle: r.Caller.CallingAETitle, CallerKeyId: r.Caller.KeyID, CallerAddress: r.Caller.Address,
		State: rejectionStates[r.State], IgnoredReason: r.IgnoredReason, Counts: rejectionCountsMessage(r.Counts),
		CorrectionIds: append([]string{}, r.Corrections...), Received: timestamp(r.Received), Changed: timestamp(r.Changed),
		CallerCertificateSha256: r.Caller.CertificateSHA256}
}

// rejectionTargetMessage returns a target as the contract writes it.
func rejectionTargetMessage(t tenant.RejectionTarget) *v1.RejectionTarget {
	return &v1.RejectionTarget{Level: "instance", Uid: t.Ref.InstanceUID, PatientLabel: t.Path.Patient, StudyLabel: t.Path.Study,
		SeriesLabel: t.Path.Series, Outcome: rejectionOutcomes[t.Outcome], CorrectionId: t.Correction}
}

// rejectionEventMessage sets m's payload when p is a rejection's event; it
// leaves m as it is otherwise.
func rejectionEventMessage(m *v1.Event, p tenant.EventPayload) {
	r, ok := p.(*tenant.RejectionChanged)
	if !ok {
		return
	}
	c := &v1.RejectionChanged{RejectionId: r.Rejection, Title: rejectionTitles[r.Title], Receiver: r.Receiver, StudyLabel: r.StudyLabel,
		State: rejectionStates[r.State], IgnoredReason: r.Ignored, Counts: rejectionCountsMessage(r.Counts)}
	switch r.EventType() {
	case tenant.EventRejectionReceived:
		m.Payload = &v1.Event_RejectionReceived{RejectionReceived: c}
	case tenant.EventRejectionIgnored:
		m.Payload = &v1.Event_RejectionIgnored{RejectionIgnored: c}
	case tenant.EventRejectionWithdrawn:
		m.Payload = &v1.Event_RejectionWithdrawn{RejectionWithdrawn: c}
	case tenant.EventRejectionExpired:
		m.Payload = &v1.Event_RejectionExpired{RejectionExpired: c}
	default:
		m.Payload = &v1.Event_RejectionApplied{RejectionApplied: c}
	}
}

// rejectionsFor answers the tenant's rejections for d, NotFound to a masked
// key.
func (c *core) rejectionsFor(d access.Decision, st tenant.Store) (tenant.Rejections, error) {
	if d.Masked() {
		return nil, errNoRejection
	}
	return rejections(st)
}

// ListRejections answers a page of the tenant's rejections, newest first.
func (s rejectionService) ListRejections(ctx context.Context, req *v1.ListRejectionsRequest) (*v1.ListRejectionsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RejectionServiceListRejectionsProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if d.Masked() {
		return nil, c.failIn(d, st, errNoRejectionShown)
	}
	rs, err := rejections(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := rs.ListRejections(ctx, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	out := &v1.ListRejectionsResponse{Rejections: []*v1.Rejection{}, NextPageToken: next}
	for _, r := range items {
		out.Rejections = append(out.Rejections, rejectionMessage(r))
	}
	c.done(d, st)
	return out, nil
}

// GetRejection answers one rejection with a page of its targets, in the
// note's order; the page token is the place of the last target answered.
func (s rejectionService) GetRejection(ctx context.Context, req *v1.GetRejectionRequest) (*v1.GetRejectionResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RejectionServiceGetRejectionProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if tenant.ValidateCorrectionID(req.GetId()) != nil {
		return nil, c.failIn(d, st, errNoRejection)
	}
	limit := int(req.GetPageSize())
	switch {
	case limit < 0:
		return nil, c.failIn(d, st, invalid("page_size", "is 0 to 1000"))
	case limit == 0:
		limit = 100
	case limit > tenant.MaxRejectionTargetPage:
		limit = tenant.MaxRejectionTargetPage
	}
	after := 0
	if tok := req.GetPageToken(); tok != "" {
		n, err := strconv.Atoi(tok)
		if err != nil || n < 1 || n > tenant.MaxRejectionTargets || strconv.Itoa(n) != tok {
			return nil, c.failIn(d, st, invalid("page_token", "is a token a page of this rejection gave"))
		}
		after = n
	}
	rs, err := c.rejectionsFor(d, st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	r, err := rs.Rejection(ctx, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	targets, err := rs.RejectionTargets(ctx, r.ID, after, limit)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.GetRejectionResponse{Rejection: rejectionMessage(r), Targets: []*v1.RejectionTarget{}}
	for _, t := range targets {
		out.Targets = append(out.Targets, rejectionTargetMessage(t))
	}
	if len(targets) == limit && int64(targets[len(targets)-1].Ord) < r.Total() {
		out.NextPageToken = strconv.Itoa(targets[len(targets)-1].Ord)
	}
	c.done(d, st)
	return out, nil
}

// UndoRejection undoes every delete the rejection made, through the
// corrections' own undo, and records it undone; one undone already is
// answered as it is.
func (s rejectionService) UndoRejection(ctx context.Context, req *v1.UndoRejectionRequest) (*v1.UndoRejectionResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RejectionServiceUndoRejectionProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: map[string]string{}}
	if tenant.ValidateCorrectionID(req.GetId()) != nil {
		return nil, c.failWith(d, st, facts, errNoRejection)
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return nil, c.failWith(d, st, facts, fieldOf("reason", err))
	}
	facts.Details[detailReason], facts.Details["rejection"] = req.GetReason(), req.GetId()
	rs, err := c.rejectionsFor(d, st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	e, release, err := c.engine(ctx, req.GetTenant(), st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	defer release()
	undos := 0
	out, err := e.UndoRejection(ctx, rs, req.GetId(), req.GetReason(), func(_ tenant.Rejection, correction string, _ time.Time) master.AuditEntry {
		f := facts
		if correction != "" {
			f.Object = "correction/" + correction
		}
		a := changeEntry(d, f)
		if undos++; undos > 1 {
			// One request claims its idempotency key once: the entries of
			// its later undos carry none.
			a.ClaimFingerprint = ""
			delete(a.Details, master.DetailClientRequestID)
		}
		return a
	}, c.roleGuard(d, master.RoleWriter))
	switch {
	case err != nil && fault.KindOf(err) == fault.NotFound:
		return nil, c.failWith(d, st, facts, err)
	case err != nil:
		return nil, c.failWith(d, st, facts, correctionError(err))
	}
	if undos == 0 {
		// The rejection was undone already: nothing changed, so no entry
		// went with a store write, and the request is audited as a read is.
		c.record(d, st, master.OutcomeDone, "", facts)
	}
	return &v1.UndoRejectionResponse{Rejection: rejectionMessage(out)}, nil
}
