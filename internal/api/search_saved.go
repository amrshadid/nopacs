// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of saved searches' entries.
const (
	// detailSaved names, in a search's entry, the saved search it ran.
	detailSaved = "saved"
	// detailShared says, in a save's entry, that the search is shared.
	detailShared = "shared"
)

// localHolder is the holder a saved search the local operator makes names.
const localHolder = "the local operator"

// savedViewer returns the caller as the rules of saved searches see it: its
// key's line of rotations (master.FindRotatedFrom), so a key rotated into
// another keeps the searches it made, its role on the tenant and its mask.
func (c *core) savedViewer(ctx context.Context, d access.Decision) (tenant.SavedSearchViewer, error) {
	ref, _ := d.Tenant()
	p := d.Principal()
	v := tenant.SavedSearchViewer{Role: p.Role(master.TenantScope(ref.ID)), Masked: d.Masked()}
	if p.IsLocalOperator() {
		v.Line = []string{tenant.SavedSearchLocalOwner}
		return v, nil
	}
	v.Line = []string{p.KeyID()}
	if _, err := master.FindRotatedFrom(ctx, c.master, p.KeyID(), func(id string) bool {
		v.Line = append(v.Line, id)
		return false
	}); err != nil {
		return v, err
	}
	return v, nil
}

// savedOwner returns the owner and holder a saved search the caller makes
// is kept under.
func savedOwner(d access.Decision) (string, string) {
	p := d.Principal()
	if p.IsLocalOperator() {
		return tenant.SavedSearchLocalOwner, localHolder
	}
	k, _ := p.Key()
	return k.ID, k.Holder
}

// levelName returns the name a saved search keeps of a search level.
func levelName(l query.Level) string { return string(l) }

// levelOf returns the contract's level of a level a saved search keeps.
func levelOf(name string) v1.SearchLevel {
	switch query.Level(name) {
	case query.LevelStudy:
		return v1.SearchLevel_SEARCH_LEVEL_STUDY
	case query.LevelPatient:
		return v1.SearchLevel_SEARCH_LEVEL_PATIENT
	case query.LevelInstance:
		return v1.SearchLevel_SEARCH_LEVEL_INSTANCE
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES
}

// savedMessage returns s as v is answered it: its condition and description
// left out, with query_withheld and description_withheld, when v may not
// read them (SavedSearchViewer.Withheld). The description is free text and
// may name a patient as a condition's value may, so it follows the same
// rule; one save or replace writes both, so one flag decides for both.
func savedMessage(s tenant.SavedSearch, v tenant.SavedSearchViewer, holder func(tenant.SavedSearch) string) *v1.SavedSearch {
	out := &v1.SavedSearch{Name: s.Name, Level: levelOf(s.Level), Query: s.Query, Description: s.Description, Shared: s.Shared,
		OwnerKeyId: s.OwnerKey, OwnerHolder: holder(s), Created: timestamp(s.Created), Updated: timestamp(s.Updated), Etag: s.ETag()}
	if v.Withheld(s) {
		out.Query, out.QueryWithheld = "", true
		out.Description, out.DescriptionWithheld = "", true
	}
	// The order is kept as PrintOrder wrote it, so it reads back.
	order, _ := query.ParseOrder(s.Order)
	for _, o := range order {
		out.Order = append(out.Order, &v1.SearchOrder{Field: query.FieldString(o.Field), Descending: o.Descending})
	}
	return out
}

// savedHolders returns what names the holder of a saved search's key in an
// answer: the holder the master keeps of the key now, read once for each key
// of the answer, so a holder a key was given since the search was saved is
// the one shown. The holder stored with the search, which is what the key
// named when it made it, is shown only when the master no longer holds the
// key or cannot be read, and for the local operator, who is no key.
func (c *core) savedHolders(ctx context.Context) func(tenant.SavedSearch) string {
	known := map[string]string{}
	return func(s tenant.SavedSearch) string {
		if s.OwnerKey == tenant.SavedSearchLocalOwner {
			return s.OwnerHolder
		}
		if h, ok := known[s.OwnerKey]; ok {
			return h
		}
		h := s.OwnerHolder
		if k, err := c.master.Key(ctx, s.OwnerKey); err == nil && k.Holder != "" {
			h = k.Holder
		}
		known[s.OwnerKey] = h
		return h
	}
}

// savedDetails are what the log keeps of a save: the level, the condition's
// fields, the order's fields and directions, and whether it is shared,
// never a value. The level is the one saved: a save that leaves it out
// keeps series (searchLevel), so the entry says series.
func savedDetails(r *v1.SaveSearchRequest) map[string]string {
	level := r.GetLevel()
	if level == v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		level = v1.SearchLevel_SEARCH_LEVEL_SERIES
	}
	details := searchDetails(&v1.SearchRequest{Level: level, Query: r.GetQuery(), Order: r.GetOrder()})
	if r.GetShared() {
		details[detailShared] = "true"
	}
	return details
}

