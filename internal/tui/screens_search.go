// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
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
			"Instance lists single files, each with its own number, SOP class and image type; it needs the instance rows built (tab, then backfill, on the attributes list), and a condition at that level may ask about the file's series, study and patient with has, such as has series (Modality == \"MR\").",
			orderIntro(cur.order),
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
		p := searchParams{level: searchLevelOf(f.value(0)), query: f.value(1), count: f.value(2) == "yes", facet: f.value(3), order: cur.order}
		return searchPage(c, f.id, 0, "", tenant, p), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(searchPageMsg)
		if !ok || !m.first {
			return nil, nil, false
		}
		p := searchParams{level: searchLevelOf(f.value(0)), query: f.value(1), count: f.value(2) == "yes", facet: f.value(3), order: cur.order}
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

// orderIntro says on the search form which order the search keeps: the form
// takes the order set on the search screen and sends it unchanged.
func orderIntro(order []*v1.SearchOrder) string {
	if len(order) == 0 {
		return "Rows come in the order they were archived; to sort them, press a on the results or the search screen and pick fields."
	}
	return "Sorted by " + clean(orderWords(order)) + "; the search screen's a and d keys change it."
}

// searchHeading words the heading of a search's results, with the level and
// never the condition, which may hold what a person looked for by name.
func searchHeading(tenant string, p searchParams) string {
	level := "series"
	switch p.level {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		level = "studies"
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		level = "patients"
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		level = "instances"
	}
	if p.saved != "" {
		return "Saved search " + clean(p.saved) + " of " + clean(tenant) + ": " + level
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
			val := v.GetValue()
			if val == "" {
				// The empty value is the rows without the field.
				val = "(no value)"
			}
			vals = append(vals, val+" "+itoa(v.GetCount()))
		}
		parts = append(parts, clean(st.params.facet)+": "+strings.Join(vals, ", "))
	}
	if len(st.params.order) > 0 {
		parts = append(parts, "sorted by "+clean(orderWords(st.params.order)))
	}
	if len(parts) == 0 {
		return "tab, then change the search"
	}
	return strings.Join(parts, "; ")
}

// newSearchResults makes the list of a search's rows. A patient opens on its
// studies and a study on its series. f changes the search, and v lists the
// facet's values whole. It is not started: its first page comes from the form
// that asked for it.
func newSearchResults(c *ctx, tenant string, p searchParams) listScreen {
	l := newList(c, topicSearch, searchHeading(tenant, p), searchColumns(p.level), "no row matches")
	l.crumbText = "results"
	l.purpose = placePurposes["tenant/search/results"]
	l.params = searchState{params: p}
	l.cmdOf = func(l listScreen) string { return paramsCommand(tenant, l.params.(searchState).params) }
	l.note = func(row) string { return searchSummary(searchState{params: p}) }
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return searchPage(c, l.id, l.gen, token, tenant, l.params.(searchState).params)
	}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		if fm, ok := msg.(facetFieldsMsg); ok {
			return l, push(newFacetForm(c, tenant, l.params.(searchState).params, fm.items), nil), true
		}
		if rm, ok := msg.(searchRefsMsg); ok {
			return l, push(newSearchDownloadForm(c, tenant, l.params.(searchState).params, rm.refs), nil), true
		}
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
		case *v1.Patient:
			ns, cmd := newStudyList(c, tenant, s.GetLabel())
			return push(ns, cmd)
		case *v1.Study:
			ns, cmd := newSeriesList(c, tenant, s.GetPatientLabel(), s.GetLabel())
			return push(ns, cmd)
		case *v1.Series:
			ns, cmd := newHeaderList(c, tenant, s)
			return push(ns, cmd)
		case *v1.SearchInstance:
			// The instance's own screen: every attribute of its header.
			ns, cmd := newInstanceHeader(c, tenant, instanceSeries(s), s.GetSopInstanceUid())
			return push(ns, cmd)
		}
		return nil
	}
	l.mark = markOf(tenant, searchRef)
	l.actions = []action{
		markAction(tenant, searchRef),
		downloadAction(tenant, searchRef, seriesWithheld),
		selectionAction(tenant),
		{key: "f", help: "change the search", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			st := cur.params.(searchState)
			if st.params.saved != "" {
				// A saved search is run as it was saved: change it by keeping
				// a search of the same name over it, from the builder.
				return say("a saved search runs as it was saved; build a search on the search screen and keep it with the same name to replace it")
			}
			return backThen(1, "", push(newSearchForm(c, tenant, st.params, st.params.facet), nil))
		}},
		{key: "n", help: "keep this search by name", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			st := cur.params.(searchState)
			if st.params.saved != "" {
				return say("this search is saved already, as " + clean(st.params.saved))
			}
			return push(newSaveSearchForm(c, tenant, st.params), nil)
		}},
		{key: "v", help: "values of a field", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			st := cur.params.(searchState)
			if st.params.facet == "" {
				// No facet was asked for: pick a field of the archive and see
				// the values the rows found hold of it.
				return facetFieldsCall(c, self.sid(), tenant)
			}
			return push(newFacetValues(c, st), nil)
		}},
	}
	l.actions = append(l.actions, action{key: "E", help: "export the rows to a file", do: func(c *ctx, self screen, _ any) tea.Cmd {
		cur, _ := self.(listScreen)
		if cur.params.(searchState).params.saved != "" {
			return say("the export takes a condition: run the search from the search screen to export it")
		}
		form, read := newSearchExportForm(c, tenant, cur.params.(searchState).params)
		return push(form, read)
	}})
	l.actions = append(l.actions, action{key: "A", help: "download every row found", do: func(c *ctx, self screen, _ any) tea.Cmd {
		cur, _ := self.(listScreen)
		return searchRefsCall(c, self.sid(), tenant, cur.params.(searchState).params)
	}})
	if a, ok := topicsBatchAction(c, tenant, p); ok {
		l.actions = append(l.actions, a)
	}
	// A send and a transfer name a patient, a study or a series: a file is
	// sent with its series, from the catalog.
	if p.level != v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
		l.actions = append(l.actions, sendActions(c, tenant, searchRef)...)
		if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
			l.actions = append(l.actions, transferAction(tenant, searchRef))
		}
	}
	return l
}

