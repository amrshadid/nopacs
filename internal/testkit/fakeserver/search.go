// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"strings"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
)

// searchData is what a test gives the fake to answer a search with: the
// attributes, the rows of each level, the count and the facet, and the
// requests the fake received. The fake does not evaluate a condition: it
// answers the rows a test set, paged, since the search tables are held by the
// API's own tests.
type searchData struct {
	attributes []*v1.SearchAttribute
	patients   []*v1.Patient
	studies    []*v1.Study
	seriesList []*v1.Series
	instances  []*v1.SearchInstance
	// instanceAttrs are the attributes of an instance row, and instancesBuilding
	// says the instance rows are still being built: a search at the instance
	// level is then refused as the server refuses it.
	instanceAttrs     []*v1.SearchAttribute
	instancesBuilding bool
	total             *int64
	lower             bool
	facet             []*v1.FacetValue
	// omitted is the answer's originals_may_be_omitted.
	omitted  bool
	requests []*v1.SearchRequest
	// saved is the saved searches by tenant and name, and etags counts the
	// version tags handed out.
	saved map[string]*v1.SavedSearch
	etags int
	// owing is the series ListSearchAttributes says a search may miss.
	owing int64
	// countsWithheld says ListSearchAttributes leaves that number out.
	countsWithheld bool
}

// SetSearchOwing sets how many series ListSearchAttributes says a search may
// miss until the server has read their values again.
func (s *Server) SetSearchOwing(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.owing = n
}

// SetSearchCountsWithheld sets whether ListSearchAttributes leaves out how
// many series a search may miss and says so, as the server does for a masked
// key while the tenant's mask is off.
func (s *Server) SetSearchCountsWithheld(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.countsWithheld = on
}

// SetSearchAttributes sets the attributes ListSearchAttributes answers.
func (s *Server) SetSearchAttributes(attrs ...*v1.SearchAttribute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.attributes = attrs
}

// SetSearchRows sets the rows Search answers at each level, in order.
func (s *Server) SetSearchRows(patients []*v1.Patient, studies []*v1.Study, seriesList []*v1.Series) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.patients, s.srch.studies, s.srch.seriesList = patients, studies, seriesList
}

// SetSearchInstances sets the rows Search answers at the instance level, and
// the attributes of an instance row ListSearchAttributes lists. building says
// the instance rows are not yet built, so a search at that level is refused
// as a precondition failure and every attribute is listed as not ready.
func (s *Server) SetSearchInstances(rows []*v1.SearchInstance, attrs []*v1.SearchAttribute, building bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.instances, s.srch.instanceAttrs, s.srch.instancesBuilding = rows, attrs, building
}

// SetSearchCount sets the count and the facet a search answers when it asks
// for them; lower says the count stopped at a limit.
func (s *Server) SetSearchCount(total int64, lower bool, facet ...*v1.FacetValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.total, s.srch.lower, s.srch.facet = &total, lower, facet
}

// SetSearchOriginalsOmitted sets whether every search's answer says the rows
// archived as received may be left out of it, as the server's does for a
// masked key while the tenant's mask is off.
func (s *Server) SetSearchOriginalsOmitted(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.omitted = on
}

// SearchRequests returns the searches received so far.
func (s *Server) SearchRequests() []*v1.SearchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*v1.SearchRequest(nil), s.srch.requests...)
}

// searchHandler is the fake's SearchService: the search over the rows a test
// set, and the backfill of an attribute, which makes a job, since a command's
// flow is what is exercised, not the search tables. The attribute named
// EchoTime is the one being filled; any other the search tables hold is ready.
type searchHandler struct {
	nopacsv1connect.UnimplementedSearchServiceHandler
	s *Server
}

// registerSearch adds the SearchService.
func (s *Server) registerSearch(srv *connect.Server) {
	nopacsv1connect.RegisterSearchServiceHandler(srv, searchHandler{s: s})
}

// BackfillAttribute makes a search backfill job of the attribute being
// filled, queued.
func (h searchHandler) BackfillAttribute(_ context.Context, req *v1.BackfillAttributeRequest) (*v1.BackfillAttributeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	switch a := req.GetAttribute(); {
	case !search.Known(a):
		return nil, fault.New(fault.Invalid, "the tenant's search tables hold no attribute named \""+a+"\"")
	case a != "EchoTime":
		return nil, fault.New(fault.Precondition, a+" is filled for every series already; there is nothing to backfill")
	}
	for _, k := range forTenant(s.arch.jobs, req.GetTenant()) {
		if j := s.arch.jobs[k]; j.GetSearchBackfill() != nil && !jobEnded(j.GetState()) {
			return nil, fault.New(fault.Precondition, "the tenant has a search backfill job not ended; one runs at a time")
		}
	}
	j := &v1.Job{Id: s.newJobID(req.GetTenant()), Kind: &v1.Job_SearchBackfill{SearchBackfill: &v1.SearchBackfillJob{Fields: []string{"EchoTime"}}},
		State: v1.JobState_JOB_STATE_QUEUED, Counts: &v1.JobCounts{Series: 4, Instances: 4, Listed: true},
		CreateTime: timestamppb.New(s.now()), StateTime: timestamppb.New(s.now())}
	s.arch.jobs[key(req.GetTenant(), j.GetId())] = j
	return &v1.BackfillAttributeResponse{Job: proto.Clone(j).(*v1.Job)}, nil
}

