// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// datasets is what the fake keeps for DatasetService: each tenant's snapshots
// with what became of their members. The server's own rules (the one moment,
// the bounds, masked keys) are held by its own tests.
type datasets struct {
	mu   sync.Mutex
	kept map[string][]*fakeDataset
	next int
}

// fakeDataset is a snapshot the fake keeps.
type fakeDataset struct {
	d       *v1.Dataset
	members []*v1.ResolvedDatasetMember
}

// datasetHandler is the fake's DatasetService.
type datasetHandler struct {
	nopacsv1connect.UnimplementedDatasetServiceHandler
	s *Server
}

var _ nopacsv1connect.DatasetServiceHandler = datasetHandler{}

// registerDatasets adds the fake's DatasetService.
func (s *Server) registerDatasets(srv *connect.Server) {
	nopacsv1connect.RegisterDatasetServiceHandler(srv, datasetHandler{s: s})
}

// AddDataset gives a tenant a snapshot as one made earlier would be, its
// members in the states a test needs. A snapshot added without totals is given
// those of its members and the digest of their lines.
func (s *Server) AddDataset(tenant string, d *v1.Dataset, members ...*v1.ResolvedDatasetMember) {
	s.ds.mu.Lock()
	defer s.ds.mu.Unlock()
	s.keepDataset(tenant, proto.Clone(d).(*v1.Dataset), members)
}

// keepDataset adds a snapshot to the tenant's. The caller holds the lock.
func (s *Server) keepDataset(tenant string, d *v1.Dataset, members []*v1.ResolvedDatasetMember) {
	if s.ds.kept == nil {
		s.ds.kept = map[string][]*fakeDataset{}
	}
	if d.GetMembers() == 0 && !d.GetWithheld() {
		h := sha256.New()
		for i, r := range members {
			m := r.GetMember()
			m.Place = proto.Int64(int64(i))
			d.Members, d.Bytes = d.Members+1, d.Bytes+m.GetSize()
			p := m.GetProfile()
			if p == "" {
				p = "-"
			}
			_, _ = fmt.Fprintf(h, "%s\t%d\t%s\t%d\t%s\t%s\t%s\t%s\n", m.GetSha256(), m.GetSize(), m.GetSopInstanceUid(), m.GetRevision(), m.GetSeriesUid(), m.GetStudyUid(), m.GetPatientId(), p)
		}
		d.Digest = hex.EncodeToString(h.Sum(nil))
	}
	s.ds.kept[tenant] = append([]*fakeDataset{{d: d, members: members}}, s.ds.kept[tenant]...)
}

// CreateDataset keeps a snapshot of one member for each UID the request names,
// or of two a search found.
func (h datasetHandler) CreateDataset(_ context.Context, req *v1.CreateDatasetRequest) (*v1.CreateDatasetResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	uids := slices.Sorted(slices.Values(req.GetUids()))
	if req.GetSearch() != "" {
		uids = append(uids, "2.25.9001", "2.25.9002")
	}
	if len(uids) == 0 {
		return nil, fault.New(fault.Invalid, "search: or uids names the members, or both")
	}
	s.ds.mu.Lock()
	defer s.ds.mu.Unlock()
	s.ds.next++
	var members []*v1.ResolvedDatasetMember
	for _, uid := range uids {
		sum := sha256.Sum256([]byte(uid))
		members = append(members, &v1.ResolvedDatasetMember{State: v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT, Member: &v1.DatasetMember{SopInstanceUid: uid,
			SeriesUid: "2.25.8", StudyUid: "2.25.7", PatientId: "patient-1", Revision: 1, Sha256: hex.EncodeToString(sum[:]), Size: 2048, Profile: "basic@1"}})
	}
	d := &v1.Dataset{Id: fmt.Sprintf("snap%04d", s.ds.next), CreateTime: timestamppb.New(s.now()), Description: req.GetDescription(), KeyId: s.CallerKeyID}
	s.keepDataset(req.GetTenant(), d, members)
	return &v1.CreateDatasetResponse{Dataset: proto.Clone(d).(*v1.Dataset)}, nil
}

