// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"sync"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
)

// This file is the program's side of the extra search attributes: a public
// DICOM attribute a tenant's admin makes searchable, filled by a job. It adds
// the picker over what can be added, the preview of what the add will do, and
// the removal, and the rows of the attributes list that carry an attribute's
// own level.

// attrRef is the reference of a row of the attributes list whose attribute
// belongs to a level other than the series: the attributes of an instance's
// own row. A row of the series level holds the *v1.SearchAttribute itself.
type attrRef struct {
	a     *v1.SearchAttribute
	level v1.SearchLevel
}

// attrOf is the attribute a row of the attributes list holds, and the level
// it is at when that is not the series'.
func attrOf(ref any) (*v1.SearchAttribute, v1.SearchLevel) {
	switch r := ref.(type) {
	case attrRef:
		return r.a, r.level
	case *v1.SearchAttribute:
		return r, v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED
	}
	return nil, v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED
}

// guideAt is what is known of an attribute listed for a level: what
// guideForAttr gives, with the level the condition on it is at, and for an
// instance's own attribute the server's words, which say what the instance's
// row holds (the series' attribute of the same name holds something else).
func guideAt(a *v1.SearchAttribute, level v1.SearchLevel) attrGuide {
	g := guideForAttr(a)
	if level == v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
		g.level = level
		if d := a.GetDescription(); d != "" {
			g.meaning = d
		}
	}
	return g
}

// addableItems are the elements of the data dictionary an extra attribute may
// be, as a picker offers them: the same words as the dictionary picker, but
// only those search.CheckExtra accepts (no sequence, no binary data, no
// private or retired element, none the search holds already), each led by
// the kind it is searched as, which a narrow screen would cut off at the end. It is built once and filtered in memory as text is
// typed.
var addableItems = sync.OnceValue(func() []pickItem {
	var out []pickItem
	for _, it := range dictionaryItems() {
		x, err := search.CheckExtra(it.word)
		if err != nil {
			continue
		}
		out = append(out, pickItem{word: it.word, desc: x.Kind + ": " + it.desc})
	}
	return out
})

// addableFor is addableItems without the attributes the tenant holds
// already, which the server would refuse as a conflict.
func addableFor(held []string) []pickItem {
	var out []pickItem
	for _, it := range addableItems() {
		if !slices.Contains(held, it.word) {
			out = append(out, it)
		}
	}
	return out
}

// addAttributeAction is the key of the search attributes list that adds an
// attribute to the tenant's search. It is the admin's, and the server refuses
// it to a masked key: an added attribute makes a header value searchable.
func addAttributeAction(tenant string) action {
	return action{key: "p", help: "add an attribute", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, s screen, _ any) tea.Cmd {
		cur, _ := s.(listScreen)
		var held []string
		for _, r := range cur.rows {
			if a, _ := attrOf(r.ref); a.GetExtra() {
				held = append(held, a.GetField())
			}
		}
		return push(newAddAttributeForm(c, tenant, held), nil)
	}}
}

// removeAttributeAction is the key that removes an attribute the tenant
// added; a built-in attribute stays.
func removeAttributeAction(tenant string) action {
	return action{key: "k", help: "remove an added attribute", needsRow: true, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		a, _ := attrOf(ref)
		switch {
		case !a.GetExtra():
			return say(a.GetField() + " is built in: only an attribute added to this tenant can be removed")
		case a.GetState() == "removing":
			return say(a.GetField() + " is being removed already")
		}
		return push(newRemoveAttributeForm(c, tenant, a.GetField()), nil)
	}}
}

// extraPreviewMsg is the answer of the count a preview waits for: how many
// series the job would read, when the count could be made.
type extraPreviewMsg struct {
	keyword, kind string
	series        *int64
	lower         bool
}

// extraAddedMsg is the answer of an add: the job that fills the attribute,
// none when the tenant held no series.
type extraAddedMsg struct{ job string }

// extraRemovedMsg is the answer of a removal: the job that deletes it.
type extraRemovedMsg struct{ job string }

