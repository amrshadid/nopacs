// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// datasetService is DatasetService: lists of instances, never changed once
// made, each with the SHA-256 of its bytes at one moment.
type datasetService struct{ c *core }

var _ nopacsv1connect.DatasetServiceHandler = datasetService{}

// The details of a snapshot's entries: counts, never a search, a UID or a
// label.
const (
	detailUIDs        = "uids"
	detailCatalogOnly = "catalog_only"
)

// oneDataset holds the tenant's one place to make a snapshot, or answers
// Exhausted while another is made there. A snapshot holds a connection of the
// tenant's database, and on SQLite its only writer, for as long as it takes:
// several waiting for each other would leave none to a reception.
func (c *core) oneDataset(tenantName string) (func(), error) {
	if _, taken := c.makingDatasets.LoadOrStore(tenantName, struct{}{}); taken {
		return nil, fault.New(fault.Exhausted, "the tenant is making a dataset snapshot already; try again when it ends")
	}
	return func() { c.makingDatasets.Delete(tenantName) }, nil
}

// CreateDataset makes a snapshot; one sent again with its idempotency key is
// answered the snapshot the first made.
func (s datasetService) CreateDataset(ctx context.Context, req *v1.CreateDatasetRequest) (*v1.CreateDatasetResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateDataset)
}

// serveCreateDataset serves CreateDataset once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s datasetService) serveCreateDataset(ctx context.Context, req *v1.CreateDatasetRequest) (*v1.CreateDatasetResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.DatasetServiceCreateDatasetProcedure)
	if err != nil {
		return nil, err
	}
	details := map[string]string{detailUIDs: strconv.Itoa(len(req.GetUids()))}
	if strings.TrimSpace(req.GetSearch()) != "" {
		details[detailSearch] = presentValue
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	// A request sent again with its key is answered the snapshot the first
	// made, before anything is read or counted again.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), false); err != nil {
		return nil, c.failIn(d, st, err)
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	if first != "" {
		got, withheld, err := datasetFor(ctx, d, p, first)
		if err != nil {
			return nil, fail(err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateDatasetResponse{Dataset: datasetMessage(got, withheld)}, nil
	}
	if err := checkDescription(req.GetDescription()); err != nil {
		return nil, fail(err)
	}
	n := tenant.NewDataset{ID: randid.ID(), By: d.Principal().KeyID(), Masked: d.Masked(), Description: req.GetDescription(), UIDs: req.GetUids(), Now: c.now}
	if len(n.UIDs) > tenant.MaxDatasetUIDs {
		return nil, fail(invalid("uids", "are at most "+strconv.Itoa(tenant.MaxDatasetUIDs)))
	}
	for i, u := range n.UIDs {
		if err := tenant.ValidateInstanceUID(u); err != nil {
			return nil, fail(invalid("uids", "number "+strconv.Itoa(i+1)+" is not a UID"))
		}
	}
	level, err := searchLevel(req.GetLevel())
	if err != nil {
		return nil, fail(err)
	}
	node, err := searchCondition(&v1.SearchRequest{Query: req.GetSearch()})
	if err != nil {
		return nil, fail(err)
	}
	if node != nil {
		n.Level = level
		if n.Condition, err = resolveCondition(node, level); err != nil {
			return nil, fail(err)
		}
	} else if len(n.UIDs) == 0 {
		return nil, fail(invalid("search", "or uids names the members, or both"))
	}
	values := c.values().OnTenant(st)
	if n.MaxMembers, err = values.DatasetMembers(ctx); err != nil {
		return nil, fail(err)
	}
	if n.MaxDatasets, err = values.DatasetSnapshots(ctx); err != nil {
		return nil, fail(err)
	}
	release, err := c.oneDataset(req.GetTenant())
	if err != nil {
		// A request that carries a key and meets the snapshot another is
		// making may be that request's repeat: it waits for the claim of
		// the key and is answered what the first made. A refusal for a
		// request with no key, or with a key nobody claims, stands.
		if req.GetIdempotencyKey() != "" && c.claimAppears(ctx, d, st) {
			if first, rerr := c.repeatOf(ctx, d, st, req); rerr != nil {
				return nil, fail(rerr)
			} else if first != "" {
				got, withheld, derr := datasetFor(ctx, d, p, first)
				if derr != nil {
					return nil, fail(derr)
				}
				c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
				return &v1.CreateDatasetResponse{Dataset: datasetMessage(got, withheld)}, nil
			}
		}
		return nil, fail(err)
	}
	defer release()
	got, err := p.CreateDataset(ctx, n, changeEntry(d, access.Facts{Object: n.ID, Details: details}))
	if err != nil {
		return nil, fail(err)
	}
	withheld := false
	if d.Masked() {
		// What GetDataset would withhold is withheld here: the study of a
		// member may hold an instance archived as received. The snapshot is
		// made, so a judgment that fails withholds and refuses nothing.
		if withheld, err = p.DatasetWithheld(ctx, got.ID); err != nil {
			withheld = true
		}
	}
	return &v1.CreateDatasetResponse{Dataset: datasetMessage(got, withheld)}, nil
}

// datasetMessage returns a snapshot as the contract writes it, without what
// tells of its members when withheld. Its description is one: a person wrote
// it about them.
func datasetMessage(d tenant.Dataset, withheld bool) *v1.Dataset {
	m := &v1.Dataset{Id: d.ID, CreateTime: timestamp(d.Created), KeyId: d.By, Masked: d.Masked, Withheld: withheld}
	if !withheld {
		m.Description, m.Members, m.Bytes, m.Digest = d.Description, d.Members, d.Bytes, d.Digest.String()
	}
	return m
}

// datasetFor returns the snapshot of id and whether its totals are withheld
// from the caller of d: from a masked key, while it may not read every value
// of every member.
func datasetFor(ctx context.Context, d access.Decision, p tenant.Datasets, id string) (tenant.Dataset, bool, error) {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return tenant.Dataset{}, true, fieldOf("id", err)
	}
	got, err := p.Dataset(ctx, id)
	if err != nil || !d.Masked() {
		return got, false, err
	}
	withheld, err := p.DatasetWithheld(ctx, id)
	return got, withheld, err
}

// GetDataset answers a snapshot.
func (s datasetService) GetDataset(ctx context.Context, req *v1.GetDatasetRequest) (*v1.GetDatasetResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DatasetServiceGetDatasetProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	got, withheld, err := datasetFor(ctx, d, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: got.ID})
	return &v1.GetDatasetResponse{Dataset: datasetMessage(got, withheld)}, nil
}