// Search answers the rows set for the level, in the request's order when it
// has one (over the fields the rows carry), a page at a time. A condition
// that names a patient's attribute is refused, as the server refuses one, and
// so is an order the level cannot be sorted by.
func (h searchHandler) Search(_ context.Context, req *v1.SearchRequest) (*v1.SearchResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.srch.requests = append(s.srch.requests, proto.Clone(req).(*v1.SearchRequest))
	req, err = s.savedRun(req)
	if err != nil {
		return nil, err
	}
	if strings.Contains(req.GetQuery(), "PatientName") {
		return nil, fault.New(fault.Invalid, "query: a condition may not read who the patient is")
	}
	order, err := resolveOrder(req)
	if err != nil {
		return nil, err
	}
	out := &v1.SearchResponse{OriginalsMayBeOmitted: s.srch.omitted}
	patients, studies, seriesList := s.srch.patients, s.srch.studies, s.srch.seriesList
	instances := s.srch.instances
	if req.GetLevel() == v1.SearchLevel_SEARCH_LEVEL_INSTANCE && s.srch.instancesBuilding {
		return nil, fault.New(fault.Precondition, "the instance rows are still being built; run a search backfill of \"instance\" and search again when it ends")
	}
	var n int
	switch req.GetLevel() {
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		instances = sortedBy(instances, order, instanceValue)
		n = len(instances)
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		patients = sortedBy(patients, order, patientValue)
		n = len(patients)
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		studies = sortedBy(studies, order, studyValue)
		n = len(studies)
	default:
		seriesList = sortedBy(seriesList, order, seriesValue)
		n = len(seriesList)
	}
	from, to, next, err := pageOf(n, req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	switch req.GetLevel() {
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		out.Instances = instances[from:to]
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		out.Patients = patients[from:to]
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		out.Studies = studies[from:to]
	default:
		out.Series = seriesList[from:to]
	}
	out.NextPageToken = next
	if req.GetCount() {
		out.TotalCount, out.TotalIsLowerBound = s.srch.total, s.srch.lower
	}
	if req.GetFacet() != "" {
		out.Facet = s.srch.facet
	}
	res := proto.Clone(out).(*v1.SearchResponse)
	s.fillRowTopics(req.GetTenant(), res)
	return res, nil
}

// fillRowTopics gives each patient, study and series of an answer the topics
// its row holds, as Search does.
func (s *Server) fillRowTopics(tenantName string, res *v1.SearchResponse) {
	for _, p := range res.GetPatients() {
		p.Topics = s.topicsAt(tenantName, p.GetLabel())
	}
	for _, st := range res.GetStudies() {
		st.Topics = s.topicsAt(tenantName, st.GetPatientLabel()+"/"+st.GetLabel())
	}
	for _, se := range res.GetSeries() {
		se.Topics = s.topicsAt(tenantName, se.GetPatientLabel()+"/"+se.GetStudyLabel()+"/"+se.GetLabel())
	}
}

// ListSearchAttributes answers the attributes set for the tenant.
func (h searchHandler) ListSearchAttributes(_ context.Context, req *v1.ListSearchAttributesRequest) (*v1.ListSearchAttributesResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := &v1.ListSearchAttributesResponse{SeriesOwing: s.srch.owing}
	if s.srch.countsWithheld {
		out.SeriesOwing, out.CountsWithheld = 0, true
	}
	for _, a := range s.srch.attributes {
		c := proto.Clone(a).(*v1.SearchAttribute)
		c.Sortable = c.GetSortable() || catalogSortable(c.GetField(), "series")
		out.Attributes = append(out.Attributes, c)
	}
	for _, a := range s.srch.instanceAttrs {
		c := proto.Clone(a).(*v1.SearchAttribute)
		c.Ready = c.GetReady() && !s.srch.instancesBuilding
		c.Sortable = c.GetSortable() || catalogSortable(c.GetField(), "instance")
		out.InstanceAttributes = append(out.InstanceAttributes, c)
	}
	for _, d := range search.Descriptions() {
		if !search.Known(d.Field) {
			out.CatalogFields = append(out.CatalogFields, &v1.SearchCatalogField{Field: d.Field, Level: d.Level, Description: d.Text, Kind: d.Kind, Example: d.Example, Aliases: d.Aliases,
				Sortable: catalogSortable(d.Field, d.Level)})
		}
	}
	return out, nil
}
