// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// studyLinkService is StudyLinkService: links that let their holder's viewer
// read one study over DICOMweb.
type studyLinkService struct{ c *core }

var _ nopacsv1connect.StudyLinkServiceHandler = studyLinkService{}

// detailStudyID is the stable id of the study a link opens, the one thing a
// making's entry says of it: never a label or an identifier of a patient.
const detailStudyID = "study_id"

// messageStudyLinksOff refuses a link while the tenant has them off: it names
// the setting and who turns it on.
const messageStudyLinksOff = "study links are off for this tenant, so none is made and none answers: an admin of the tenant turns them on by setting study-link.enabled to true"

// CreateStudyLink makes a link to one study and answers its token once.
func (s studyLinkService) CreateStudyLink(ctx context.Context, req *v1.CreateStudyLinkRequest) (*v1.CreateStudyLinkResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.StudyLinkServiceCreateStudyLinkProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	owner := d.Principal().KeyID()
	if owner == "" {
		return nil, fail(tenant.Precondition("a study link is made by a key, which revoking ends; the local socket's caller holds none, so it uses a key to make one"))
	}
	if err := checkDescription(req.GetDescription()); err != nil {
		return nil, fail(err)
	}
	values := c.values().OnTenant(st)
	on, err := values.StudyLinksEnabled(ctx)
	if err != nil {
		return nil, fail(err)
	}
	if !on {
		return nil, fail(tenant.Precondition(messageStudyLinksOff))
	}
	life, err := values.StudyLinkLifetime(ctx)
	if err != nil {
		return nil, fail(err)
	}
	if asked := req.GetLifetime(); asked != nil {
		most := life
		if life = asked.AsDuration(); asked.CheckValid() != nil || life < settings.MinStudyLinkLifetime || life > most {
			return nil, fail(invalid("lifetime", "is from 1m to the tenant's study-link.lifetime, "+most.String()))
		}
	}
	per, err := values.StudyLinksPerKey(ctx)
	if err != nil {
		return nil, fail(err)
	}
	study, err := studyToLink(ctx, d, p, st, req.GetStudy(), req.GetStudyUid())
	if err != nil {
		return nil, fail(err)
	}
	now := c.now()
	token, hash := newStudyLinkToken()
	l := tenant.NewStudyLink{ID: randid.ID(), OwnerKey: owner, StudyID: study.ID, StudyUID: study.StudyUID, Expires: now.Add(life),
		TokenSHA256: hash, Masked: d.Masked(), Description: req.GetDescription(), MaxPerOwner: per}
	got, err := p.CreateStudyLink(ctx, l, now, changeEntry(d, access.Facts{Object: l.ID, Details: map[string]string{detailStudyID: study.ID}}))
	if err != nil {
		return nil, fail(err)
	}
	return &v1.CreateStudyLinkResponse{Link: studyLinkMessage(got, &study, now), Token: token,
		LinkPath: StudyLinkPath(req.GetTenant(), token), TenantPath: tenantWebPath(req.GetTenant())}, nil
}

// studyToLink returns the study a request names, by its labels or by its
// Study Instance UID. A study a masked key may not see is NotFound, as one
// the tenant lacks: a link made of it would open nothing, and any other
// answer would tell the key that it is there.
func studyToLink(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, ref, uid string) (tenant.CatalogStudy, error) {
	var (
		study tenant.CatalogStudy
		err   error
	)
	switch {
	case (ref == "") == (uid == ""):
		return study, invalid("study", "or study_uid names the study, one of the two")
	case ref != "":
		study, err = studyOfRef(ctx, p, st, ref)
	default:
		study, err = studyOfUID(ctx, p, uid)
	}
	if err != nil {
		return study, err
	}
	if d.Masked() && study.AsReceived {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	return study, nil
}

// studyOfRef returns the study of patient/study by labels.
func studyOfRef(ctx context.Context, p tenant.Pipeline, st tenant.Store, ref string) (tenant.CatalogStudy, error) {
	patient, study, ok := strings.Cut(ref, "/")
	if !ok || labelField("study", patient) != nil || labelField("study", study) != nil {
		return tenant.CatalogStudy{}, invalid("study", "is patient/study by the archive's labels")
	}
	got, err := p.CatalogStudy(ctx, patient, study)
	if fault.KindOf(err) == fault.NotFound {
		return got, relabeled(ctx, st, label.Path{Patient: patient, Study: study}, fault.Wrap(fault.NotFound, err, messageNoStudy))
	}
	return got, err
}

// studyOfUID returns the study of a Study Instance UID.
func studyOfUID(ctx context.Context, p tenant.Pipeline, uid string) (tenant.CatalogStudy, error) {
	labels, err := p.CatalogLabels(ctx, uid, nil)
	if err != nil {
		return tenant.CatalogStudy{}, fieldOf("study_uid", err)
	}
	if labels.Study == nil {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	got, err := p.CatalogStudy(ctx, labels.Study.PatientLabel, labels.Study.StudyLabel)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoStudy)
	}
	return got, err
}

// studyLinkMessage returns a link as the contract writes it, with the study
// it opens as the catalog holds it, nil when it opens none the caller may
// know of.
func studyLinkMessage(l tenant.StudyLink, study *tenant.CatalogStudy, now time.Time) *v1.StudyLink {
	m := &v1.StudyLink{Id: l.ID, State: v1.StudyLinkState_STUDY_LINK_STATE_OPEN, StudyId: l.StudyID, CreateTime: timestamp(l.Created),
		ExpireTime: timestamp(l.Expires), RevokeTime: timestamp(l.Revoked), Description: l.Description, KeyId: l.OwnerKey, Masked: l.Masked}
	switch {
	case !l.Revoked.IsZero():
		m.State = v1.StudyLinkState_STUDY_LINK_STATE_REVOKED
	case !l.Open(now):
		m.State = v1.StudyLinkState_STUDY_LINK_STATE_EXPIRED
	}
	if study != nil {
		m.Study, m.StudyUid = labelPath(study.PatientLabel, study.Label), study.StudyUID
	}
	return m
}

