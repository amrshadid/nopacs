// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// savedName is the contract's rule for a saved search's name.
var savedName = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)

// AddSavedSearch seeds a tenant with a saved search as another key made it,
// kept as it is given (a test sets query_withheld, description_withheld, shared or the owner to
// stand for what a caller sees of a search it did not write).
func (s *Server) AddSavedSearch(tenantName string, ss *v1.SavedSearch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.srch.ensureSaved()
	c := proto.Clone(ss).(*v1.SavedSearch)
	if c.GetEtag() == "" {
		c.Etag = s.srch.nextEtag()
	}
	s.srch.saved[key(tenantName, c.GetName())] = c
}

// SavedSearches returns the saved searches of a tenant by name, as the fake
// holds them.
func (s *Server) SavedSearches(tenantName string) []*v1.SavedSearch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.savedOf(tenantName)
}

// savedOf lists a tenant's saved searches in order of name.
func (s *Server) savedOf(tenantName string) []*v1.SavedSearch {
	var out []*v1.SavedSearch
	for _, k := range forTenant(s.srch.saved, tenantName) {
		out = append(out, proto.Clone(s.srch.saved[k]).(*v1.SavedSearch))
	}
	slices.SortFunc(out, func(a, b *v1.SavedSearch) int { return strings.Compare(a.GetName(), b.GetName()) })
	return out
}

// ensureSaved makes the map of saved searches.
func (d *searchData) ensureSaved() {
	if d.saved == nil {
		d.saved = map[string]*v1.SavedSearch{}
	}
}

// nextEtag is a version tag no saved search held before.
func (d *searchData) nextEtag() string {
	d.etags++
	return "saved-" + strconv.Itoa(d.etags)
}

// SaveSearch keeps a search by name as the server does: a name of the label
// alphabet in lower case, a description of at most 256 bytes without control
// characters, a name taken refused unless replace is set, and a replace only
// of the version the etag names. A search is private to the key that makes it
// unless shared.
func (h searchHandler) SaveSearch(_ context.Context, req *v1.SaveSearchRequest) (*v1.SaveSearchResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.srch.ensureSaved()
	switch name := req.GetName(); {
	case !savedName.MatchString(name):
		return nil, fault.New(fault.Invalid, "name: is 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\"")
	case len(req.GetDescription()) > 256 || strings.ContainsFunc(req.GetDescription(), unicode.IsControl):
		return nil, fault.New(fault.Invalid, "description: is at most 256 bytes without control characters")
	case len(req.GetQuery()) > 4096:
		return nil, fault.New(fault.Invalid, "query: is at most 4096 bytes")
	case strings.Contains(req.GetQuery(), "PatientName"):
		return nil, fault.New(fault.Invalid, "query: a condition may not read who the patient is")
	}
	k := key(req.GetTenant(), req.GetName())
	cur, exists := s.srch.saved[k]
	switch {
	case req.GetReplace() && !exists:
		return nil, fault.New(fault.NotFound, "the tenant has no saved search of that name")
	case req.GetReplace() && req.GetEtag() == "":
		return nil, fault.New(fault.Invalid, "etag: a replace names the version it changes")
	case req.GetReplace() && req.GetEtag() != cur.GetEtag():
		return nil, tenant.StaleETag("saved search")
	case !req.GetReplace() && exists:
		return nil, fault.New(fault.Conflict, "the tenant has a saved search of that name")
	}
	now := timestamppb.New(s.now())
	ss := &v1.SavedSearch{Name: req.GetName(), Level: req.GetLevel(), Query: req.GetQuery(), Order: req.GetOrder(), Description: req.GetDescription(),
		Shared: req.GetShared(), OwnerKeyId: "key_fake", OwnerHolder: "the fake caller", Created: now, Updated: now, Etag: s.srch.nextEtag()}
	if ss.GetLevel() == v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		ss.Level = v1.SearchLevel_SEARCH_LEVEL_SERIES
	}
	if exists {
		ss.Created, ss.OwnerKeyId, ss.OwnerHolder = cur.GetCreated(), cur.GetOwnerKeyId(), cur.GetOwnerHolder()
	}
	s.srch.saved[k] = ss
	return &v1.SaveSearchResponse{SavedSearch: proto.Clone(ss).(*v1.SavedSearch)}, nil
}

// GetSavedSearch answers a saved search of the tenant by name.
func (h searchHandler) GetSavedSearch(_ context.Context, req *v1.GetSavedSearchRequest) (*v1.GetSavedSearchResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.srch.ensureSaved()
	ss, ok := s.srch.saved[key(req.GetTenant(), req.GetName())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no saved search of that name")
	}
	return &v1.GetSavedSearchResponse{SavedSearch: proto.Clone(ss).(*v1.SavedSearch)}, nil
}

// ListSavedSearches answers the tenant's saved searches in order of name, a
// page at a time.
func (h searchHandler) ListSavedSearches(_ context.Context, req *v1.ListSavedSearchesRequest) (*v1.ListSavedSearchesResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.srch.ensureSaved()
	all := s.savedOf(req.GetTenant())
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListSavedSearchesResponse{SavedSearches: all[from:to], NextPageToken: next}, nil
}

// DeleteSavedSearch removes a saved search, only the version the etag names
// when one is given.
func (h searchHandler) DeleteSavedSearch(_ context.Context, req *v1.DeleteSavedSearchRequest) (*v1.DeleteSavedSearchResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.srch.ensureSaved()
	k := key(req.GetTenant(), req.GetName())
	cur, ok := s.srch.saved[k]
	switch {
	case !ok:
		return nil, fault.New(fault.NotFound, "the tenant has no saved search of that name")
	case req.GetEtag() != "" && req.GetEtag() != cur.GetEtag():
		return nil, tenant.StaleETag("saved search")
	}
	delete(s.srch.saved, k)
	return &v1.DeleteSavedSearchResponse{}, nil
}

// savedRun makes a request that names a saved search the search it stands
// for: the saved search's level, and a refusal when the request also names a
// level, a condition or an order, as the server refuses it.
func (s *Server) savedRun(req *v1.SearchRequest) (*v1.SearchRequest, error) {
	if req.GetSavedSearch() == "" {
		return req, nil
	}
	if req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED || req.GetQuery() != "" || len(req.GetOrder()) > 0 {
		return nil, fault.New(fault.Invalid, "saved_search: runs the search as it was saved; give no level, query or order beside it")
	}
	s.srch.ensureSaved()
	ss, ok := s.srch.saved[key(req.GetTenant(), req.GetSavedSearch())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no saved search of that name")
	}
	run := proto.Clone(req).(*v1.SearchRequest)
	run.Level, run.Order = ss.GetLevel(), ss.GetOrder()
	return run, nil
}
