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
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	// messageMaskedPrepared is the one answer of a masked key for every refusal
	// of a new record that depends on what the tenant holds. The tenant's log
	// keeps the real one.
	messageMaskedPrepared = "a record cannot be prepared with these labels: they are in use or held, or as many records wait as the tenant or the patient allows; " +
		"choose other labels or an earlier expiry, or ask a person"
	// messageMaskedPreparedChange is messageMaskedPrepared of a change.
	messageMaskedPreparedChange = "the prepared record cannot be changed so: the label is in use or held, the record no longer waits, its files are arriving, " +
		"or another record does not allow the expiry; choose another label or expiry, or ask a person"
	// messageMaskedPreparedRemoval is messageMaskedPrepared of a removal.
	messageMaskedPreparedRemoval = "the prepared patient cannot be removed: it no longer waits, a study waits under it, or its files are arriving; " +
		"remove the studies you prepared under it, or ask a person"
	// messageNoGivenLabels refuses a study no receiver would archive files
	// for: they would all be held.
	messageNoGivenLabels = "no enabled receiver of the tenant accepts given labels, so files of a prepared study would be held: " +
		"turn on accept_given_labels for the receiver they will arrive at"
)

// expiryTolerance is how far a request's expiry may be past its bounds, for a
// caller that counts from its own clock.
const expiryTolerance = time.Minute

// preparedService is PreparedService: the patients and studies prepared before
// their files arrive, kept beside the catalog in the tenant's store.
type preparedService struct{ c *core }

var _ nopacsv1connect.PreparedServiceHandler = preparedService{}

// preparedObject returns a prepared record's id as an audit entry's object,
// recorded only when it is an id of the level.
func preparedObject(level, id string) string {
	if tenant.ValidateCatalogID(level, id) != nil {
		return ""
	}
	return id
}

// preparedSources and preparedCauses are the contract's values of the port's.
var (
	preparedSources = map[tenant.PreparedSource]v1.PreparedSource{
		tenant.PreparedByAPI:      v1.PreparedSource_PREPARED_SOURCE_API,
		tenant.PreparedByUpload:   v1.PreparedSource_PREPARED_SOURCE_UPLOAD,
		tenant.PreparedByRetrieve: v1.PreparedSource_PREPARED_SOURCE_RETRIEVE,
	}
	preparedCauses = map[tenant.PreparedCause]v1.PreparedCause{
		tenant.PreparedNothingArrived:    v1.PreparedCause_PREPARED_CAUSE_NOTHING_ARRIVED,
		tenant.PreparedArchivedElsewhere: v1.PreparedCause_PREPARED_CAUSE_ARCHIVED_UNDER_OTHER_LABELS,
	}
	preparedStates = map[tenant.PreparedState]v1.PreparedState{
		tenant.PreparedWaiting: v1.PreparedState_PREPARED_STATE_WAITING,
		tenant.PreparedFilled:  v1.PreparedState_PREPARED_STATE_FILLED,
		tenant.PreparedExpired: v1.PreparedState_PREPARED_STATE_EXPIRED,
	}
)

// preparedPatientMessage returns a prepared patient as the contract writes it.
func preparedPatientMessage(p tenant.PreparedPatient) *v1.PreparedPatient {
	return &v1.PreparedPatient{Id: p.ID, Label: p.Label, State: preparedStates[p.State], Cause: preparedCauses[p.Cause], Source: preparedSources[p.Source],
		CreateTime: timestamp(p.Created), UpdateTime: timestamp(p.Updated), ExpireTime: timestamp(p.Expires), FillTime: timestamp(p.Filled),
		Etag: tenant.ETag(p.Updated)}
}

// preparedStudyMessage returns a prepared study as the contract writes it.
func preparedStudyMessage(s tenant.PreparedStudy) *v1.PreparedStudy {
	return &v1.PreparedStudy{Id: s.ID, PatientId: s.PatientID, PatientLabel: s.PatientLabel, StudyLabel: s.Label, State: preparedStates[s.State],
		Cause: preparedCauses[s.Cause], Source: preparedSources[s.Source], UidGiven: s.UIDGiven, CreateTime: timestamp(s.Created),
		UpdateTime: timestamp(s.Updated), ExpireTime: timestamp(s.Expires), FillTime: timestamp(s.Filled), Etag: tenant.ETag(s.Updated)}
}