// savedObject is the object of a saved search's entry: its name, or
// invalidValue for text that cannot be one, which is the caller's free text
// until checked.
func savedObject(name string) string {
	if tenant.ValidateSavedSearchName(name) != nil {
		return invalidValue
	}
	return name
}

// roleNeeded returns the refusal of a change of a saved search that needs
// role, which v does not hold, or nil.
func roleNeeded(v tenant.SavedSearchViewer, role master.Role) error {
	if v.Role.Includes(role) {
		return nil
	}
	return fault.New(fault.Denied, "the change of this saved search needs "+string(role)+" on the tenant: a shared search is made, changed and removed by a writer, another key's private search removed by an admin")
}

// SaveSearch makes or replaces a saved search.
func (s searchService) SaveSearch(ctx context.Context, req *v1.SaveSearchRequest) (*v1.SaveSearchResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.SearchServiceSaveSearchProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	refuse := func(err error) error { return c.failNow(ctx, d, st, access.Facts{}, err) }
	if err := tenant.ValidateSavedSearchName(req.GetName()); err != nil {
		return nil, refuse(fieldOf("name", err))
	}
	if err := tenant.ValidateSavedSearchDescription(req.GetDescription()); err != nil {
		return nil, refuse(fieldOf("description", err))
	}
	if req.GetReplace() != (req.GetEtag() != "") {
		return nil, refuse(invalid("etag", "is given with replace, and only with it: the saved search's etag as it was read"))
	}
	want, err := tenant.ParseETag(req.GetEtag())
	if err != nil {
		return nil, refuse(fieldOf("etag", err))
	}
	v, err := c.savedViewer(ctx, d)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// The search is checked as a search checks it, so what is saved is what
	// a search would serve now.
	sr := &v1.SearchRequest{Tenant: req.GetTenant(), Level: req.GetLevel(), Query: req.GetQuery(), Order: req.GetOrder()}
	node, level, order, err := c.checkSearch(ctx, p, d, sr)
	if err != nil {
		return nil, refuse(err)
	}
	text := ""
	if node != nil {
		text = query.Print(node)
	}
	entry := changeEntry(d, access.Facts{})
	if !req.GetReplace() {
		if err := roleNeeded(v, tenant.CreateRole(req.GetShared())); err != nil {
			return nil, refuse(err)
		}
		owner, holder := savedOwner(d)
		// The stores keep times to the microsecond: the answer is what a
		// read gives, its etag the one a replace names.
		now := c.now().UTC().Truncate(time.Microsecond)
		saved := tenant.SavedSearch{Name: req.GetName(), Level: levelName(level), Query: text, Order: query.PrintOrder(order),
			Description: req.GetDescription(), OwnerKey: owner, OwnerHolder: holder, QueryMasked: d.Masked(), Shared: req.GetShared(),
			Created: now, Updated: now}
		if err := p.CreateSavedSearch(ctx, saved, v.Line, entry, c.roleGuard(d, tenant.CreateRole(req.GetShared()))); err != nil {
			return nil, c.savedFailed(ctx, d, st, err)
		}
		return &v1.SaveSearchResponse{SavedSearch: savedMessage(saved, v, c.savedHolders(ctx))}, nil
	}
	// The role a replace needs is of the row as the transaction reads it,
	// so the check sets it and the guard, run after, asks the master for it.
	need := master.RoleReader
	check := func(stored tenant.SavedSearch) error {
		role, err := v.ReplaceRole(stored, req.GetShared())
		if err == nil {
			err = roleNeeded(v, role)
		}
		need = role
		return err
	}
	guard := func(ctx context.Context) error { return c.roleGuard(d, need)(ctx) }
	got, err := p.ReplaceSavedSearch(ctx, tenant.SavedSearchChange{Name: req.GetName(), Level: levelName(level), Query: text,
		Order: query.PrintOrder(order), Description: req.GetDescription(), Shared: req.GetShared(), QueryMasked: d.Masked(),
		Want: want, Now: c.now()}, check, entry, guard)
	if err != nil {
		return nil, c.savedFailed(ctx, d, st, err)
	}
	return &v1.SaveSearchResponse{SavedSearch: savedMessage(got, v, c.savedHolders(ctx))}, nil
}

