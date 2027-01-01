// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Instance is one archived file the fake serves: its bytes, and the header it
// answers for the metadata service.
type Instance struct {
	// ID is the instance id; the SOP Instance UID is the same unless set.
	ID string
	// SOPInstanceUID is the file's SOP Instance UID; ID when empty.
	SOPInstanceUID string
	// Data is the file's bytes.
	Data []byte
	// JSON is the instance's DICOM JSON.
	JSON string
	// TooLarge makes the metadata answer leave the JSON out as too large.
	TooLarge bool
	// BulkOmitted marks the JSON as missing its bulk data.
	BulkOmitted bool
	// AnnounceSHA256, when set, is the checksum announced for the file in
	// place of the real one, as a manifest that no longer matches its bytes.
	AnnounceSHA256 string
	// AnnounceLength, when set, is the length announced for the file in
	// place of the real one, as a server that sends more than it says.
	AnnounceLength int64
	// TransferSyntax is the Transfer Syntax UID the metadata answers.
	TransferSyntax string
}

// sha is the instance's SHA-256 in lowercase hexadecimal, or the one it is
// set to announce.
func (i *Instance) sha() string {
	if i.AnnounceSHA256 != "" {
		return i.AnnounceSHA256
	}
	sum := sha256.Sum256(i.Data)
	return hex.EncodeToString(sum[:])
}

// length is the instance's length in bytes, or the one it is set to
// announce.
func (i *Instance) length() int64 {
	if i.AnnounceLength != 0 {
		return i.AnnounceLength
	}
	return int64(len(i.Data))
}

// readArchive is what the fake keeps for the catalog, metadata and data
// services of the tenants. Its zero value is empty and ready.
type readArchive struct {
	mu         sync.Mutex
	patients   map[string][]*v1.Patient
	studies    map[string][]*v1.Study
	seriesList map[string][]*v1.Series
	insts      map[string][]*Instance
	chunk      int
	dropAt     int
	dropped    bool
	reads      []*v1.ReadFilesRequest
}

// ensure makes the tables; the caller holds the lock.
func (r *readArchive) ensure() {
	if r.patients == nil {
		r.patients, r.studies, r.seriesList, r.insts = map[string][]*v1.Patient{}, map[string][]*v1.Study{}, map[string][]*v1.Series{}, map[string][]*Instance{}
	}
}

// AddPatient puts a patient in a tenant's catalog.
func (s *Server) AddPatient(tenant string, sub *v1.Patient) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	s.read.patients[tenant] = append(s.read.patients[tenant], sub)
}

// AddStudy puts a study in a tenant's catalog.
func (s *Server) AddStudy(tenant string, sess *v1.Study) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	s.read.studies[tenant] = append(s.read.studies[tenant], sess)
}

// AddSeries puts a series in a tenant's catalog, with the instances it holds.
func (s *Server) AddSeries(tenant string, series *v1.Series, instances ...*Instance) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	s.read.seriesList[tenant] = append(s.read.seriesList[tenant], series)
	path := tenant + "/" + series.GetPatientLabel() + "/" + series.GetStudyLabel() + "/" + series.GetLabel()
	s.read.insts[path] = append(s.read.insts[path], instances...)
}

// RemoveSeries takes a series out of a tenant's catalog with its instances, as
// a deletion does.
func (s *Server) RemoveSeries(tenant, patient, study, series string) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	list := s.read.seriesList[tenant]
	kept := list[:0:0]
	for _, x := range list {
		if x.GetPatientLabel() != patient || x.GetStudyLabel() != study || x.GetLabel() != series {
			kept = append(kept, x)
		}
	}
	s.read.seriesList[tenant] = kept
	delete(s.read.insts, tenant+"/"+patient+"/"+study+"/"+series)
}

// RelabelSeries gives a series another label, as a relabel does: its instances
// and its id stay, and the files a read announces are under the new label.
func (s *Server) RelabelSeries(tenant, patient, study, series, label string) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.ensure()
	for _, x := range s.read.seriesList[tenant] {
		if x.GetPatientLabel() == patient && x.GetStudyLabel() == study && x.GetLabel() == series {
			x.Label = label
		}
	}
	from, to := tenant+"/"+patient+"/"+study+"/"+series, tenant+"/"+patient+"/"+study+"/"+label
	s.read.insts[to] = s.read.insts[from]
	delete(s.read.insts, from)
}