// preparedStudyFor is preparedStudyMessage for the caller of d. A masked key
// is not told the id of any study's patient: it may be one another prepared,
// and to leave out only that id would tell which are.
func preparedStudyFor(d access.Decision, s tenant.PreparedStudy) *v1.PreparedStudy {
	m := preparedStudyMessage(s)
	if ownPrepared(d) != "" {
		m.PatientId = ""
	}
	return m
}

// preparedEventMessage sets m's payload when p is a prepared record's event;
// it leaves m as it is otherwise.
func preparedEventMessage(m *v1.Event, p tenant.EventPayload) {
	q, ok := p.(*tenant.PreparedRecordChanged)
	if !ok {
		return
	}
	c := &v1.PreparedRecordChanged{PatientId: q.PatientID, StudyId: q.StudyID, PatientLabel: q.PatientLabel, StudyLabel: q.StudyLabel,
		Source: preparedSources[q.Source], UidGiven: q.UIDGiven, ExpireTime: timestamp(time.UnixMicro(q.Expires)), Cause: preparedCauses[q.Cause]}
	switch q.EventType() {
	case tenant.EventStudyPrepared:
		m.Payload = &v1.Event_StudyPrepared{StudyPrepared: c}
	case tenant.EventStudyFilled:
		m.Payload = &v1.Event_StudyFilled{StudyFilled: c}
	case tenant.EventPreparedExpired:
		m.Payload = &v1.Event_PreparedExpired{PreparedExpired: c}
	case tenant.EventPreparedRemoved:
		m.Payload = &v1.Event_PreparedRemoved{PreparedRemoved: c}
	default:
		m.Payload = &v1.Event_PreparedChanged{PreparedChanged: c}
	}
}

// ownPrepared is the id of the key a caller's prepared records are bounded to:
// a masked key's own, and empty for anyone else. What another prepared may
// carry labels and a UID of its choosing, which such a key is not told of.
func ownPrepared(d access.Decision) string {
	if d.Masked() {
		return callerKeyID(d)
	}
	return ""
}

// notYours is the not found of a record a masked key did not make, the same as
// of one the tenant does not hold; nil for one the caller may act on.
func notYours(d access.Decision, level, maker string) error {
	if own := ownPrepared(d); own != "" && own != maker {
		return tenant.PreparedNotFound(level)
	}
	return nil
}

// preparedExpiry returns when a record of a request made at now expires: the
// time given, or the tenant's prepared.expire from now for none.
func (c *core) preparedExpiry(ctx context.Context, p tenant.Pipeline, given *timestamppb.Timestamp, now time.Time) (time.Time, error) {
	if given == nil {
		wait, err := c.values().OnTenant(p).PreparedExpire(ctx)
		return now.Add(wait), err
	}
	at := given.AsTime().Truncate(time.Microsecond)
	if given.CheckValid() != nil || at.Before(now.Add(settings.MinPreparedExpire-expiryTolerance)) ||
		at.After(now.Add(settings.MaxPreparedExpire+expiryTolerance)) {
		return time.Time{}, invalid("expire_time", "is 1 day to 3650 days from now; absent for the tenant's prepared.expire")
	}
	return at, nil
}

// preparedLimits returns the expiry of a new record and the most of its kind
// the tenant may hold waiting.
func (c *core) preparedLimits(ctx context.Context, p tenant.Pipeline, given *timestamppb.Timestamp, now time.Time) (time.Time, int64, error) {
	expires, err := c.preparedExpiry(ctx, p, given, now)
	if err != nil {
		return expires, 0, err
	}
	most, err := c.values().OnTenant(p).PreparedMaxWaiting(ctx)
	return expires, int64(most), err
}

// failPrepared records, with the facts, and answers a refused create, change
// or removal of a prepared record. A masked key is told only message for a refusal that depends on what
// the tenant holds: which label is taken, by an archived patient, a prepared
// one or a correction, is what others filed. The tenant's log keeps the real
// refusal.
func (c *core) failPrepared(d access.Decision, st tenant.Store, facts access.Facts, message string, kind fault.Kind, err error) error {
	switch fault.KindOf(err) {
	case fault.Conflict, fault.Precondition:
	default:
		return c.failWith(d, st, facts, err)
	}
	ref, _ := d.Tenant()
	if reason, _ := access.RefusedAtChange(err); reason != "" || !d.Masked() || c.writable(ref.Name) != nil {
		return c.failWith(d, st, facts, err)
	}
	outcome, reason := outcomeOf(err)
	c.record(d, st, outcome, reason, facts)
	return c.toAPI(d, fault.New(kind, message))
}