// savedFailed records a change of a saved search the store refused and
// returns its API error: a refusal of the caller's key as the check answers
// one, anything else in the tenant's log now.
func (c *core) savedFailed(ctx context.Context, d access.Decision, st tenant.Store, err error) error {
	if _, refusal := access.RefusedAtChange(err); refusal != nil {
		return c.failWith(d, st, access.Facts{}, err)
	}
	return c.failNow(ctx, d, st, access.Facts{}, err)
}

// GetSavedSearch answers a saved search the caller may see.
func (s searchService) GetSavedSearch(ctx context.Context, req *v1.GetSavedSearchRequest) (*v1.GetSavedSearchResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.SearchServiceGetSavedSearchProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	saved, v, err := c.visibleSaved(ctx, p, d, req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetSavedSearchResponse{SavedSearch: savedMessage(saved, v, c.savedHolders(ctx))}, nil
}

// visibleSaved returns the saved search of the name and the caller as the
// rules see it, or NotFound, the same answer, for one the caller may not
// see.
func (c *core) visibleSaved(ctx context.Context, p tenant.Pipeline, d access.Decision, name string) (tenant.SavedSearch, tenant.SavedSearchViewer, error) {
	if err := tenant.ValidateSavedSearchName(name); err != nil {
		return tenant.SavedSearch{}, tenant.SavedSearchViewer{}, fieldOf("name", err)
	}
	v, err := c.savedViewer(ctx, d)
	if err != nil {
		return tenant.SavedSearch{}, v, err
	}
	saved, err := p.SavedSearch(ctx, name)
	if err != nil {
		return tenant.SavedSearch{}, v, err
	}
	if !v.Sees(saved) {
		return tenant.SavedSearch{}, v, tenant.SavedSearchNotFound()
	}
	return saved, v, nil
}

// ListSavedSearches answers a page of the saved searches the caller may
// see.
func (s searchService) ListSavedSearches(ctx context.Context, req *v1.ListSavedSearchesRequest) (*v1.ListSavedSearchesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.SearchServiceListSavedSearchesProcedure)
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
	v, err := c.savedViewer(ctx, d)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListSavedSearches(ctx, v.Filter(), page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListSavedSearchesResponse{NextPageToken: next}
	holder := c.savedHolders(ctx)
	for _, it := range items {
		out.SavedSearches = append(out.SavedSearches, savedMessage(it, v, holder))
	}
	return out, nil
}

// DeleteSavedSearch removes a saved search.
func (s searchService) DeleteSavedSearch(ctx context.Context, req *v1.DeleteSavedSearchRequest) (*v1.DeleteSavedSearchResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.SearchServiceDeleteSavedSearchProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := tenant.ValidateSavedSearchName(req.GetName()); err != nil {
		return nil, c.failNow(ctx, d, st, access.Facts{}, fieldOf("name", err))
	}
	want, err := tenant.ParseETag(req.GetEtag())
	if err != nil {
		return nil, c.failNow(ctx, d, st, access.Facts{}, fieldOf("etag", err))
	}
	v, err := c.savedViewer(ctx, d)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	need := master.RoleReader
	check := func(stored tenant.SavedSearch) error {
		role, err := v.DeleteRole(stored)
		if err == nil {
			err = roleNeeded(v, role)
		}
		need = role
		return err
	}
	guard := func(ctx context.Context) error { return c.roleGuard(d, need)(ctx) }
	if err := p.DeleteSavedSearch(ctx, req.GetName(), want, check, changeEntry(d, access.Facts{}), guard); err != nil {
		return nil, c.savedFailed(ctx, d, st, err)
	}
	return &v1.DeleteSavedSearchResponse{}, nil
}

// checkSearch reads a search's level, condition and order as Search does,
// and asks the tenant for a page of one row of the condition under the
// caller's own mask, so a condition no index serves, or that names an
// attribute still being filled, is refused with the message a search
// gives. The order runs too, on a page of one row, as a search runs it: an
// order the tenant cannot sort by (a field still being filled) is refused at
// save, not only when the saved search is run. The order is only checked
// (SearchQuery.OrderCheck): nothing is counted or sorted, so a search that
// matches more rows than search.sort-rows still saves; that bound applies when
// the saved search runs.
func (c *core) checkSearch(ctx context.Context, p tenant.Pipeline, d access.Decision, req *v1.SearchRequest) (query.Node, query.Level, []query.OrderField, error) {
	node, err := searchCondition(req)
	if err != nil {
		return nil, "", nil, err
	}
	level, err := searchLevel(req.GetLevel())
	if err != nil {
		return nil, "", nil, err
	}
	if node, err = resolveCondition(node, level); err != nil {
		return nil, "", nil, err
	}
	order, err := requestOrder(req)
	if err == nil {
		order, err = resolveOrder(order, level)
	}
	if err != nil {
		return nil, "", nil, err
	}
	q := tenant.SearchQuery{Condition: node, Level: level, Page: master.Page{Limit: 1}, Hide: originalsFor(d) == tenant.OriginalsHidden, Now: c.now()}
	if _, err := p.Search(ctx, q); err != nil {
		return nil, "", nil, err
	}
	if len(order) > 0 {
		q.Order, q.OrderCheck, q.SortRows = order, true, 1
		if _, err := p.Search(ctx, q); err != nil {
			return nil, "", nil, err
		}
	}
	return node, level, order, nil
}

// savedRun is what a saved search gives a search's run: its condition,
// level and order in place of the request's, the details of its entry,
// and what its page tokens are bound to beside the order: the name and the
// etag, so a token of a run made before a replace no longer opens.
type savedRun struct {
	node    query.Node
	level   query.Level
	order   []query.OrderField
	details map[string]string
	bound   string
}

// savedSearchRun reads the saved search a search names, as the caller may
// see it, or the refusal: a request that gives a level, a condition or an
// order beside it is invalid, and one the caller may not see is NotFound.
func (c *core) savedSearchRun(ctx context.Context, p tenant.Pipeline, d access.Decision, req *v1.SearchRequest) (savedRun, error) {
	if req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED || req.GetQuery() != "" || len(req.GetOrder()) > 0 {
		return savedRun{}, invalid("saved_search", "takes the place of level, query and order, which are left empty with it")
	}
	saved, _, err := c.visibleSaved(ctx, p, d, req.GetSavedSearch())
	if err != nil {
		return savedRun{}, fieldOf("saved_search", err)
	}
	run := savedRun{level: query.Level(saved.Level)}
	// The kept forms were printed from a resolved tree and order, so they
	// read back; a field since removed from the search tables is refused
	// naming the saved search.
	if strings.TrimSpace(saved.Query) != "" {
		if run.node, err = query.Parse(saved.Query); err == nil {
			run.node, err = resolveCondition(run.node, run.level)
		}
	}
	if err == nil {
		if run.order, err = query.ParseOrder(saved.Order); err == nil {
			run.order, err = resolveOrder(run.order, run.level)
		}
	}
	if err != nil {
		return savedRun{}, fault.Wrap(fault.Invalid, err, "saved_search: "+saved.Name+" no longer runs: "+fault.Message(err))
	}
	run.details = map[string]string{"level": levelName(run.level), detailSaved: saved.Name}
	if fields := query.Fields(run.node); len(fields) > 0 {
		run.details["fields"] = clip(strings.Join(fields, ","), 512)
	}
	if len(run.order) > 0 {
		run.details[detailOrder] = clip(query.PrintOrder(run.order), 512)
	}
	if req.GetFacet() != "" {
		run.details["facet"] = searchDetails(req)["facet"]
	}
	run.bound = "\x00saved\x00" + saved.Name + "\x00" + saved.ETag()
	return run, nil
}
