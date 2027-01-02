// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the calls of the header search screens. The condition a
// person types may hold a patient's name or identifier as a literal, so it is
// kept only in the screen's state and never in a heading, a note or a log.

// searchParams is what a search asks for: the level whose rows are listed, the
// condition, whether to count the rows that match, and a field to list the
// values of. The same request, page after page, is how the command line asks.
type searchParams struct {
	level v1.SearchLevel
	query string
	count bool
	facet string
	// order is the fields the rows are sorted by, at most three; none keeps
	// the order the rows were archived.
	order []*v1.SearchOrder
	// saved, when set, is the name of a saved search the request runs in place
	// of the level, the condition and the order, which the server then
	// refuses beside it; level is kept only to draw the right columns.
	saved string
}

// maxSearchOrder is how many fields a search may be sorted by.
const maxSearchOrder = 3

// orderWords writes an order as the command line's --order takes it: each
// field, " desc" after a descending one, joined by ", ".
func orderWords(order []*v1.SearchOrder) string {
	parts := make([]string, len(order))
	for i, o := range order {
		parts[i] = o.GetField()
		if o.GetDescending() {
			parts[i] += " desc"
		}
	}
	return strings.Join(parts, ", ")
}

// searchRequest is the request for one page of a search: what every page of
// the same search asks, and the page token.
func searchRequest(tenant, token string, p searchParams) *v1.SearchRequest {
	if p.saved != "" {
		return &v1.SearchRequest{Tenant: tenant, SavedSearch: p.saved, PageSize: pageSize, PageToken: token, Count: p.count, Facet: p.facet}
	}
	return &v1.SearchRequest{Tenant: tenant, Level: p.level, Query: p.query, PageSize: pageSize, PageToken: token,
		Count: p.count, Facet: p.facet, Order: p.order}
}

// SearchRequestFields lists the fields of a search request the program sets
// when a search carries everything it can ask for, so a test can hold the
// program to the fields of the contract.
func SearchRequestFields() []string {
	// A saved search's run replaces the level, the condition and the order, so
	// the fields are what the two kinds of request set between them.
	var out []string
	for _, p := range []searchParams{
		{level: v1.SearchLevel_SEARCH_LEVEL_STUDY, query: "q", count: true, facet: "f", order: []*v1.SearchOrder{{Field: "study.date", Descending: true}}},
		{saved: "s", count: true, facet: "f"},
	} {
		searchRequest("tenant", "token", p).ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
			if name := string(fd.Name()); !slices.Contains(out, name) {
				out = append(out, name)
			}
			return true
		})
	}
	slices.Sort(out)
	return out
}

// searchPageMsg is a page of a search. The count and the facet come with a page
// when the request asked for them.
type searchPageMsg struct {
	page  pageMsg
	total *int64
	lower bool
	facet []*v1.FacetValue
	// first says this is the page that opens the results: the answer a form
	// waits for before it shows them.
	first bool
	// params is the search the page answers, so a screen that asked for it
	// opens the results of that search.
	params searchParams
}

// searchLevelWords are the levels the form offers, as the command takes them.
var searchLevelWords = []string{"series", "study", "patient", "instance"}

// searchLevelOf is the level a word stands for.
func searchLevelOf(word string) v1.SearchLevel {
	switch word {
	case "study":
		return v1.SearchLevel_SEARCH_LEVEL_STUDY
	case "patient":
		return v1.SearchLevel_SEARCH_LEVEL_PATIENT
	case "instance":
		return v1.SearchLevel_SEARCH_LEVEL_INSTANCE
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES
}

// searchColumns are the columns of a search's rows, by level.
func searchColumns(level v1.SearchLevel) []column {
	switch level {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return []column{{"PATIENT", 12, 40}, {"STUDY", 12, 40}, {"DATE", 8, 10}, {"SERIES", 5, 6}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}, {"TOPICS", 6, 40}}
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return []column{{"PATIENT", 7, 40}, {"STUDIES", 8, 8}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}, {"TOPICS", 6, 40}}
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		// The columns that place the file come first: a narrow screen leaves
		// the last ones out.
		return []column{{"PATIENT", 12, 40}, {"STUDY", 12, 40}, {"SERIES", 10, 40}, {"NUMBER", 6, 8}, {"SOP INSTANCE UID", 16, 64}, {"SIZE", 6, 10}, {"SOP CLASS", 9, 44}}
	}
	return []column{{"PATIENT", 12, 40}, {"STUDY", 12, 40}, {"SERIES", 10, 40}, {"MODALITY", 8, 10}, {"NUMBER", 6, 8}, {"DESCRIPTION", 11, 40}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}, {"TOPICS", 6, 40}}
}

// searchRows are the rows of a search's answer, each of the level it is. A
// value the server withheld from a masked key is shown as withheld.
func searchRows(r *v1.SearchResponse) []row {
	var rows []row
	for _, s := range r.GetPatients() {
		rows = append(rows, row{cells: []string{s.GetLabel(), heldCount(s.GetStudyCount(), s.GetCountsWithheld()), heldCount(s.GetInstanceCount(), s.GetCountsWithheld()), heldSize(s.GetSizeBytes(), s.GetCountsWithheld()), topicsText(s.GetTopics())}, ref: s})
	}
	for _, s := range r.GetStudies() {
		rows = append(rows, row{cells: []string{s.GetPatientLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()),
			heldCount(s.GetSeriesCount(), s.GetCountsWithheld()), heldCount(s.GetInstanceCount(), s.GetCountsWithheld()), heldSize(s.GetSizeBytes(), s.GetCountsWithheld()), topicsText(s.GetTopics())}, ref: s})
	}
	for _, s := range r.GetSeries() {
		rows = append(rows, row{cells: []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()),
			seriesText(s), output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), heldCount(s.GetInstanceCount(), s.GetCountsWithheld()), heldSize(s.GetSizeBytes(), s.GetCountsWithheld()), topicsText(s.GetTopics())}, ref: s})
	}
	for _, s := range r.GetInstances() {
		number := "-"
		if s.InstanceNumber != nil {
			number = itoa(s.GetInstanceNumber())
		}
		rows = append(rows, row{cells: []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetSeriesLabel(), number, s.GetSopInstanceUid(),
			output.Human(s.GetSizeBytes()), s.GetSopClassUid()}, ref: s})
	}
	return rows
}