// newAddAttributeForm asks for the attribute to be picked from the data
// dictionary, among those that can be added; on enter it counts the series
// the fill would read and shows what the add does before anything is sent.
func newAddAttributeForm(c *ctx, tenant string, held []string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a search attribute to " + clean(tenant),
		intro: []string{
			"An extra attribute is a public DICOM attribute outside the built-in list that a search can then name. Type to narrow the list by keyword, name or tag; only attributes that can be added are offered.",
			"It is read from each series' file with the lowest SOP Instance UID, and a job fills it for the series archived already: until it ends a search naming it is refused. A tenant holds at most 32.",
		},
		fields:  []formField{pickerField("Attribute", "enter opens the list: type a keyword, a name or a tag such as 0018,0010", "attribute", addableFor(held), "")},
		verb:    "preview",
		refusal: true,
		cmdOf: func(f formScreen) string {
			kw := f.valueOf("Attribute")
			if kw == "" {
				kw = "ATTRIBUTE"
			}
			return "nopacs search attribute add " + clean(tenant) + " " + clean(kw)
		},
		topic: topicSearchAttrs,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		kw := f.valueOf("Attribute")
		if kw == "" {
			return nil, fault.New(fault.Invalid, "pick the attribute to add: enter opens the list")
		}
		x, err := search.CheckExtra(kw)
		if err != nil {
			return nil, fault.New(fault.Invalid, err.Error())
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			// The count is the preview's; a count that fails leaves the
			// preview without it, and the add itself may still be made.
			msg := extraPreviewMsg{keyword: x.Keyword, kind: x.Kind}
			res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.SearchResponse, error) {
				return cl.Search.Search(ctx, &v1.SearchRequest{Tenant: tenant, Level: v1.SearchLevel_SEARCH_LEVEL_SERIES, PageSize: 1, Count: true})
			})
			if err == nil {
				msg.series, msg.lower = res.TotalCount, res.GetTotalIsLowerBound()
			}
			return msg
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(extraPreviewMsg)
		if !ok {
			return f, nil, false
		}
		return f, pushAddAttributeSummary(c, tenant, m), true
	}
	return f
}

// pushAddAttributeSummary shows what the add does, in words, before it is
// made: the kind the attribute is searched as, how many series the job reads,
// what is refused meanwhile, and how it is undone. Nothing is sent until the
// attribute is added from it.
func pushAddAttributeSummary(c *ctx, tenant string, m extraPreviewMsg) tea.Cmd {
	s := summaryScreen{base: base{c.newID()}, heading: "Add " + clean(m.keyword) + ": summary", topic: topicSearchAttrs}
	s.cmd = func() string { return "nopacs search attribute add " + clean(tenant) + " " + clean(m.keyword) }
	s.lines = func(*ctx) []string {
		fill := "How many series it will read could not be counted."
		switch {
		case m.series == nil:
		case *m.series == 0 && !m.lower:
			fill = "The tenant holds no series: the attribute is ready at once and no job is made."
		default:
			n := num(*m.series)
			if m.lower {
				n = "at least " + n
			}
			fill = "A job will read the metadata file of " + n + " series, one each; until it ends a search naming the attribute is refused."
		}
		return []string{"Nothing is changed yet.", "",
			clean(m.keyword) + " is searched as " + clean(m.kind) + ", read from the file with the lowest SOP Instance UID of each series.",
			fill,
			"It is matched exactly and without regard to case; contains is not offered on it. Admin only.",
			"Undone by: nopacs search attribute remove " + clean(tenant) + " " + clean(m.keyword)}
	}
	s.items = func() []stepChoice {
		return []stepChoice{{"Add it", "add it now"}, {"Change the attribute", "back to the form, to pick another"}, {"Cancel", "leave, changing nothing"}}
	}
	cl := c.client
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		switch label {
		case "Change the attribute":
			return s, back(false, "")
		case "Cancel":
			return s, func() tea.Msg { return backMsg{n: 2} }
		}
		s.busy, s.msg = true, ""
		return s, c.call(s.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "search attribute add", func(ctx context.Context) (*v1.AddSearchAttributeResponse, error) {
				return cl.Search.AddSearchAttribute(ctx, &v1.AddSearchAttributeRequest{Tenant: tenant, Attribute: m.keyword})
			})
			return answer(res, err, func(r *v1.AddSearchAttributeResponse) tea.Msg { return extraAddedMsg{job: r.GetJob().GetId()} })
		})
	}
	s.answer = func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		added, ok := msg.(extraAddedMsg)
		if !ok {
			return s, nil, false
		}
		if added.job == "" {
			return s, backThen(2, clean(m.keyword)+" added: it is ready to search, the tenant held no series to fill", nil), true
		}
		js, cmd := newJobDetail(c, tenant, added.job)
		return s, backThen(2, "job "+added.job+" fills "+clean(m.keyword)+" for the series archived before it", push(js, cmd)), true
	}
	return push(s, nil)
}

// newRemoveAttributeForm asks for the attribute's name to be typed, then
// removes it: a search naming it is refused at once and a job deletes its
// values, then opens the job live.
func newRemoveAttributeForm(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove " + clean(name),
		intro: []string{
			"A search that names " + clean(name) + " is refused at once. A job then deletes its values in pages and, when it ends, the attribute: its place is free for another.",
			"It can be added again afterwards, and a new job fills it again. Only one search backfill runs at a time for the tenant.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		refusal:  true,
		cmd:      "nopacs search attribute remove " + clean(tenant) + " " + clean(name),
		topic:    topicSearchAttrs,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "search attribute remove", func(ctx context.Context) (*v1.RemoveSearchAttributeResponse, error) {
				return cl.Search.RemoveSearchAttribute(ctx, &v1.RemoveSearchAttributeRequest{Tenant: tenant, Attribute: name})
			})
			return answer(res, err, func(r *v1.RemoveSearchAttributeResponse) tea.Msg { return extraRemovedMsg{job: r.GetJob().GetId()} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(extraRemovedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say("job "+m.job+" removes "+clean(name))), true
	}
	return f
}
