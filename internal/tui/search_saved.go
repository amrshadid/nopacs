// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// savedNameRule is what a saved search's name may be: 1 to 64 of a-z, 0-9,
// ".", "_" and "-". A name says what is searched for and never a value, so a
// patient's name cannot be one.
var savedNameRule = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)

// maxSavedDescription is the longest description the server keeps, in bytes.
const maxSavedDescription = 256

// saveCommand is the command that keeps the same search, with the condition
// quoted for a shell so the line pastes and runs as it stands.
func saveCommand(tenant, name, description string, p searchParams, shared, replace bool) string {
	cmd := "nopacs search save " + clean(tenant) + " " + clean(orWords(name, "NAME"))
	if p.query != "" {
		cmd += " " + shellWord(p.query)
	}
	if p.level != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED && p.level != v1.SearchLevel_SEARCH_LEVEL_SERIES {
		cmd += " --level " + levelName(p.level)
	}
	if len(p.order) > 0 {
		cmd += " --order " + shellWord(orderWords(p.order))
	}
	if description != "" {
		cmd += " --description " + shellWord(description)
	}
	if shared {
		cmd += " --shared"
	}
	if replace {
		cmd += " --replace"
	}
	return cmd
}

// newSaveSearchForm asks for the name, the description and who sees the search
// being built, and keeps it. Sharing is offered only to a writer: the server
// refuses it to a reader, so the form does not offer what would be refused.
func newSaveSearchForm(c *ctx, tenant string, p searchParams) screen {
	shared := formField{label: "Shared", choices: []string{"no"}, hint: "only a writer on the tenant may share a search"}
	if c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) {
		shared = formField{label: "Shared", choices: []string{"no", "yes"}, hint: "no: only your key runs it; yes: every key with a grant on the tenant sees and runs it"}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Keep this search of " + clean(tenant),
		intro: []string{
			"Keeps this search by name: its level (" + levelName(p.level) + "), its condition and its order. Run it later by name, from the saved searches or with the command shown below.",
			"A run is always under the key that runs it, with that key's grants, never its author's. A name is 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\"; it says what is searched for and is not secret, so never put a patient's name in it.",
		},
		fields: []formField{
			filled("Name", "a-z, 0-9, . _ - : unique in the tenant", ""),
			filled("Description", "what the search is for, in your words (optional)", ""),
			shared,
			{label: "If the name is taken", choices: []string{"stop", "replace it"}, hint: "replace it: change the saved search of that name, as it is now"},
		},
		verb:    "keep",
		refusal: true,
		topic:   topicSavedSearches,
		pop:     1,
	}
	f.cmdOf = func(f formScreen) string {
		return saveCommand(tenant, f.valueOf("Name"), f.valueOf("Description"), p, f.valueOf("Shared") == "yes", f.valueOf("If the name is taken") == "replace it")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name, description := f.valueOf("Name"), f.valueOf("Description")
		switch {
		case !savedNameRule.MatchString(name):
			return nil, fault.New(fault.Invalid, "Name: is 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\"")
		case len(description) > maxSavedDescription:
			return nil, fault.New(fault.Invalid, "Description: is at most 256 bytes")
		case strings.ContainsFunc(description, unicode.IsControl):
			return nil, fault.New(fault.Invalid, "Description: holds no control character")
		case len(p.query) > maxSearchQuery:
			return nil, fault.New(fault.Invalid, "a condition is at most 4096 bytes")
		}
		return saveSearchCall(c, f.id, &v1.SaveSearchRequest{Tenant: tenant, Name: name, Level: p.level, Query: p.query, Order: p.order,
			Description: description, Shared: f.valueOf("Shared") == "yes", Replace: f.valueOf("If the name is taken") == "replace it"}), nil
	}
	return f
}

// savedPane is the card under the list of saved searches: what the selected one
// holds, with its condition or the word withheld, and what to do with it.
func savedPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	s, _ := sel.ref.(*v1.SavedSearch)
	order := orderWords(s.GetOrder())
	if order == "" {
		order = "as archived"
	}
	visible := "private: your key, and the keys it was renewed into"
	if s.GetShared() {
		visible = "shared: every key with a grant on the tenant"
	}
	next := "enter runs it under your own key"
	if s.GetQueryWithheld() {
		next = "its condition and description are withheld from your key, which may not see original values; enter still runs it under your mask"
	}
	return paneCard(c, l.paneRoom(c), s.GetName(), []pair{
		{"Condition", savedCondition(s)}, {"Order", order}, {"Description", savedDescriptionText(s)},
		{"Visible to", visible}, {"Changed", orWords(whenText(c, s.GetUpdated()), "-")}, {"Next", next},
	})
}

// newSavedList lists the saved searches the key may see: enter runs one, d
// removes one. The condition column says "withheld" where the server did not
// answer it.
func newSavedList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicSavedSearches, "Saved searches of "+clean(tenant),
		[]column{{"NAME", 8, 28}, {"LEVEL", 5, 8}, {"OWNER", 5, 18}, {"SHARED", 6, 6}, {"CONDITION", 10, 60}},
		"no saved search yet: build a search and keep it with the save key of the search screen")
	l.crumbText = "saved searches"
	l.openWhat = "run it"
	l.cmd = "nopacs search saved " + clean(tenant)
	l.paneRows, l.pane = 8, savedPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return savedSearchesPage(c, l.id, l.gen, token, tenant)
	}
	l.open = func(c *ctx, l listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.SavedSearch)
		return searchPage(c, l.id, 0, "", tenant, searchParams{saved: s.GetName(), level: s.GetLevel(), count: true})
	}
	l.actions = []action{{key: "d", help: "remove the saved search", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.SavedSearch)
		return push(newUnsaveForm(c, tenant, s, 1), nil)
	}}}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(searchPageMsg)
		if !ok || !m.first {
			return l, nil, false
		}
		// The saved search's first page is in: its rows are the results of a
		// search whose condition this screen never shows again.
		rl := newSearchResults(c, tenant, m.params)
		rl.gen++
		rl.loading = true
		m.page.gen = rl.gen
		next, _ := rl.update(c, m)
		return l, push(next, nil), true
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newUnsaveForm asks for the saved search's name once more, then removes it:
// only the version the list showed, so one replaced since is not removed
// unseen.
func newUnsaveForm(c *ctx, tenant string, s *v1.SavedSearch, pop int) screen {
	name := s.GetName()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove saved search " + clean(name),
		intro: []string{
			"This removes the saved search. Nothing archived changes. A page token of a run of it no longer opens.",
			"Your own private search may be removed by any key with a grant; a shared one needs the writer role, and an admin of the tenant may remove any. The server decides.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		topic:    topicSavedSearches,
	}
	f.cmd = "nopacs search unsave " + clean(tenant) + " " + clean(name)
	etag := s.GetEtag()
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return deleteSavedCall(c, f.id, tenant, name, etag), nil
	}
	return f
}