// ListDatasets answers a page of the tenant's snapshots.
func (s datasetService) ListDatasets(ctx context.Context, req *v1.ListDatasetsRequest) (*v1.ListDatasetsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DatasetServiceListDatasetsProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, next, err := p.ListDatasets(ctx, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	out := &v1.ListDatasetsResponse{NextPageToken: next}
	for _, g := range got {
		// Whether a masked key may read every member is judged for one
		// snapshot at a time (GetDataset), not for a page of them.
		out.Datasets = append(out.Datasets, datasetMessage(g, d.Masked()))
	}
	c.done(d, st)
	return out, nil
}

// datasetPage reads a page of a snapshot's members for the caller of d, each
// as the caller may read it (datasetMemberFor).
func datasetPage(ctx context.Context, d access.Decision, p tenant.Datasets, id string, size int32, token string) ([]tenant.DatasetMemberNow, string, error) {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return nil, "", fieldOf("id", err)
	}
	page, err := pageOf(size, token)
	if err != nil {
		return nil, "", err
	}
	got, next, err := p.ListDatasetMembers(ctx, id, d.Masked(), page)
	if err != nil {
		return nil, "", listError(err, page.Cursor)
	}
	for i := range got {
		got[i] = datasetMemberFor(d.Masked(), got[i])
	}
	return got, next, nil
}

// datasetMemberFor returns a member as the caller may read it. From a masked
// key it withholds what the catalog would not answer it now: the checksum and
// size of bytes the tenant no longer serves; the Series Instance UID when the
// instance is in another series; the Study Instance UID when it is in another
// study or its study holds an instance archived as received; the patient's id
// when another patient holds it; and the correction, which such a key is
// answered for no deleted instance. Its place is withheld whatever the catalog
// holds (datasetMemberMessage).
func datasetMemberFor(masked bool, m tenant.DatasetMemberNow) tenant.DatasetMemberNow {
	if !masked {
		return m
	}
	if m.State != tenant.DatasetCurrent {
		m.SHA256, m.Size = tenant.SHA256{}, 0
	}
	if m.NowSeriesUID != m.SeriesUID {
		m.SeriesUID = ""
	}
	if m.StudyAsReceived || m.NowStudyUID != m.StudyUID {
		m.StudyUID = ""
	}
	if m.NowPatientID != m.PatientID {
		m.PatientID = ""
	}
	m.Correction = ""
	return m
}

// datasetMemberMessage returns a member as the contract writes it. A masked
// key is given no place: the places it would see skip those of the members
// left out, and so count them.
func datasetMemberMessage(masked bool, m tenant.DatasetMember) *v1.DatasetMember {
	out := &v1.DatasetMember{SopInstanceUid: m.SOPInstanceUID, SeriesUid: m.SeriesUID, StudyUid: m.StudyUID, PatientId: m.PatientID,
		Revision: int32(m.Revision), Size: m.Size} //nolint:gosec // G115: bounded by layout.MaxRevision.
	if !masked {
		out.Place = proto.Int64(int64(m.Ord))
	}
	if !m.SHA256.IsZero() {
		out.Sha256 = m.SHA256.String()
	}
	if !m.Profile.IsZero() {
		out.Profile = m.Profile.String()
	}
	return out
}

// ListDatasetMembers answers a page of a snapshot's members.
func (s datasetService) ListDatasetMembers(ctx context.Context, req *v1.ListDatasetMembersRequest) (*v1.ListDatasetMembersResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DatasetServiceListDatasetMembersProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	got, next, err := datasetPage(ctx, d, p, req.GetId(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.ListDatasetMembersResponse{NextPageToken: next}
	for _, m := range got {
		out.Members = append(out.Members, datasetMemberMessage(d.Masked(), m.DatasetMember))
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: req.GetId(), Details: map[string]string{detailMembers: strconv.Itoa(len(got))}})
	return out, nil
}

// DeleteDataset removes a snapshot.
func (s datasetService) DeleteDataset(ctx context.Context, req *v1.DeleteDatasetRequest) (*v1.DeleteDatasetResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.DatasetServiceDeleteDatasetProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := tenant.ValidateDatasetID(req.GetId()); err != nil {
		return nil, c.failIn(d, st, fieldOf("id", err))
	}
	if err := p.DeleteDataset(ctx, req.GetId(), changeEntry(d, access.Facts{Object: req.GetId()})); err != nil {
		return nil, c.failIn(d, st, err)
	}
	return &v1.DeleteDatasetResponse{}, nil
}