// instanceSeries is the series an instance row belongs to, as the screens
// that open an instance take it: its labels and ids.
func instanceSeries(s *v1.SearchInstance) *v1.Series {
	return &v1.Series{PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetStudyLabel(), Label: s.GetSeriesLabel(),
		SeriesInstanceUid: s.GetSeriesInstanceUid(), Id: s.GetSeriesId(), StudyId: s.GetStudyId(), PatientId: s.GetPatientId()}
}

// maxSearchDownload is the most rows the program takes from a search into
// one download: a longer set is refused, with the command that has no such
// bound, rather than held in memory or cut short without saying so.
const maxSearchDownload = 100000

// searchRefsMsg is every row a search found, each as its labels, ready to be
// downloaded.
type searchRefsMsg struct{ refs [][]string }

// searchRefsCall reads every page of the search as references, so the
// download that follows fetches exactly the rows found. A search of more
// than maxSearchDownload rows is refused.
func searchRefsCall(c *ctx, owner int, tenant string, p searchParams) tea.Cmd {
	cl := c.client
	p.count, p.facet = false, ""
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var refs [][]string
		for token := ""; ; {
			res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.SearchResponse, error) {
				return cl.Search.Search(ctx, searchRequest(tenant, token, p))
			})
			if err != nil {
				return failMsg{err}
			}
			for _, r := range searchRows(res) {
				if ref := searchRef(r.ref); len(ref) > 0 {
					refs = append(refs, ref)
				}
			}
			if len(refs) > maxSearchDownload {
				return failMsg{fault.New(fault.Invalid, "the search finds more than "+itoa(maxSearchDownload)+" rows: narrow it, or download with nopacs dataset download --search")}
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
		if len(refs) == 0 {
			return failMsg{fault.New(fault.NotFound, "the search finds nothing to download")}
		}
		return searchRefsMsg{refs: refs}
	})
}