// searchPage asks for one page of a search. The answer is a searchPageMsg for
// the screen that asked, which is the form on the first page and the results
// after it.
func searchPage(c *ctx, owner, gen int, token, tenant string, p searchParams) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.SearchResponse, error) {
			return cl.Search.Search(ctx, searchRequest(tenant, token, p))
		})
		return answer(res, err, func(r *v1.SearchResponse) tea.Msg {
			return searchPageMsg{page: pageMsg{gen: gen, rows: searchRows(r), next: r.GetNextPageToken()}, total: r.TotalCount,
				lower: r.GetTotalIsLowerBound(), facet: r.GetFacet(), first: token == "", params: p}
		})
	})
}

// instanceRowsField is the name the attributes list gives the instance rows,
// which the backfill takes as the name of what it builds.
const instanceRowsField = "instance"

// searchAttributesPage asks for the attributes the tenant's search tables hold.
func searchAttributesPage(c *ctx, owner, gen int, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
			return cl.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: tenant})
		})
		return answer(res, err, func(r *v1.ListSearchAttributesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetAttributes()))
			for _, a := range r.GetAttributes() {
				ready := "yes"
				if !a.GetReady() {
					ready = "no: filling"
				}
				g := guideForAttr(a)
				if a.GetExtra() {
					// An attribute the tenant added: its state is the job's
					// (building, removing), and it is marked as added.
					if a.GetState() != "" && a.GetState() != "ready" {
						ready = "no: " + a.GetState()
					}
					g.meaning = "(added) " + g.meaning
				}
				skipped := "-"
				if a.GetSeriesSkipped() > 0 {
					skipped = itoa(a.GetSeriesSkipped())
				}
				rows = append(rows, row{cells: []string{a.GetField(), g.meaning, g.example, ready, skipped}, ref: a})
			}
			for _, f := range catalogFields {
				g := guideOf(f)
				rows = append(rows, row{cells: []string{f, g.meaning, g.example, "yes", "-"}, ref: &v1.SearchAttribute{Field: f, Ready: true}})
			}
			if ia := r.GetInstanceAttributes(); len(ia) > 0 {
				// The instance rows are one state for all their attributes: a
				// search at the instance level waits until they are built.
				ready, skipped := "yes", "-"
				if !ia[0].GetReady() {
					ready = "no: filling"
				}
				if n := ia[0].GetSeriesSkipped(); n > 0 {
					skipped = itoa(n)
				}
				rows = append(rows, row{cells: []string{instanceRowsField, "one row for each file, searched at the instance level (choose it on the search screen); " + itoa(int64(len(ia))) + " attributes", "InstanceNumber > 100", ready, skipped},
					ref: &v1.SearchAttribute{Field: instanceRowsField, Ready: ia[0].GetReady()}})
				// Each attribute of an instance's own row is a row of its own, so
				// a condition on it is picked and never typed.
				for _, a := range ia {
					ready, skipped := "yes", "-"
					if !a.GetReady() {
						ready = "no: filling"
					}
					if n := a.GetSeriesSkipped(); n > 0 {
						skipped = itoa(n)
					}
					g := guideAt(a, v1.SearchLevel_SEARCH_LEVEL_INSTANCE)
					rows = append(rows, row{cells: []string{a.GetField(), "(instance) " + g.meaning, g.example, ready, skipped},
						ref: attrRef{a: a, level: v1.SearchLevel_SEARCH_LEVEL_INSTANCE}})
				}
			}
			remark := ""
			if n := r.GetSeriesOwing(); r.GetCountsWithheld() {
				// Saying nothing would read as none.
				remark = "How many series a search may miss for now is withheld from this key"
			} else if n > 0 {
				remark = "A search may miss " + itoa(n) + " series for now: a storage did not answer, and the server reads them again by itself"
			}
			return pageMsg{gen: gen, rows: rows, remark: remark}
		})
	})
}

// facetValuesMsg is the answer of a read of the values an attribute holds in
// the archive, with what is known of the attribute it was read for. A read that
// failed carries no values: the form then takes the value typed, as it did
// before the values were offered.
type facetValuesMsg struct {
	field  string
	guide  attrGuide
	values []pickItem
}

// facetValuesCall reads the values an attribute holds in the tenant's
// archive, each with how many series hold it, from the same search call the
// facet of a search uses. The attribute's own level is searched, and the
// request names no condition.
func facetValuesCall(c *ctx, owner int, tenant, field string, g attrGuide) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		p := searchParams{level: g.level, facet: field}
		res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.SearchResponse, error) {
			return cl.Search.Search(ctx, searchRequest(tenant, "", p))
		})
		msg := facetValuesMsg{field: field, guide: g}
		if err != nil {
			return msg
		}
		for _, v := range res.GetFacet() {
			if v.GetValue() == "" {
				continue
			}
			msg.values = append(msg.values, pickItem{word: v.GetValue(), desc: plural(int(v.GetCount()), "row")})
		}
		return msg
	})
}