// answered returns l as the caller of d is answered it: with its study,
// unless the tenant no longer holds it or d's masked key may not see it. Such
// a key is not told the description either: a person wrote it about the study.
func (s studyLinkService) answered(ctx context.Context, d access.Decision, p tenant.Pipeline, l tenant.StudyLink) (*v1.StudyLink, error) {
	study, err := tenant.StudyOfLink(ctx, p, l)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return studyLinkMessage(l, nil, s.c.now()), nil
	case err != nil:
		return nil, err
	case d.Masked() && study.AsReceived:
		l.Description = ""
		return studyLinkMessage(l, nil, s.c.now()), nil
	}
	return studyLinkMessage(l, &study, s.c.now()), nil
}

// visible returns the link of id when the caller may see it (its own, or any
// for admin on the tenant), and NotFound otherwise, so a key learns nothing
// of another key's links.
func (s studyLinkService) visible(ctx context.Context, d access.Decision, p tenant.StudyLinks, id string) (tenant.StudyLink, error) {
	if err := tenant.ValidateStudyLinkID(id); err != nil {
		return tenant.StudyLink{}, fieldOf("id", err)
	}
	l, err := p.StudyLink(ctx, id)
	if err != nil {
		return tenant.StudyLink{}, err
	}
	if own := d.Principal().KeyID(); (own == "" || own != l.OwnerKey) && !tenantAdmin(d) {
		return tenant.StudyLink{}, tenant.StudyLinkNotFound()
	}
	return l, nil
}

// GetStudyLink answers a link.
func (s studyLinkService) GetStudyLink(ctx context.Context, req *v1.GetStudyLinkRequest) (*v1.GetStudyLinkResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.StudyLinkServiceGetStudyLinkProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	l, err := s.visible(ctx, d, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	m, err := s.answered(ctx, d, p, l)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: l.ID})
	return &v1.GetStudyLinkResponse{Link: m}, nil
}

// ListStudyLinks answers a page of the links the caller may see.
func (s studyLinkService) ListStudyLinks(ctx context.Context, req *v1.ListStudyLinksRequest) (*v1.ListStudyLinksResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.StudyLinkServiceListStudyLinksProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, fail(err)
	}
	f := tenant.StudyLinkFilter{OwnerKey: req.GetKeyId(), IncludeEnded: req.GetIncludeEnded(), Now: c.now()}
	if f.OwnerKey != "" {
		if err := keyID("key_id", f.OwnerKey); err != nil {
			return nil, fail(err)
		}
	}
	if own := d.Principal().KeyID(); !tenantAdmin(d) {
		switch f.OwnerKey {
		case "":
			f.OwnerKey = own
		case own:
		default:
			return nil, fail(fault.New(fault.Denied, access.MessageDenied))
		}
	}
	if req.GetStudy() != "" {
		study, err := studyToLink(ctx, d, p, st, req.GetStudy(), "")
		if err != nil {
			return nil, fail(err)
		}
		f.StudyID = study.ID
	}
	got, next, err := p.ListStudyLinks(ctx, f, page)
	if err != nil {
		return nil, fail(listError(err, page.Cursor))
	}
	out := &v1.ListStudyLinksResponse{NextPageToken: next}
	for _, l := range got {
		m, err := s.answered(ctx, d, p, l)
		if err != nil {
			return nil, fail(err)
		}
		out.Links = append(out.Links, m)
	}
	c.done(d, st)
	return out, nil
}

// RevokeStudyLink ends a link now.
func (s studyLinkService) RevokeStudyLink(ctx context.Context, req *v1.RevokeStudyLinkRequest) (*v1.RevokeStudyLinkResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.StudyLinkServiceRevokeStudyLinkProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	l, err := s.visible(ctx, d, p, req.GetId())
	if err != nil {
		return nil, fail(err)
	}
	got, err := p.RevokeStudyLink(ctx, l.ID, c.now(), changeEntry(d, access.Facts{Object: l.ID}))
	if err != nil {
		return nil, fail(err)
	}
	// The link has ended whatever the catalog answers now: a study that
	// cannot be read is left out, never an error for a revoke that was done.
	m, err := s.answered(ctx, d, p, got)
	if err != nil {
		m = studyLinkMessage(got, nil, c.now())
	}
	return &v1.RevokeStudyLinkResponse{Link: m}, nil
}

// studyLinkEventMessage sets m's payload when p is a study link's event; it
// leaves m as it is otherwise. The message carries the link's id only.
func studyLinkEventMessage(m *v1.Event, p tenant.EventPayload) {
	l, ok := p.(*tenant.StudyLinkChanged)
	if !ok {
		return
	}
	c := &v1.StudyLinkChanged{LinkId: l.Link}
	switch l.EventType() {
	case tenant.EventStudyLinkRevoked:
		m.Payload = &v1.Event_StudyLinkRevoked{StudyLinkRevoked: c}
	case tenant.EventStudyLinkExpired:
		m.Payload = &v1.Event_StudyLinkExpired{StudyLinkExpired: c}
	default:
		m.Payload = &v1.Event_StudyLinkMade{StudyLinkMade: c}
	}
}