// newSearchDownloadForm asks for the directory to download every row a search
// found into. The plan that follows counts the files and bytes, and nothing
// is fetched until it is chosen there; the files are the rows found, an
// instance row being the one file.
func newSearchDownloadForm(c *ctx, tenant string, p searchParams, refs [][]string) screen {
	setOf := func(*ctx, formScreen) downloadSet { return downloadSet{tenant: tenant, refs: refs} }
	level := p.level
	if level == v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		level = v1.SearchLevel_SEARCH_LEVEL_SERIES
	}
	found := itoa(int64(len(refs))) + " " + levelWord(level)
	if len(refs) == 1 {
		found = "1 " + levelName(level)
	}
	f := downloadForm(c, "Download the "+found+" found", []formField{directoryField()}, setOf)
	f.cmdOf = func(f formScreen) string {
		if p.saved != "" {
			// A saved search runs by its name; its rows pipe into the download.
			return "nopacs search " + clean(tenant) + " --saved " + clean(p.saved) + " --all --refs | nopacs dataset download " + clean(tenant) +
				" --refs-file - --out " + clean(orWords(f.value(0), "DIR"))
		}
		cmd := "nopacs dataset download " + clean(tenant) + " --search " + shellWord(p.query)
		if p.level != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED && p.level != v1.SearchLevel_SEARCH_LEVEL_SERIES {
			cmd += " --level " + levelName(p.level)
		}
		return cmd + " --out " + clean(orWords(f.value(0), "DIR"))
	}
	return f
}

// newFacetValues shows the values of a search's facet whole, with how many rows
// have each.
func newFacetValues(c *ctx, st searchState) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Values of " + clean(st.params.facet), ref: st}
	d.panels = func(c *ctx, ref any) []panelSpec {
		st, _ := ref.(searchState)
		return facetPanels(c, st)
	}
	return d
}

// facetPanels are the values of a search's facet whole, each a bar of how
// many rows hold it, with the count beside it.
func facetPanels(c *ctx, st searchState) []panelSpec {
	return []panelSpec{{title: "Values", lines: func(inner int) []string {
		if len(st.facet) == 0 {
			return dotted(c, toneNone, "none: no row held the attribute", inner)
		}
		items := make([]barItem, 0, len(st.facet))
		for _, v := range st.facet {
			items = append(items, barItem{orWords(clean(v.GetValue()), "(no value)"), v.GetCount()})
		}
		return barRows(items, barCells)
	}}}
}

// facetFieldsMsg is the answer of a read of the fields whose values may be
// listed, each with what it holds.
type facetFieldsMsg struct{ items []pickItem }

// facetFieldsCall reads the attributes of the tenant's search tables that are
// filled, and the catalog fields, as the choices of a facet's field.
func facetFieldsCall(c *ctx, owner int, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
			return cl.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: tenant})
		})
		return answer(res, err, func(r *v1.ListSearchAttributesResponse) tea.Msg {
			var items []pickItem
			for _, a := range r.GetAttributes() {
				if a.GetReady() {
					items = append(items, pickItem{word: a.GetField(), desc: guideForAttr(a).meaning})
				}
			}
			for _, f := range catalogFields {
				items = append(items, pickItem{word: f, desc: guideOf(f).meaning})
			}
			return facetFieldsMsg{items: items}
		})
	})
}

// newFacetForm asks which field to list the values of among the rows a search
// found: the field is a pick from the archive's own, and the search is sent
// again with it as the facet, its condition unchanged. A refusal stays on the
// form.
func newFacetForm(c *ctx, tenant string, p searchParams, items []pickItem) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Values of a field in the rows found",
		intro: []string{
			"Pick a field to see the values the rows of this search hold of it, and how many rows have each, the most frequent first.",
			"The condition of the search is kept; nothing is changed and nothing is marked.",
		},
		fields:  []formField{pickerField("Field", "enter opens the list of fields; type to narrow it", "field", items, "")},
		verb:    "show values",
		refusal: true,
		topic:   topicSearch,
	}
	paramsOf := func(f formScreen) searchParams {
		p.facet = f.value(0)
		return p
	}
	f.cmdOf = func(f formScreen) string {
		q := paramsOf(f)
		if q.facet == "" {
			q.facet = "FIELD"
		}
		return paramsCommand(tenant, q)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "pick the field to list the values of")
		}
		return searchPage(c, f.id, 0, "", tenant, paramsOf(f)), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(searchPageMsg)
		if !ok || !m.first {
			return nil, nil, false
		}
		return newFacetValues(c, searchState{params: paramsOf(f), facet: m.facet}), nil, true
	}
	return f
}
