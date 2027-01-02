// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// searchService is SearchService: a tenant's patients, studies and series
// found by a condition on the values their files hold, read from its
// database alone.
type searchService struct{ c *core }

var _ nopacsv1connect.SearchServiceHandler = searchService{}

// maxSearchQuery bounds a search's condition text.
const maxSearchQuery = 4096

// searchLevel returns the level a request asks for.
func searchLevel(l v1.SearchLevel) (query.Level, error) {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED, v1.SearchLevel_SEARCH_LEVEL_SERIES:
		return query.LevelSeries, nil
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return query.LevelStudy, nil
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return query.LevelPatient, nil
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return query.LevelInstance, nil
	}
	return "", invalid("level", "is a level the contract defines")
}

// Search answers a page of a search.
func (s searchService) Search(ctx context.Context, req *v1.SearchRequest) (*v1.SearchResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.SearchServiceSearchProcedure)
	if err != nil {
		return nil, err
	}
	// The condition is read first, so a condition that does not parse is
	// refused once the caller is known.
	node, bad := searchCondition(req)
	details := searchDetails(req)
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	if bad != nil {
		return nil, c.failIn(d, st, bad)
	}
	// facts are the entry's: the check's, or for a saved search's run the
	// fields of the condition it keeps, once read.
	var facts access.Facts
	fail := func(err error) error { return c.failWith(d, st, facts, err) }
	q := tenant.SearchQuery{Condition: node, Count: req.GetCount(), Hide: originalsFor(d) == tenant.OriginalsHidden, Now: c.now()}
	var saved savedRun
	if req.GetSavedSearch() != "" {
		if saved, err = c.savedSearchRun(ctx, p, d, req); err != nil {
			return nil, fail(err)
		}
		facts.Details = saved.details
		q.Condition, q.Level, q.Order = saved.node, saved.level, saved.order
	} else {
		if q.Level, err = searchLevel(req.GetLevel()); err != nil {
			return nil, fail(err)
		}
		if q.Condition, err = resolveCondition(q.Condition, q.Level); err != nil {
			return nil, fail(err)
		}
		order, err := requestOrder(req)
		if err == nil {
			q.Order, err = resolveOrder(order, q.Level)
		}
		if err != nil {
			return nil, fail(err)
		}
	}
	if q.Page, err = pageWithin(req.GetPageSize(), req.GetPageToken(), MaxSearchPageTokenLength, "is at most 2 KiB"); err != nil {
		return nil, fail(err)
	}
	// The cursor of an ordered search holds a row's sort values, so the
	// caller is given it sealed and hands it back sealed; a saved search's
	// is sealed too, bound to the saved search as it is now.
	bound := pageTokenContext(req.GetTenant(), q.Order) + saved.bound
	sealed := len(q.Order) > 0 || saved.bound != ""
	if sealed {
		if q.Page.Cursor, err = c.openPageToken(q.Page.Cursor, bound); err != nil {
			return nil, fail(err)
		}
	}
	if err := c.sortRows(ctx, st, &q); err != nil {
		return nil, fail(err)
	}
	if req.GetFacet() != "" {
		f, ferr := facetField(req.GetFacet())
		if ferr != nil {
			return nil, fail(ferr)
		}
		q.Facet = &f
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, fail(err)
	}
	exact := false
	if m != nil {
		base := facts.Details
		if base == nil {
			base = details
		}
		command := "nopacs search " + req.GetTenant() + " '<the same condition>' --level " + string(q.Level)
		more, ok, merr := c.maskSearch(d, m, &q, command)
		facts.Details, exact = withDetails(base, more), ok
		if merr != nil {
			return nil, fail(merr)
		}
	}
	if req.GetCount() || q.Facet != nil {
		if q.CountRows, err = c.values().OnTenant(st).SearchFacetRows(ctx); err != nil {
			return nil, fail(err)
		}
	}
	got, err := p.Search(ctx, q)
	if err != nil {
		return nil, fail(listError(err, q.Page.Cursor))
	}
	// The series as read, before the mask empties the UIDs a series'
	// defacing is found by: what defacing did names no value of a file, so
	// it is answered as the catalog's reads answer it (withDefacing).
	read := slices.Clone(got.Series)
	if m != nil {
		if err := m.page(ctx, &asReceived{p: p}, &got, exact); err != nil {
			return nil, fail(err)
		}
	}
	if sealed {
		if got.Next, err = c.sealPageToken(got.Next, bound); err != nil {
			return nil, fail(err)
		}
	}
	// q.Hide still set says the search left out the rows archived as
	// received. Whether the tenant holds one is not asked: no index answers
	// it but by reading the tenant's series, and the answer, set from the
	// key and the tenant's mask alone, tells the caller nothing it did not
	// know.
	out := &v1.SearchResponse{NextPageToken: got.Next, TotalIsLowerBound: got.AtLeast, OriginalsMayBeOmitted: q.Hide}
	if got.Counted {
		n := got.Total
		out.TotalCount = &n
		if m != nil && got.PatientCount < maskFloor {
			out.TotalCount, out.TotalIsLowerBound, out.TotalFewerThan = nil, false, maskFloor
		}
	}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	for i, it := range got.Patients {
		pm := patientMessage(it)
		pm.Topics = rowTopics(got.Topics, i)
		out.Patients = append(out.Patients, pm)
	}
	for i, it := range got.Studies {
		sm := studyMessage(it)
		sm.ValuesWithheld = m != nil && it.AsReceived
		sm.Topics = rowTopics(got.Topics, i)
		out.Studies = append(out.Studies, sm)
	}
	for i, it := range got.Series {
		sm := seriesMessage(it)
		sm.ValuesWithheld = m != nil && it.AsReceived
		sm.Topics = rowTopics(got.Topics, i)
		out.Series = append(out.Series, sm)
	}
	if err := withDefacing(ctx, p, d.Masked(), read, out.Series); err != nil {
		return nil, fail(err)
	}
	c.record(d, st, master.OutcomeDone, "", facts)
	for _, it := range got.Instances {
		im := searchInstanceMessage(it)
		// A masked instance is the one whose UIDs the mask withheld.
		im.ValuesWithheld = m != nil && it.SOPInstanceUID == ""
		out.Instances = append(out.Instances, im)
	}
	var blurred []*v1.FacetValue
	for _, f := range got.Facet {
		fv := &v1.FacetValue{Value: f.Value, Count: f.Count}
		if m != nil && f.Patients < maskFloor {
			// A blurred value's place in an order by count would tell
			// its count: such values follow the rest, by value.
			fv.Count, fv.FewerThan = 0, maskFloor
			blurred = append(blurred, fv)
			continue
		}
		out.Facet = append(out.Facet, fv)
	}
	slices.SortFunc(blurred, func(a, b *v1.FacetValue) int { return strings.Compare(a.GetValue(), b.GetValue()) })
	out.Facet = append(out.Facet, blurred...)
	return out, nil
}

