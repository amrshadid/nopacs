// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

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
}

// searchLevelWords are the levels the form offers, as the command takes them.
var searchLevelWords = []string{"series", "study", "patient"}

// searchLevelOf is the level a word stands for.
func searchLevelOf(word string) v1.SearchLevel {
	switch word {
	case "study":
		return v1.SearchLevel_SEARCH_LEVEL_STUDY
	case "patient":
		return v1.SearchLevel_SEARCH_LEVEL_PATIENT
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES
}

// searchColumns are the columns of a search's rows, by level.
func searchColumns(level v1.SearchLevel) []column {
	switch level {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return []column{{"PATIENT", 12, 40}, {"STUDY", 12, 40}, {"DATE", 8, 10}, {"SERIES", 5, 6}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}}
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return []column{{"PATIENT", 7, 40}, {"STUDIES", 8, 8}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}}
	}
	return []column{{"PATIENT", 12, 40}, {"STUDY", 12, 40}, {"SERIES", 10, 40}, {"MODALITY", 8, 10}, {"NUMBER", 6, 8}, {"DESCRIPTION", 11, 40}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}}
}

// searchRows are the rows of a search's answer, each of the level it is. A
// value the server withheld from a masked key is shown as withheld.
func searchRows(r *v1.SearchResponse) []row {
	var rows []row
	for _, s := range r.GetPatients() {
		rows = append(rows, row{cells: []string{s.GetLabel(), itoa(s.GetStudyCount()), itoa(s.GetInstanceCount()), output.Human(s.GetSizeBytes())}, ref: s})
	}
	for _, s := range r.GetStudies() {
		rows = append(rows, row{cells: []string{s.GetPatientLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()),
			itoa(s.GetSeriesCount()), itoa(s.GetInstanceCount()), output.Human(s.GetSizeBytes())}, ref: s})
	}
	for _, s := range r.GetSeries() {
		rows = append(rows, row{cells: []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()),
			seriesText(s), output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), itoa(s.GetInstanceCount()), output.Human(s.GetSizeBytes())}, ref: s})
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
			return cl.Search.Search(ctx, &v1.SearchRequest{Tenant: tenant, Level: p.level, Query: p.query, PageSize: pageSize, PageToken: token,
				Count: p.count, Facet: p.facet})
		})
		return answer(res, err, func(r *v1.SearchResponse) tea.Msg {
			return searchPageMsg{page: pageMsg{gen: gen, rows: searchRows(r), next: r.GetNextPageToken()}, total: r.TotalCount,
				lower: r.GetTotalIsLowerBound(), facet: r.GetFacet(), first: token == ""}
		})
	})
}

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
				skipped := "-"
				if a.GetSeriesSkipped() > 0 {
					skipped = itoa(a.GetSeriesSkipped())
				}
				g := guideOf(a.GetField())
				rows = append(rows, row{cells: []string{a.GetField(), g.meaning, g.example, ready, skipped}, ref: a})
			}
			for _, f := range catalogFields {
				g := guideOf(f)
				rows = append(rows, row{cells: []string{f, g.meaning, g.example, "yes", "-"}, ref: &v1.SearchAttribute{Field: f, Ready: true}})
			}
			return pageMsg{gen: gen, rows: rows}
		})
	})
}