// RemoveInstance takes one instance out of a series, as a deletion does.
func (s *Server) RemoveInstance(tenant, patient, study, series, id string) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	path := tenant + "/" + patient + "/" + study + "/" + series
	kept := s.read.insts[path][:0:0]
	for _, in := range s.read.insts[path] {
		if in.ID != id {
			kept = append(kept, in)
		}
	}
	s.read.insts[path] = kept
}

// SetChunkSize makes ReadFiles send chunks of at most n bytes.
func (s *Server) SetChunkSize(n int) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.chunk = n
}

// DropReadFilesAfter makes the next ReadFiles that carries bytes end with
// UNAVAILABLE after n instances, once, as a server that stopped would.
func (s *Server) DropReadFilesAfter(n int) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	s.read.dropAt, s.read.dropped = n, false
}

// ReadFilesRequests returns every ReadFiles request the fake has answered, in
// order, so a test can see where a resumed stream started.
func (s *Server) ReadFilesRequests() []*v1.ReadFilesRequest {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	return append([]*v1.ReadFilesRequest(nil), s.read.reads...)
}

// registerRead adds the catalog, metadata and data services.
func (s *Server) registerRead(srv *connect.Server) {
	nopacsv1connect.RegisterCatalogServiceHandler(srv, catalogHandler{s})
	nopacsv1connect.RegisterMetadataServiceHandler(srv, metadataHandler{s})
	nopacsv1connect.RegisterDataServiceHandler(srv, dataHandler{s})
}

// check takes the tenant check every method starts with.
func (s *Server) check(tenant string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !tenantName.MatchString(tenant) {
		return fault.New(fault.Invalid, "tenant: is 1 to 63 of a-z, 0-9 and -, starting with a letter")
	}
	return s.checkTenant(tenant)
}

// fold is the label comparison form: ASCII letters in lower case.
func fold(s string) string { return strings.ToLower(s) }

