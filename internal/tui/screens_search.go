package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxSearchQuery is the longest condition the server takes, in bytes.
const maxSearchQuery = 4096

// searchState is what the results of a search remember: what was asked, and the
// values of the facet the first page carried.
type searchState struct {
	params searchParams
	total  *int64
	lower  bool
	facet  []*v1.FacetValue
}

// newSearchAttributes makes the entry of the search: the attributes the
// tenant's search tables hold and whether each is filled for every scan (a
// search that names one before it is filled is refused). s opens the search
// form; enter on an attribute opens it with that attribute asked for as the
// facet, which lists its values and how many rows have each.
func newSearchAttributes(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, "Search attributes of "+clean(tenant), []column{{"ATTRIBUTE", 9, 40}, {"READY", 5, 12}, {"SCANS WITHOUT A VALUE", 8, 22}},
		"the tenant's search tables hold no attribute")
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return searchAttributesPage(c, l.id, l.gen, tenant) }
	l.note = func(row) string {
		return "enter: search with this attribute as the facet; s: search; a condition names a keyword, a tag or a catalog field"
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		a, _ := r.ref.(*v1.SearchAttribute)
		return push(newSearchForm(c, tenant, searchParams{}, a.GetField()), nil)
	}
	l.actions = []action{{key: "s", help: "search", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newSearchForm(c, tenant, searchParams{}, ""), nil)
	}}}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSearchForm asks for what to search: the level whose rows are listed, the
// condition, whether to count the rows that match and a facet. It sends the
// first page and shows the results only when the server has answered, so a
// condition the server refuses (an attribute no index serves, a patient's name)
// is shown on the form beside what was typed. A search only reads.
func newSearchForm(c *ctx, tenant string, cur searchParams, facet string) screen {
	sel := 0
	for i, w := range searchLevelWords {
		if searchLevelOf(w) == cur.level || cur.level == v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED && i == 0 {
			sel = i
		}
	}
	count := 0
	if cur.count {
		count = 1
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Search " + clean(tenant),
		intro: []string{
			"A condition on the header values of archived files, as a receiver's rules are written, such as Modality in (\"MR\", \"CT\") and SeriesDescription contains \"t1\".",
			"Empty lists every row of the level. A condition no index serves is refused, naming the attribute to index.",
		},
		fields: []formField{
			{label: "Level", choices: searchLevelWords, sel: sel},
			filled("Condition", "empty: every row", cur.query),
			{label: "Count", choices: []string{"no", "yes"}, sel: count, hint: "yes: how many rows match, counted up to the tenant's limit"},
			filled("Facet", "an attribute: its values and how many rows have each", facet),
		},
		verb:    "search",
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(f.value(1)) > maxSearchQuery {
			return nil, fault.New(fault.Invalid, "a condition is at most 4096 bytes")
		}
		p := searchParams{level: searchLevelOf(f.value(0)), query: f.value(1), count: f.value(2) == "yes", facet: f.value(3)}
		return searchPage(c, f.id, 0, "", tenant, p), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(searchPageMsg)
		if !ok || !m.first {
			return nil, nil, false
		}
		p := searchParams{level: searchLevelOf(f.value(0)), query: f.value(1), count: f.value(2) == "yes", facet: f.value(3)}
		l := newSearchResults(c, tenant, p)
		// The first page is already in: it is shown as the list's own.
		l.gen++
		l.loading = true
		m.page.gen = l.gen
		next, _ := l.update(c, m)
		return next, nil, true
	}
	return f
}

// searchHeading words the heading of a search's results, with the level and
// never the condition, which may hold what a person looked for by name.
func searchHeading(tenant string, p searchParams) string {
	level := "scans"
	switch p.level {
	case v1.SearchLevel_SEARCH_LEVEL_SESSION:
		level = "sessions"
	case v1.SearchLevel_SEARCH_LEVEL_SUBJECT:
		level = "subjects"
	}
	return "Search of " + clean(tenant) + ": " + level
}

// searchSummary words the line under a search's table: how many rows match,
// said as a lower bound when the count stopped at the tenant's limit, and the
// values of the facet, the most frequent first.
func searchSummary(st searchState) string {
	var parts []string
	if st.total != nil {
		n := itoa(*st.total) + " rows match"
		if st.lower {
			n = "at least " + n
		}
		parts = append(parts, n)
	}
	if st.params.facet != "" {
		var vals []string
		for _, v := range st.facet {
			vals = append(vals, v.GetValue()+" "+itoa(v.GetCount()))
		}
		parts = append(parts, clean(st.params.facet)+": "+strings.Join(vals, ", "))
	}
	if len(parts) == 0 {
		return "f: change the search"
	}
	return strings.Join(parts, "; ")
}

// newSearchResults makes the list of a search's rows. A subject opens on its
// sessions and a session on its scans. f changes the search, and v lists the
// facet's values whole. It is not started: its first page comes from the form
// that asked for it.
func newSearchResults(c *ctx, tenant string, p searchParams) listScreen {
	l := newList(c, searchHeading(tenant, p), searchColumns(p.level), "no row matches")
	l.params = searchState{params: p}
	l.note = func(row) string { return searchSummary(searchState{params: p}) }
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return searchPage(c, l.id, l.gen, token, tenant, l.params.(searchState).params)
	}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(searchPageMsg)
		if !ok {
			return l, nil, false
		}
		// Only the page that carried them has the count and the facet: the
		// pages after it leave them as they were.
		st := l.params.(searchState)
		if m.total != nil {
			st.total, st.lower = m.total, m.lower
		}
		if len(m.facet) > 0 {
			st.facet = m.facet
		}
		l.params = st
		text := searchSummary(st)
		l.note = func(row) string { return text }
		next, cmd := l.page(c, m.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		switch s := r.ref.(type) {
		case *v1.Subject:
			ns, cmd := newSessionList(c, tenant, s.GetLabel())
			return push(ns, cmd)
		case *v1.Session:
			ns, cmd := newScanList(c, tenant, s.GetSubjectLabel(), s.GetLabel())
			return push(ns, cmd)
		}
		return nil
	}
	l.actions = []action{
		{key: "f", help: "change the search", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			st := cur.params.(searchState)
			return backThen(1, "", push(newSearchForm(c, tenant, st.params, st.params.facet), nil))
		}},
		{key: "v", help: "facet values", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			st := cur.params.(searchState)
			if st.params.facet == "" {
				return say("no facet was asked for: f changes the search")
			}
			return push(newFacetValues(c, st), nil)
		}},
	}
	return l
}

// newFacetValues shows the values of a search's facet whole, with how many rows
// have each.
func newFacetValues(c *ctx, st searchState) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Values of " + clean(st.params.facet), ref: st}
	d.pairs = func(c *ctx, ref any) []pair {
		st, _ := ref.(searchState)
		if len(st.facet) == 0 {
			return []pair{{"Values", "none: no row held the attribute"}}
		}
		ps := make([]pair, 0, len(st.facet))
		for _, v := range st.facet {
			ps = append(ps, pair{v.GetValue(), itoa(v.GetCount()) + " rows"})
		}
		return ps
	}
	return d
}