// ListSearchAttributes answers the attributes a tenant's search holds.
func (s searchService) ListSearchAttributes(ctx context.Context, req *v1.ListSearchAttributesRequest) (*v1.ListSearchAttributesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.SearchServiceListSearchAttributesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	got, err := p.SearchAttributes(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rows, err := p.SearchInstanceRows(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	extras, err := p.SearchExtras(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	owing, err := p.SeriesOwingSearch(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	withheld := c.maskedTotals(ctx, d, st)
	out := &v1.ListSearchAttributesResponse{SeriesOwing: owing}
	if withheld {
		out.SeriesOwing, out.CountsWithheld = 0, true
	}
	described := map[string]search.Description{}
	for _, d := range search.Descriptions() {
		described[d.Field] = d
	}
	for _, a := range got {
		d := described[a.Field]
		state := search.ExtraBuilding
		if a.Ready {
			state = search.ExtraReady
		}
		out.Attributes = append(out.Attributes, &v1.SearchAttribute{Field: a.Field, Ready: a.Ready, SeriesSkipped: a.SeriesSkipped,
			Description: d.Text, Kind: d.Kind, Example: d.Example, Multi: d.Multi, Aliases: d.Aliases, AliasLevel: d.AliasLevel,
			Sortable: sortable(a.Field, query.LevelSeries), State: state})
		if withheld {
			// The series a backfill could not read count those archived as
			// received too.
			last := out.Attributes[len(out.Attributes)-1]
			last.SeriesSkipped, last.CountsWithheld = 0, true
		}
	}
	for _, x := range extras {
		out.Attributes = append(out.Attributes, extraAttributeMessage(x.Extra))
	}
	for _, d := range search.Descriptions() {
		if !search.Known(d.Field) {
			out.CatalogFields = append(out.CatalogFields, &v1.SearchCatalogField{Field: d.Field, Level: d.Level, Description: d.Text, Kind: d.Kind,
				Example: d.Example, Aliases: d.Aliases, Sortable: sortable(d.Field, query.Level(d.Level))})
		}
	}
	out.CatalogFields = append(out.CatalogFields, &v1.SearchCatalogField{Field: search.InstanceSOPField, Level: string(query.LevelInstance),
		Description: "The instance's SOP Instance UID, as archived.", Kind: search.KindUID, Example: "1.2.826.0.1.3680043.8.498.3",
		Aliases: []string{"SOPInstanceUID", "(0008,0018)"}, Sortable: sortable(search.InstanceSOPField, query.LevelInstance)})
	for _, a := range search.InstanceAttributes() {
		m := &v1.SearchAttribute{Field: a.Keyword, Ready: rows.Ready, SeriesSkipped: rows.SeriesSkipped,
			Description: a.Description, Kind: a.Kind(), Example: a.Example, Multi: a.Multi, Sortable: sortable(a.Keyword, query.LevelInstance)}
		if withheld {
			m.SeriesSkipped, m.CountsWithheld = 0, true
		}
		out.InstanceAttributes = append(out.InstanceAttributes, m)
	}
	return out, nil
}

// rowTopics returns the topics of the row at index i of a page, from the
// store's one entry per row (tenant.SearchResult.Topics); none when the
// store answered no entry for it.
func rowTopics(topics [][]string, i int) []string {
	if i < len(topics) {
		return topics[i]
	}
	return nil
}

// searchInstanceMessage returns an instance a search answers as the
// contract's.
func searchInstanceMessage(s tenant.SearchInstance) *v1.SearchInstance {
	m := &v1.SearchInstance{
		PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, SeriesLabel: s.SeriesLabel, SeriesInstanceUid: s.SeriesUID,
		SopInstanceUid: s.SOPInstanceUID, SopClassUid: s.SOPClassUID, SizeBytes: s.Size, ArchiveTime: timestamp(s.Archived),
		SeriesId: s.SeriesID, StudyId: s.StudyID, PatientId: s.PatientID,
	}
	if s.HasInstanceNumber {
		n := s.InstanceNumber
		m.InstanceNumber = &n
	}
	return m
}

// sortable reports whether a search of level may be sorted by the field
// written as name: what ResolveOrder of an order of that field alone
// accepts.
func sortable(name string, level query.Level) bool {
	f, err := query.ParseField(name)
	if err != nil {
		return false
	}
	_, err = search.Registry().ResolveOrder([]query.OrderField{{Field: f}}, level)
	return err == nil
}

// resolveCondition returns n, a condition read at level, as the catalog's
// own fields name it (query.Registry.Resolve): each DICOM keyword or tag
// that names a catalog field replaced by the field, so the audit, the page
// token and the compiled query name one field whichever was written, and a
// value compared with a UID that is not one (PS3.5 9.1) refused, naming the
// field and the value's place, never the value.
func resolveCondition(n query.Node, level query.Level) (query.Node, error) {
	r, err := search.Registry().Resolve(n, level)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, err.Error())
	}
	return r, nil
}

// facetField reads a search's facet: a field, or an alias of one, which
// becomes the field it names. An alias kept to one level (ModalitiesInStudy)
// means a study holding a series of a value, which counts no value of the
// study's own: it is refused, naming the field that facets the series.
func facetField(text string) (query.Field, error) {
	f, err := query.ParseField(text)
	if err != nil {
		return query.Field{}, fault.Wrap(fault.Invalid, err, "facet: "+err.Error())
	}
	a, ok := search.Registry().Alias(f)
	if !ok {
		return f, nil
	}
	if a.At != "" {
		return query.Field{}, invalid("facet", query.FieldString(f)+" names a study by the values of its series; facet "+a.Target+" in a search of series")
	}
	return query.ParseField(a.Target)
}

// searchCondition reads a search's condition: nil for none, and the error
// of one that is too long or does not parse.
func searchCondition(req *v1.SearchRequest) (query.Node, error) {
	switch {
	case len(req.GetQuery()) > maxSearchQuery:
		return nil, invalid("query", "is at most 4096 bytes")
	case strings.TrimSpace(req.GetQuery()) == "":
		return nil, nil
	}
	n, err := query.Parse(req.GetQuery())
	if err != nil {
		// The parser's message already names the query and the offset.
		return nil, fault.Wrap(fault.Invalid, err, err.Error())
	}
	return n, nil
}

// searchDetails are what the log keeps of a search: its level and the
// catalog fields its condition compares (an alias recorded as the field it
// names), never a value, the facet's field, and the order's fields and
// directions.
func searchDetails(req *v1.SearchRequest) map[string]string {
	details := map[string]string{"level": strings.ToLower(strings.TrimPrefix(req.GetLevel().String(), "SEARCH_LEVEL_"))}
	level, lerr := searchLevel(req.GetLevel())
	if lerr != nil {
		level = query.LevelSeries
	}
	conditionDetails(details, req.GetQuery(), level)
	if req.GetFacet() != "" {
		name := req.GetFacet()
		if f, err := facetField(name); err == nil {
			name = query.FieldString(f)
		}
		details["facet"] = clip(name, 128)
	}
	order, err := requestOrder(req)
	orderDetails(details, order, err, level)
	if name := req.GetSavedSearch(); name != "" {
		// A name that cannot be one is recorded as such: it is free text
		// until checked.
		details[detailSaved] = invalidValue
		if tenant.ValidateSavedSearchName(name) == nil {
			details[detailSaved] = name
		}
	}
	return details
}

// conditionDetails records in details the catalog fields a condition read
// at level compares, or "invalid" under "query" for one that does not parse
// or resolve: the fields of the search's audit entry, the export's and a
// batch send's alike.
func conditionDetails(details map[string]string, text string, level query.Level) {
	node, err := searchCondition(&v1.SearchRequest{Query: text})
	if err == nil {
		node, err = resolveCondition(node, level)
	}
	if err != nil {
		details["query"] = "invalid"
	} else if fields := query.Fields(node); len(fields) > 0 {
		details["fields"] = clip(strings.Join(fields, ","), 512)
	}
}