// instancesOf returns the instances at a path ("patient/study/series"),
// sorted by id.
func (s *Server) instancesOf(tenant, path string) []*Instance {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	out := append([]*Instance(nil), s.read.insts[tenant+"/"+path]...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// catalogHandler implements CatalogService.
type catalogHandler struct{ s *Server }

// ListPatients answers a page of patients, with the contract's filters, and a
// total only when no filter narrows the list, as the real server knows it.
func (h catalogHandler) ListPatients(_ context.Context, req *v1.ListPatientsRequest) (*v1.ListPatientsResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	if err := checkPatientFilter(req); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	var all []*v1.Patient
	for _, x := range h.s.read.patients[req.GetTenant()] {
		switch {
		case req.GetLabelPrefix() != "" && !strings.HasPrefix(fold(x.GetLabel()), fold(req.GetLabelPrefix())),
			req.GetStartTime() != nil && x.GetArchiveTime().AsTime().Before(req.GetStartTime().AsTime()),
			req.GetEndTime() != nil && !x.GetArchiveTime().AsTime().Before(req.GetEndTime().AsTime()):
			continue
		}
		all = append(all, x)
	}
	filtered := req.GetLabelPrefix() != "" || req.GetStartTime() != nil || req.GetEndTime() != nil
	h.s.read.mu.Unlock()
	sort.SliceStable(all, func(i, j int) bool {
		if req.GetOrder() == v1.CatalogOrder_CATALOG_ORDER_LABEL {
			return fold(all[i].GetLabel()) < fold(all[j].GetLabel())
		}
		return all[i].GetArchiveTime().AsTime().After(all[j].GetArchiveTime().AsTime())
	})
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &v1.ListPatientsResponse{Patients: all[from:to], NextPageToken: next}
	if !filtered {
		n := int64(len(all))
		res.TotalCount = &n
	}
	return res, nil
}

// GetPatient answers one patient.
func (h catalogHandler) GetPatient(_ context.Context, req *v1.GetPatientRequest) (*v1.GetPatientResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	defer h.s.read.mu.Unlock()
	for _, x := range h.s.read.patients[req.GetTenant()] {
		if x.GetLabel() == req.GetPatientLabel() {
			return &v1.GetPatientResponse{Patient: x}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "the tenant has no such patient")
}

// ListStudies answers a page of studies.
func (h catalogHandler) ListStudies(_ context.Context, req *v1.ListStudiesRequest) (*v1.ListStudiesResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	if err := checkStudyFilter(req); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	var all []*v1.Study
	for _, x := range h.s.read.studies[req.GetTenant()] {
		mod := req.GetModality() == ""
		for _, m := range x.GetModalities() {
			mod = mod || m == req.GetModality()
		}
		switch {
		case req.GetPatientLabel() != "" && x.GetPatientLabel() != req.GetPatientLabel(),
			req.GetLabelPrefix() != "" && !strings.HasPrefix(fold(x.GetLabel()), fold(req.GetLabelPrefix())),
			!mod,
			req.GetReceiver() != "" && x.GetReceiver() != req.GetReceiver(),
			req.GetStudyDateStart() != "" && x.GetStudyDate() < req.GetStudyDateStart(),
			req.GetStudyDateEnd() != "" && x.GetStudyDate() > req.GetStudyDateEnd(),
			req.GetStartTime() != nil && x.GetArchiveTime().AsTime().Before(req.GetStartTime().AsTime()),
			req.GetEndTime() != nil && !x.GetArchiveTime().AsTime().Before(req.GetEndTime().AsTime()),
			req.GetChangedSince() != nil && changedAt(x).Before(req.GetChangedSince().AsTime()):
			continue
		}
		all = append(all, x)
	}
	h.s.read.mu.Unlock()
	sort.SliceStable(all, func(i, j int) bool {
		switch {
		case req.GetChangedSince() != nil:
			return changedAt(all[i]).After(changedAt(all[j]))
		case req.GetOrder() == v1.CatalogOrder_CATALOG_ORDER_LABEL:
			return fold(all[i].GetLabel()) < fold(all[j].GetLabel())
		}
		switch req.GetOrder() {
		case v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE:
			return all[i].GetStudyDate() > all[j].GetStudyDate()
		case v1.CatalogOrder_CATALOG_ORDER_VISIT:
			return all[i].GetVisitIndex() < all[j].GetVisitIndex()
		}
		return all[i].GetArchiveTime().AsTime().After(all[j].GetArchiveTime().AsTime())
	})
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListStudiesResponse{Studies: all[from:to], NextPageToken: next}, nil
}

// GetStudy answers one study.
func (h catalogHandler) GetStudy(_ context.Context, req *v1.GetStudyRequest) (*v1.GetStudyResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	defer h.s.read.mu.Unlock()
	for _, x := range h.s.read.studies[req.GetTenant()] {
		if x.GetPatientLabel() == req.GetPatientLabel() && x.GetLabel() == req.GetStudyLabel() {
			return &v1.GetStudyResponse{Study: x}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "the tenant has no such study")
}

// BatchGetPatients answers the patients of the ids given that the fake holds.
func (h catalogHandler) BatchGetPatients(_ context.Context, req *v1.BatchGetPatientsRequest) (*v1.BatchGetPatientsResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	defer h.s.read.mu.Unlock()
	out := &v1.BatchGetPatientsResponse{}
	for _, id := range req.GetIds() {
		for _, x := range h.s.read.patients[req.GetTenant()] {
			if x.GetId() == id {
				out.Patients = append(out.Patients, x)
				break
			}
		}
	}
	return out, nil
}

// BatchGetStudies answers the studies of the ids given that the fake holds.
func (h catalogHandler) BatchGetStudies(_ context.Context, req *v1.BatchGetStudiesRequest) (*v1.BatchGetStudiesResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	defer h.s.read.mu.Unlock()
	out := &v1.BatchGetStudiesResponse{}
	for _, id := range req.GetIds() {
		for _, x := range h.s.read.studies[req.GetTenant()] {
			if x.GetId() == id {
				out.Studies = append(out.Studies, x)
				break
			}
		}
	}
	return out, nil
}

// ListSeries answers a page of series.
func (h catalogHandler) ListSeries(_ context.Context, req *v1.ListSeriesRequest) (*v1.ListSeriesResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	if err := checkSeriesFilter(req); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	var all []*v1.Series
	for _, x := range h.s.read.seriesList[req.GetTenant()] {
		switch {
		case req.GetPatientLabel() != "" && x.GetPatientLabel() != req.GetPatientLabel(),
			req.GetStudyLabel() != "" && x.GetStudyLabel() != req.GetStudyLabel(),
			req.GetLabelPrefix() != "" && !strings.HasPrefix(fold(x.GetLabel()), fold(req.GetLabelPrefix())),
			req.GetModality() != "" && x.GetModality() != req.GetModality(),
			req.GetSeriesDescriptionPrefix() != "" && !strings.HasPrefix(fold(x.GetSeriesDescription()), fold(req.GetSeriesDescriptionPrefix())),
			req.GetReceiver() != "" && x.GetReceiver() != req.GetReceiver(),
			req.GetWithoutDefacingRecord() && (x.GetDefacing() != nil || !tenant.DefacedModality(x.GetModality())),
			req.GetStartTime() != nil && x.GetArchiveTime().AsTime().Before(req.GetStartTime().AsTime()),
			req.GetEndTime() != nil && !x.GetArchiveTime().AsTime().Before(req.GetEndTime().AsTime()):
			continue
		}
		all = append(all, x)
	}
	h.s.read.mu.Unlock()
	sort.SliceStable(all, func(i, j int) bool {
		switch req.GetOrder() {
		case v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION:
			return fold(all[i].GetSeriesDescription()) < fold(all[j].GetSeriesDescription())
		case v1.CatalogOrder_CATALOG_ORDER_LABEL:
			a, b := all[i], all[j]
			ka := fold(a.GetPatientLabel()) + "/" + fold(a.GetStudyLabel()) + "/" + fold(a.GetLabel())
			kb := fold(b.GetPatientLabel()) + "/" + fold(b.GetStudyLabel()) + "/" + fold(b.GetLabel())
			return ka < kb
		}
		return all[i].GetArchiveTime().AsTime().After(all[j].GetArchiveTime().AsTime())
	})
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListSeriesResponse{Series: all[from:to], NextPageToken: next}, nil
}

// GetSeries answers one series, named by its labels or by its id.
func (h catalogHandler) GetSeries(_ context.Context, req *v1.GetSeriesRequest) (*v1.GetSeriesResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.read.mu.Lock()
	defer h.s.read.mu.Unlock()
	for _, x := range h.s.read.seriesList[req.GetTenant()] {
		byID := req.GetId() != "" && x.GetId() == req.GetId()
		byLabels := req.GetId() == "" && x.GetPatientLabel() == req.GetPatientLabel() && x.GetStudyLabel() == req.GetStudyLabel() &&
			x.GetLabel() == req.GetSeriesLabel()
		if byID || byLabels {
			return &v1.GetSeriesResponse{Series: x}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "the tenant has no such series")
}

// metadataHandler implements MetadataService.
type metadataHandler struct{ s *Server }

// GetSeriesMetadata answers a page of a series' headers, by instance id.
func (h metadataHandler) GetSeriesMetadata(_ context.Context, req *v1.GetSeriesMetadataRequest) (*v1.GetSeriesMetadataResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	path := req.GetPatientLabel() + "/" + req.GetStudyLabel() + "/" + req.GetSeriesLabel()
	all := h.s.instancesOf(req.GetTenant(), path)
	if len(all) == 0 {
		return nil, fault.New(fault.NotFound, "the tenant has no such series")
	}
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &v1.GetSeriesMetadataResponse{NextPageToken: next, ManifestSha256: strings.Repeat("cd", 32)}
	for _, in := range all[from:to] {
		m := &v1.InstanceMetadata{InstanceId: in.ID, SopInstanceUid: in.sop(), DicomJson: in.JSON, JsonTooLarge: in.TooLarge, TransferSyntaxUid: in.TransferSyntax, BulkDataOmitted: in.BulkOmitted, SizeBytes: int64(len(in.Data))}
		if in.TooLarge {
			m.DicomJson = ""
		}
		res.Instances = append(res.Instances, m)
	}
	return res, nil
}

// GetInstanceMetadata answers one instance's header.
func (h metadataHandler) GetInstanceMetadata(_ context.Context, req *v1.GetInstanceMetadataRequest) (*v1.GetInstanceMetadataResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	for _, in := range h.s.instancesOf(req.GetTenant(), req.GetPatientLabel()+"/"+req.GetStudyLabel()+"/"+req.GetSeriesLabel()) {
		if in.ID == req.GetInstanceId() {
			m := &v1.InstanceMetadata{InstanceId: in.ID, SopInstanceUid: in.sop(), DicomJson: in.JSON, JsonTooLarge: in.TooLarge, TransferSyntaxUid: in.TransferSyntax,
				BulkDataOmitted: in.BulkOmitted, SizeBytes: int64(len(in.Data))}
			if in.TooLarge {
				m.DicomJson = ""
			}
			return &v1.GetInstanceMetadataResponse{Instance: m}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "the series has no such instance")
}

// sop is the instance's SOP Instance UID.
func (i *Instance) sop() string {
	if i.SOPInstanceUID != "" {
		return i.SOPInstanceUID
	}
	return i.ID
}

// dataHandler implements DataService.
type dataHandler struct{ s *Server }

// MakeLinks answers a link for the named instance, or for each instance of
// the series a page at a time (page_size, 100 when 0; the token is the index
// of the next instance), each page ending fifteen minutes after the fake's
// clock when it is asked for, with a token that names nothing: the fake
// serves no download.
func (h dataHandler) MakeLinks(_ context.Context, req *v1.MakeLinksRequest) (*v1.MakeLinksResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	path := req.GetPatientLabel() + "/" + req.GetStudyLabel() + "/" + req.GetSeriesLabel()
	var all []*Instance
	for _, in := range s.instancesOf(req.GetTenant(), path) {
		if req.GetInstanceId() == "" || in.ID == req.GetInstanceId() {
			all = append(all, in)
		}
	}
	if len(all) == 0 {
		return nil, fault.New(fault.NotFound, "the tenant has no such series or instance")
	}
	from := 0
	if t := req.GetPageToken(); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n <= 0 || n >= len(all) {
			return nil, fault.New(fault.Invalid, "page_token is not one this request returned")
		}
		from = n
	}
	size := int(req.GetPageSize())
	if size <= 0 {
		size = 100
	}
	if s.LinkPage > 0 {
		size = min(size, s.LinkPage)
	}
	to := min(from+size, len(all))
	out := &v1.MakeLinksResponse{ExpireTime: timestamppb.New(s.now().Add(15 * time.Minute))}
	if to < len(all) {
		out.NextPageToken = strconv.Itoa(to)
	}
	for _, in := range all[from:to] {
		out.Links = append(out.Links, &v1.DownloadLink{
			InstanceId: in.ID, Url: "/tenants/" + req.GetTenant() + "/instances/" + path + "/" + in.ID + "?link=fake",
			Length: in.length(), Sha256: in.sha(),
		})
	}
	return out, nil
}

// ReadFiles streams the instances of a patient, study or series in the
// contract's order, each announced before its bytes, after start_after.
func (h dataHandler) ReadFiles(ctx context.Context, req *v1.ReadFilesRequest, stream nopacsv1connect.DataServiceReadFilesServerStream) error {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return err
	}
	s.read.mu.Lock()
	s.read.reads = append(s.read.reads, req)
	chunk := s.read.chunk
	drop := s.read.dropAt > 0 && !s.read.dropped && !req.GetAnnounceOnly()
	dropAt := s.read.dropAt
	s.read.mu.Unlock()
	if chunk <= 0 {
		chunk = 1 << 20
	}
	var seriesList []*v1.Series
	s.read.mu.Lock()
	for _, x := range s.read.seriesList[req.GetTenant()] {
		switch {
		case req.GetId() != "" && x.GetId() != req.GetId():
			continue
		case req.GetId() != "":
		case x.GetPatientLabel() != req.GetPatientLabel(),
			req.GetStudyLabel() != "" && x.GetStudyLabel() != req.GetStudyLabel(),
			req.GetSeriesLabel() != "" && x.GetLabel() != req.GetSeriesLabel():
			continue
		}
		seriesList = append(seriesList, x)
	}
	s.read.mu.Unlock()
	if len(seriesList) == 0 {
		return fault.New(fault.NotFound, "the tenant has no such patient, study or series")
	}
	sort.Slice(seriesList, func(i, j int) bool {
		if seriesList[i].GetStudyLabel() != seriesList[j].GetStudyLabel() {
			return fold(seriesList[i].GetStudyLabel()) < fold(seriesList[j].GetStudyLabel())
		}
		return fold(seriesList[i].GetLabel()) < fold(seriesList[j].GetLabel())
	})
	after := req.GetStartAfter()
	sent := 0
	for _, sc := range seriesList {
		path := sc.GetPatientLabel() + "/" + sc.GetStudyLabel() + "/" + sc.GetLabel()
		var todo []*Instance
		for _, in := range s.instancesOf(req.GetTenant(), path) {
			switch {
			case req.GetInstanceId() != "" && in.ID != req.GetInstanceId():
				continue
			case after != nil && !positionAfter(after, sc, in):
				continue
			}
			todo = append(todo, in)
		}
		if len(todo) == 0 {
			continue
		}
		if err := stream.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Series{Series: &v1.SeriesMarker{
			PatientLabel: sc.GetPatientLabel(), StudyLabel: sc.GetStudyLabel(), SeriesLabel: sc.GetLabel(), ManifestSha256: sc.GetManifestSha256(), InstanceCount: int64(len(s.instancesOf(req.GetTenant(), path))),
			SeriesId: sc.GetId(), StudyId: sc.GetStudyId(), PatientId: sc.GetPatientId(),
		}}}); err != nil {
			return err
		}
		for _, in := range todo {
			if drop && sent == dropAt {
				s.read.mu.Lock()
				s.read.dropped = true
				s.read.mu.Unlock()
				return fault.New(fault.Unavailable, "the storage stopped answering")
			}
			if err := stream.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_File{File: &v1.ArchivedFile{
				InstanceId: in.ID, SopInstanceUid: in.sop(), PatientLabel: sc.GetPatientLabel(), StudyLabel: sc.GetStudyLabel(), SeriesLabel: sc.GetLabel(),
				Key: "data/" + path + "/" + in.ID + ".dcm", Length: in.length(), Sha256: in.sha(),
			}}}); err != nil {
				return err
			}
			sent++
			if req.GetAnnounceOnly() {
				continue
			}
			for off := 0; off < len(in.Data); off += chunk {
				if err := ctx.Err(); err != nil {
					return err
				}
				end := min(off+chunk, len(in.Data))
				if err := stream.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Chunk{Chunk: &v1.FileChunk{Offset: int64(off), Data: in.Data[off:end]}}}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// positionAfter says whether an instance comes after a position in the
// stream's order: study, series, then instance id.
func positionAfter(p *v1.ReadPosition, sc *v1.Series, in *Instance) bool {
	a := []string{fold(sc.GetStudyLabel()), fold(sc.GetLabel()), in.ID}
	b := []string{fold(p.GetStudyLabel()), fold(p.GetSeriesLabel()), p.GetInstanceId()}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// serveInstance answers the plain HTTP GET of one instance as the real
// route does: the SHA-256 as a strong ETag, and the range and If-Range
// conditions of RFC 9110, which http.ServeContent applies.
func (s *Server) serveInstance(w http.ResponseWriter, r *http.Request) {
	if s.RequireKey != "" && r.Header.Get("Authorization") != "Bearer "+s.RequireKey {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	path := r.PathValue("patient") + "/" + r.PathValue("study") + "/" + r.PathValue("series")
	for _, in := range s.instancesOf(r.PathValue("tenant"), path) {
		if in.ID == r.PathValue("id") {
			w.Header().Set("ETag", `"`+in.sha()+`"`)
			w.Header().Set("Content-Type", "application/dicom")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(in.Data))
			return
		}
	}
	http.NotFound(w, r)
}

// changedAt is when a study last changed: its update time, or its archive
// time for a study the fake holds with none.
func changedAt(s *v1.Study) time.Time {
	if s.GetUpdateTime() != nil {
		return s.GetUpdateTime().AsTime()
	}
	return s.GetArchiveTime().AsTime()
}
