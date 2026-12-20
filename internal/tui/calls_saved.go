// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the calls of the saved searches. A saved search's condition
// is what a person typed and may hold a patient's name, so it is kept in the
// rows of the list and drawn there, and never in a heading, a note or a log.

// savedCondition is the condition of a saved search as a person reads it: the
// text, a word for none, and "withheld" when the server did not answer it to a
// key that may not see original values.
func savedCondition(s *v1.SavedSearch) string {
	switch {
	case s.GetQueryWithheld():
		return output.WithheldText
	case s.GetQuery() == "":
		return "(every row)"
	}
	return s.GetQuery()
}

// savedDescriptionText is the description as a person reads it: the text, a dash
// for none, and "withheld" when the server did not answer it to a key that may
// not see original values.
func savedDescriptionText(s *v1.SavedSearch) string {
	if s.GetDescriptionWithheld() {
		return output.WithheldText
	}
	if s.GetDescription() == "" {
		return "-"
	}
	return s.GetDescription()
}

// savedOwner names who made a saved search: the holder of its key as the key
// named it then, else the key's id.
func savedOwner(s *v1.SavedSearch) string {
	if h := s.GetOwnerHolder(); h != "" {
		return h
	}
	return output.Dash(s.GetOwnerKeyId())
}

// savedSearchesPage asks for a page of the saved searches the key may see.
func savedSearchesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "search saved", func(ctx context.Context) (*v1.ListSavedSearchesResponse, error) {
			return cl.Search.ListSavedSearches(ctx, &v1.ListSavedSearchesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListSavedSearchesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetSavedSearches()))
			for _, s := range r.GetSavedSearches() {
				rows = append(rows, row{cells: []string{s.GetName(), levelName(s.GetLevel()), savedOwner(s), yesNoWord(s.GetShared()), savedCondition(s)}, ref: s})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// saveSearchCall keeps a search by name. A replace first reads the saved
// search of that name for its etag, so the change is of the version read and
// not of one made since.
func saveSearchCall(c *ctx, owner int, req *v1.SaveSearchRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if req.GetReplace() {
			cur, err := client.Call(ctx, cl, "search saved", func(ctx context.Context) (*v1.GetSavedSearchResponse, error) {
				return cl.Search.GetSavedSearch(ctx, &v1.GetSavedSearchRequest{Tenant: req.GetTenant(), Name: req.GetName()})
			})
			if err != nil {
				return failMsg{err}
			}
			req.Etag = cur.GetSavedSearch().GetEtag()
		}
		res, err := client.Call(ctx, cl, "search save", func(ctx context.Context) (*v1.SaveSearchResponse, error) {
			return cl.Search.SaveSearch(ctx, req)
		})
		return answer(res, err, func(r *v1.SaveSearchResponse) tea.Msg {
			s := r.GetSavedSearch()
			verb := "kept"
			if req.GetReplace() {
				verb = "replaced"
			}
			who := "private to your key"
			if s.GetShared() {
				who = "shared with every key that has a grant on " + clean(req.GetTenant())
			}
			return actionDoneMsg{note: "saved search " + clean(s.GetName()) + " " + verb + " (" + who + "); undo: nopacs search unsave " + clean(req.GetTenant()) + " " + clean(s.GetName())}
		})
	})
}

// deleteSavedCall removes a saved search, only the version the list showed.
func deleteSavedCall(c *ctx, owner int, tenant, name, etag string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "search unsave", func(ctx context.Context) (*v1.DeleteSavedSearchResponse, error) {
			return cl.Search.DeleteSavedSearch(ctx, &v1.DeleteSavedSearchRequest{Tenant: tenant, Name: name, Etag: etag})
		})
		return answer(res, err, func(*v1.DeleteSavedSearchResponse) tea.Msg {
			return actionDoneMsg{note: "saved search " + clean(name) + " removed; undo: nopacs search save " + clean(tenant) + " " + clean(name) + " with its condition again"}
		})
	})
}