// findDataset returns the stored snapshot of an id. The caller holds the lock.
func (s *Server) findDataset(tenant, id string) (*fakeDataset, error) {
	for _, d := range s.ds.kept[tenant] {
		if d.d.GetId() == id {
			return d, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no such dataset snapshot")
}

// GetDataset answers a snapshot.
func (h datasetHandler) GetDataset(_ context.Context, req *v1.GetDatasetRequest) (*v1.GetDatasetResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.ds.mu.Lock()
	defer h.s.ds.mu.Unlock()
	d, err := h.s.findDataset(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetDatasetResponse{Dataset: proto.Clone(d.d).(*v1.Dataset)}, nil
}

// datasetPage cuts a page out of n items at a token, which is where the page
// starts, written as a number.
func datasetPage(n int, size int32, token string) (from, to int, next string, err error) {
	if token != "" {
		if from, err = strconv.Atoi(strings.TrimPrefix(token, "at")); err != nil || from > n {
			return 0, 0, "", fault.New(fault.Invalid, "page_token: is not one this list gave")
		}
	}
	if size == 0 {
		size = 100
	}
	if to = min(from+int(size), n); to < n {
		next = "at" + strconv.Itoa(to)
	}
	return from, to, next, nil
}

// ListDatasets answers the tenant's snapshots, newest first.
func (h datasetHandler) ListDatasets(_ context.Context, req *v1.ListDatasetsRequest) (*v1.ListDatasetsResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.ds.mu.Lock()
	defer h.s.ds.mu.Unlock()
	all := h.s.ds.kept[req.GetTenant()]
	from, to, next, err := datasetPage(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &v1.ListDatasetsResponse{NextPageToken: next}
	for _, d := range all[from:to] {
		out.Datasets = append(out.Datasets, proto.Clone(d.d).(*v1.Dataset))
	}
	return out, nil
}

// ListDatasetMembers answers a page of a snapshot's members.
func (h datasetHandler) ListDatasetMembers(ctx context.Context, req *v1.ListDatasetMembersRequest) (*v1.ListDatasetMembersResponse, error) {
	res, err := h.ResolveDataset(ctx, &v1.ResolveDatasetRequest{Tenant: req.GetTenant(), Id: req.GetId(), PageSize: req.GetPageSize(), PageToken: req.GetPageToken()})
	if err != nil {
		return nil, err
	}
	out := &v1.ListDatasetMembersResponse{NextPageToken: res.GetNextPageToken()}
	for _, m := range res.GetMembers() {
		out.Members = append(out.Members, m.GetMember())
	}
	return out, nil
}

// ResolveDataset answers a page of a snapshot's members in the states a test
// gave them.
func (h datasetHandler) ResolveDataset(_ context.Context, req *v1.ResolveDatasetRequest) (*v1.ResolveDatasetResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.ds.mu.Lock()
	defer h.s.ds.mu.Unlock()
	d, err := h.s.findDataset(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	from, to, next, err := datasetPage(len(d.members), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &v1.ResolveDatasetResponse{NextPageToken: next}
	for _, m := range d.members[from:to] {
		out.Members = append(out.Members, proto.Clone(m).(*v1.ResolvedDatasetMember))
		at := slices.IndexFunc(out.Counts, func(c *v1.DatasetMemberCount) bool { return c.GetState() == m.GetState() })
		if at < 0 {
			at, out.Counts = len(out.Counts), append(out.Counts, &v1.DatasetMemberCount{State: m.GetState()})
		}
		out.Counts[at].Members++
	}
	return out, nil
}

// DeleteDataset forgets a snapshot.
func (h datasetHandler) DeleteDataset(_ context.Context, req *v1.DeleteDatasetRequest) (*v1.DeleteDatasetResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.ds.mu.Lock()
	defer h.s.ds.mu.Unlock()
	d, err := h.s.findDataset(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	h.s.ds.kept[req.GetTenant()] = slices.DeleteFunc(h.s.ds.kept[req.GetTenant()], func(x *fakeDataset) bool { return x == d })
	return &v1.DeleteDatasetResponse{}, nil
}