// acceptsGivenLabels reports whether an enabled receiver of the tenant
// archives files under given labels.
func acceptsGivenLabels(ctx context.Context, p tenant.Pipeline) (bool, error) {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rs, next, err := p.ListReceivers(ctx, page)
		if err != nil {
			return false, err
		}
		for _, r := range rs {
			if r.Enabled && r.AcceptGivenLabels {
				return true, nil
			}
		}
		if next == "" {
			return false, nil
		}
		page.Cursor = next
	}
}

// CreatePreparedPatient prepares a patient of a tenant.
func (s preparedService) CreatePreparedPatient(ctx context.Context, req *v1.CreatePreparedPatientRequest) (*v1.CreatePreparedPatientResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.servePatient)
}

// servePatient serves CreatePreparedPatient once; racing serves it again after
// a race lost to another request with its idempotency key.
func (s preparedService) servePatient(ctx context.Context, req *v1.CreatePreparedPatientRequest) (*v1.CreatePreparedPatientResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceCreatePreparedPatientProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	d, first, err := c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), false)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if first != "" {
		got, err := p.PreparedPatient(ctx, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreatePreparedPatientResponse{Patient: preparedPatientMessage(got)}, nil
	}
	if err := tenant.ValidateLabel("patient", req.GetLabel()); err != nil {
		return nil, c.failIn(d, st, fieldOf("label", err))
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	expires, most, err := c.preparedLimits(ctx, p, req.GetExpireTime(), now)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	n := tenant.NewPreparedPatient{ID: tenant.NewPatientID(), Label: req.GetLabel(), Source: tenant.PreparedByAPI, KeyID: callerKeyID(d),
		Expires: expires, MaxWaiting: most, Now: now}
	out, err := p.CreatePreparedPatient(ctx, n, changeEntry(d, access.Facts{Object: n.ID}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failPrepared(d, st, access.Facts{}, messageMaskedPrepared, fault.Conflict, err)
	}
	return &v1.CreatePreparedPatientResponse{Patient: preparedPatientMessage(out)}, nil
}

// CreatePreparedStudy prepares a study of a tenant, and its patient when the
// tenant has none of the label.
func (s preparedService) CreatePreparedStudy(ctx context.Context, req *v1.CreatePreparedStudyRequest) (*v1.CreatePreparedStudyResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveStudy)
}

// serveStudy is servePatient of CreatePreparedStudy.
func (s preparedService) serveStudy(ctx context.Context, req *v1.CreatePreparedStudyRequest) (*v1.CreatePreparedStudyResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.PreparedServiceCreatePreparedStudyProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if req.GetStudyInstanceUid() != "" {
		// The check refused a masked key this first; it holds here even if that
		// rule moves.
		if err := d.RefuseOriginals(); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	key, err := c.reg.UIDKey(ctx, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	defer clear(key)
	d, first, err := c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), false)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if first != "" {
		got, err := p.PreparedStudy(ctx, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return createdStudy(d, key, got), nil
	}
	n, err := c.newPreparedStudy(ctx, d, p, req, key)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.CreatePreparedStudy(ctx, n, changeEntry(d, access.Facts{Object: n.ID}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		return nil, c.failPrepared(d, st, access.Facts{}, messageMaskedPrepared, fault.Conflict, err)
	}
	return createdStudy(d, key, out), nil
}

// createdStudy answers a study prepared with the UID the server made for it;
// none for one whose UID was given, by its maker or since by its files. The
// minted UID is made again from the id, so it is kept nowhere.
func createdStudy(d access.Decision, uidKey []byte, s tenant.PreparedStudy) *v1.CreatePreparedStudyResponse {
	out := &v1.CreatePreparedStudyResponse{Study: preparedStudyFor(d, s)}
	if !s.UIDGiven {
		out.StudyInstanceUid = prepared.Mint(uidKey, s.ID)
	}
	return out
}

// newPreparedStudy reads a request into the study the store takes, its UID
// given or minted under the tenant's UID key. Nothing it answers repeats the
// UID.
func (c *core) newPreparedStudy(ctx context.Context, d access.Decision, p tenant.Pipeline, req *v1.CreatePreparedStudyRequest, uidKey []byte) (tenant.NewPreparedStudy, error) {
	n := tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(), PatientLabel: req.GetPatientLabel(), Label: req.GetStudyLabel(),
		UIDGiven: req.GetStudyInstanceUid() != "", Source: tenant.PreparedByAPI, KeyID: callerKeyID(d), OwnKey: ownPrepared(d),
		MaxUnderPatient: tenant.MaxStudiesUnderPatient, Now: c.now().UTC().Truncate(time.Microsecond)}
	if err := tenant.ValidateLabel("patient", n.PatientLabel); err != nil {
		return n, fieldOf("patient_label", err)
	}
	if n.Label != "" {
		if err := tenant.ValidateLabel("study", n.Label); err != nil {
			return n, fieldOf("study_label", err)
		}
	}
	uid := req.GetStudyInstanceUid()
	if !n.UIDGiven {
		uid = prepared.Mint(uidKey, n.ID)
	}
	var err error
	if n.UID, err = prepared.UID(uidKey, uid); err != nil {
		return n, fieldOf("study_instance_uid", err)
	}
	if n.Expires, n.MaxWaiting, err = c.preparedLimits(ctx, p, req.GetExpireTime(), n.Now); err != nil {
		return n, err
	}
	accepts, err := acceptsGivenLabels(ctx, p)
	if err == nil && !accepts {
		err = tenant.Precondition(messageNoGivenLabels)
	}
	return n, err
}

// GetPreparedPatient answers one prepared patient.
func (s preparedService) GetPreparedPatient(ctx context.Context, req *v1.GetPreparedPatientRequest) (*v1.GetPreparedPatientResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.PreparedServiceGetPreparedPatientProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	got, err := ownedPatient(ctx, d, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetPreparedPatientResponse{Patient: preparedPatientMessage(got)}, nil
}

// GetPreparedStudy answers one prepared study, without its UID.
func (s preparedService) GetPreparedStudy(ctx context.Context, req *v1.GetPreparedStudyRequest) (*v1.GetPreparedStudyResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.PreparedServiceGetPreparedStudyProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	got, err := ownedStudy(ctx, d, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetPreparedStudyResponse{Study: preparedStudyFor(d, got)}, nil
}

// ownedPatient returns the prepared patient of the id, one the caller may be
// told of.
func ownedPatient(ctx context.Context, d access.Decision, p tenant.Pipeline, id string) (tenant.PreparedPatient, error) {
	got, err := p.PreparedPatient(ctx, id)
	if err == nil {
		err = notYours(d, "patient", got.KeyID)
	}
	return got, fieldOf("id", err)
}

// ownedStudy is ownedPatient of a study.
func ownedStudy(ctx context.Context, d access.Decision, p tenant.Pipeline, id string) (tenant.PreparedStudy, error) {
	got, err := p.PreparedStudy(ctx, id)
	if err == nil {
		err = notYours(d, "study", got.KeyID)
	}
	return got, fieldOf("id", err)
}

// preparedFilter reads a list's filter.
func preparedFilter(d access.Decision, state v1.PreparedState, patient string) (tenant.PreparedFilter, error) {
	f := tenant.PreparedFilter{PatientLabel: patient, KeyID: ownPrepared(d)}
	if state != v1.PreparedState_PREPARED_STATE_UNSPECIFIED {
		f.State = tenant.PreparedState(strings.ToLower(strings.TrimPrefix(state.String(), "PREPARED_STATE_")))
		if f.State.Validate() != nil {
			return f, invalid("state", "is one of the contract's prepared states")
		}
	}
	if patient != "" {
		if err := tenant.ValidateLabel("patient", patient); err != nil {
			return f, fieldOf("patient_label", err)
		}
	}
	return f, nil
}

// ListPreparedPatients answers a page of a tenant's prepared patients.
func (s preparedService) ListPreparedPatients(ctx context.Context, req *v1.ListPreparedPatientsRequest) (*v1.ListPreparedPatientsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.PreparedServiceListPreparedPatientsProcedure)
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
	f, err := preparedFilter(d, req.GetState(), req.GetPatientLabel())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListPreparedPatients(ctx, f, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListPreparedPatientsResponse{Patients: make([]*v1.PreparedPatient, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Patients = append(out.Patients, preparedPatientMessage(it))
	}
	return out, nil
}

// ListPreparedStudies answers a page of a tenant's prepared studies.
func (s preparedService) ListPreparedStudies(ctx context.Context, req *v1.ListPreparedStudiesRequest) (*v1.ListPreparedStudiesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.PreparedServiceListPreparedStudiesProcedure)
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
	f, err := preparedFilter(d, req.GetState(), req.GetPatientLabel())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListPreparedStudies(ctx, f, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListPreparedStudiesResponse{Studies: make([]*v1.PreparedStudy, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Studies = append(out.Studies, preparedStudyFor(d, it))
	}
	return out, nil
}
