// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// This file is the bar: "/" on any screen opens one line at the bottom where a
// person types where to go. Under it stand up to six candidates: places
// ("Storages of lab1"), things by name ("storage main of lab1") and actions
// ("add storage to lab1"), matched word by word as typed. Over a list the
// first candidate filters the list's rows as the text is typed. Typing makes
// no request: the names come from what the lists already read.

// barShown is how many candidates the bar shows over its line.
const barShown = 6

// filterMsg gives a list the bar's text to filter its rows by.
type filterMsg struct{ text string }

// filterer is a screen whose rows the bar narrows as it is typed: a list.
type filterer interface {
	filters() bool
}

// candidate kinds, in the order they are offered.
const (
	candFilter = iota
	candPlace
	candThing
	candAction
)

// candidate is one thing the bar offers: what it shows, the words typed text
// is matched against, and where it goes.
type candidate struct {
	label string
	words []string
	kind  int
	// here says it is in the tenant open now, which comes first.
	here bool
	ref  placeRef
	// own are the words of which one at least must be typed; empty: any will do.
	own []string
	// run does an action of the screen on top, in place of going to ref.
	run func() tea.Cmd
}

// actor is a screen whose own actions the bar offers by their words, so what
// stands in its action list is also found by typing it.
type actor interface {
	barActions(c *ctx) []candidate
}

// barState is the bar while it is open: the text typed, the candidates it
// matches and the one selected, and the filter the list on top had before,
// which esc puts back.
type barState struct {
	open      bool
	input     field
	cands     []candidate
	sel       int
	oldFilter string
}

// nameCache holds the names of things the program has read, by kind and
// tenant, so the bar offers them without asking the server. It holds names
// only: never a secret, never a value from a file.
type nameCache struct {
	by map[string][]string
}

// maxNames is how many names of a kind in a tenant the cache keeps.
const maxNames = 1000

// remember adds names of a kind in a tenant (empty for the installation's).
func (n *nameCache) remember(kind, tenant string, names []string) {
	if kind == "" || len(names) == 0 {
		return
	}
	if n.by == nil {
		n.by = map[string][]string{}
	}
	key := kind + "\x00" + tenant
	have := map[string]bool{}
	for _, s := range n.by[key] {
		have[s] = true
	}
	for _, s := range names {
		s = strings.TrimSpace(clean(s))
		if s == "" || have[s] || len(n.by[key]) >= maxNames {
			continue
		}
		have[s] = true
		n.by[key] = append(n.by[key], s)
	}
}

// of is the names of a kind in a tenant.
func (n *nameCache) of(kind, tenant string) []string {
	return n.by[kind+"\x00"+tenant]
}

// rememberRows keeps the names of a list's rows when the list stands for a
// place whose rows name things: each row's first cell.
func (c *ctx) rememberRows(sid int, rows []row) {
	ref, ok := c.placeOf(sid)
	if !ok {
		return
	}
	p, ok := placeByID(ref.id)
	if !ok || p.rows == "" {
		return
	}
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		if len(r.cells) > 0 {
			names = append(names, r.cells[0])
		}
	}
	c.names.remember(p.rows, ref.args.tenant, names)
}

// tenantHere is the tenant the screens on the stack are in: that of the
// highest screen opened as a place in one.
func (m model) tenantHere() string {
	for i := len(m.stack) - 1; i >= 0; i-- {
		if ref, ok := m.c.placeOf(m.stack[i].sid()); ok && ref.args.tenant != "" {
			return ref.args.tenant
		}
	}
	return ""
}

// candidates are what the bar offers for a text: with nothing typed the last
// places opened; otherwise every place, thing and action whose words the
// typed words begin, in order, the open tenant's first, then places, things,
// actions, shortest first. Over a list the filter comes first.
func (m model) candidates(text string) []candidate {
	c := m.c
	typed := strings.Fields(strings.ToLower(text))
	var out []candidate
	if len(typed) == 0 {
		for _, ref := range c.recent {
			if p, ok := placeByID(ref.id); ok && p.need.allows(c.acc, ref.args.tenant) {
				out = append(out, candidate{label: fill(p.Title, ref.args), kind: candPlace, ref: ref})
			}
		}
		return out
	}
	here := m.tenantHere()
	pool := m.pool(here)
	if a, ok := m.top().(actor); ok {
		pool = append(a.barActions(c), pool...)
	}
	for _, cand := range pool {
		if matchWords(typed, cand.words) && (len(cand.own) == 0 || slices.ContainsFunc(typed, func(w string) bool { return matchWords([]string{w}, cand.own) })) {
			out = append(out, cand)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.here != b.here {
			return a.here
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		return width(a.label) < width(b.label)
	})
	if _, ok := m.top().(filterer); ok {
		out = append([]candidate{{label: "filter: " + clean(text), kind: candFilter}}, out...)
	}
	if len(out) > barShown {
		out = out[:barShown]
	}
	return out
}

// pool is every candidate the bar could offer now: the places the caller may
// use, in every tenant it knows of, the things the lists have named, and the
// actions.
func (m model) pool(here string) []candidate {
	c := m.c
	tenants := c.names.of("tenant", "")
	if here != "" && !slices.Contains(tenants, here) {
		tenants = append([]string{here}, tenants...)
	}
	var out []candidate
	for _, p := range registry() {
		if !p.jump {
			continue
		}
		kind := candPlace
		if p.Undo != "" {
			kind = candAction
		}
		if !strings.HasPrefix(p.ID, "tenant/") {
			if !p.need.allows(c.acc, "") {
				continue
			}
			label := fill(p.Title, placeArgs{})
			if kind == candAction {
				label = p.Words
			}
			out = append(out, candidate{label: label, words: wordsOf(label, p.Words, p.also), kind: kind, ref: placeRef{id: p.ID}})
			continue
		}
		for _, t := range tenants {
			if !p.need.allows(c.acc, t) {
				continue
			}
			a := placeArgs{tenant: t}
			if p.thing != "" {
				for _, name := range c.names.of(p.thing, t) {
					a.name = name
					label := p.thing + " " + name + " of " + t
					out = append(out, candidate{label: label, words: wordsOf(label, p.Words, p.also), kind: candThing, here: t == here, ref: placeRef{id: p.ID, args: a}})
				}
				continue
			}
			label := fill(p.Title, a)
			if kind == candAction {
				label = p.Words + ": " + t
				if strings.HasPrefix(p.Words, "add ") {
					label = p.Words + " to " + t
				}
			}
			out = append(out, candidate{label: label, words: wordsOf(label, p.Words, p.also), kind: kind, here: t == here, ref: placeRef{id: p.ID, args: a}})
		}
	}
	return out
}

// wordsOf are the words a candidate is matched by: those of its label and of
// its place's words, in lower case.
func wordsOf(texts ...string) []string {
	var out []string
	for _, t := range texts {
		out = append(out, strings.Fields(strings.ToLower(t))...)
	}
	for _, same := range sameWords {
		if slices.ContainsFunc(out, func(w string) bool { return slices.Contains(same, w) }) {
			for _, w := range same {
				if !slices.Contains(out, w) {
					out = append(out, w)
				}
			}
		}
	}
	return out
}

// sameWords are words a person uses for one another: a place whose words hold
// one is found by each of the others, so "create tenant" finds "new tenant".
var sameWords = [][]string{
	{"add", "new", "make", "create"},
	{"change", "edit", "update"},
	{"delete", "remove"},
}

// matchWords says whether each typed word begins a word of the candidate,
// each word of the candidate taken once. The order is free: "lab1 sto" finds
// "Storages of lab1" as a person names it, tenant first.
func matchWords(typed, words []string) bool {
	used := make([]bool, len(words))
	for _, t := range typed {
		found := false
		for j, w := range words {
			if !used[j] && strings.HasPrefix(w, t) {
				used[j], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// complete is the text with its last word made as long as every candidate
// word it begins agrees: what tab does.
func complete(text string, cands []candidate) string {
	if text == "" || strings.HasSuffix(text, " ") {
		return text
	}
	i := strings.LastIndex(text, " ") + 1
	last := strings.ToLower(text[i:])
	common := ""
	for _, cand := range cands {
		if cand.kind == candFilter {
			continue
		}
		for _, w := range cand.words {
			if !strings.HasPrefix(w, last) {
				continue
			}
			if common == "" {
				common = w
				continue
			}
			for !strings.HasPrefix(w, common) {
				common = common[:len(common)-1]
			}
		}
	}
	if len(common) <= len(last) {
		return text
	}
	return text[:i] + common
}

// openBar opens the bar over the screen on top.
func (m model) openBar() (model, tea.Cmd) {
	m.bar = barState{open: true}
	if l, ok := m.top().(interface{ currentFilter() string }); ok {
		m.bar.oldFilter = l.currentFilter()
	}
	m.bar.cands = m.candidates("")
	return m, nil
}

// barKey applies a key while the bar is open: text narrows the candidates
// (and filters a list), up and down choose one, tab completes the word being
// typed, enter goes, esc closes the bar and puts the list's filter back.
func (m model) barKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.bar.open = false
		m, cmd := m.filterTop(m.bar.oldFilter)
		return m, cmd
	case "up":
		m.bar.sel = moveSel(m.bar.sel, -1, len(m.bar.cands))
		return m, nil
	case "down":
		m.bar.sel = moveSel(m.bar.sel, 1, len(m.bar.cands))
		return m, nil
	case "tab":
		m.bar.input = m.bar.input.set(complete(m.bar.input.value(), m.bar.cands))
		m.bar.cands, m.bar.sel = m.candidates(m.bar.input.value()), 0
		return m, nil
	case "enter":
		m.bar.open = false
		if m.bar.sel >= len(m.bar.cands) {
			m, cmd := m.filterTop(m.bar.oldFilter)
			return m, cmd
		}
		cand := m.bar.cands[m.bar.sel]
		if cand.kind == candFilter {
			return m, nil
		}
		m, cmd := m.filterTop(m.bar.oldFilter)
		if cand.run != nil {
			return m, tea.Batch(cmd, cand.run())
		}
		m, jump := m.jump(cand.ref)
		return m, tea.Batch(cmd, jump)
	}
	var changed bool
	m.bar.input, changed = m.bar.input.update(k)
	if !changed {
		return m, nil
	}
	m.bar.cands, m.bar.sel = m.candidates(m.bar.input.value()), 0
	m, cmd := m.filterTop(m.bar.input.value())
	return m, cmd
}

// filterTop gives the list on top a filter, when the screen on top is a list.
func (m model) filterTop(text string) (model, tea.Cmd) {
	if _, ok := m.top().(filterer); !ok {
		return m, nil
	}
	return m.deliver(m.top().sid(), filterMsg{text: text})
}

// jump goes to a place: the stack is rebuilt from the place's parents (Home ›
// Tenants › lab1 › Storages), so the path and esc follow the natural way
// back, and the calls of the screens it drops are stopped.
func (m model) jump(ref placeRef) (model, tea.Cmd) {
	p, ok := placeByID(ref.id)
	if !ok {
		return m, nil
	}
	c := m.c
	for _, s := range m.stack[1:] {
		c.cancelOwner(s.sid())
		delete(c.places, s.sid())
	}
	m.stack = m.stack[:1]
	c.visited(ref)
	var cmds []tea.Cmd
	for _, q := range chain(p) {
		if q.thing != "" && ref.args.name == "" && q.ID != p.ID {
			// A place under a thing, opened with none named (a query of a node):
			// its own form asks which.
			continue
		}
		if q.thing != "" {
			// One thing of a list: the list just opened finds its row and
			// opens it.
			if l, ok := m.top().(listScreen); ok {
				l.seek, l.seekOpen = ref.args.name, true
				m.stack[len(m.stack)-1] = l
				c.nextPlace = &placeRef{id: q.ID, args: ref.args}
			}
			break
		}
		s, cmd := q.open(c, ref.args)
		cmds = append(cmds, cmd)
		if s == nil {
			c.nextPlace = &placeRef{id: q.ID, args: ref.args}
			break
		}
		c.tag(s.sid(), placeRef{id: q.ID, args: ref.args})
		m.stack = append(m.stack, s)
	}
	return m.setTop(), tea.Batch(cmds...)
}

// barView is the lines the bar draws over the bottom of the screen: its
// candidates, the selected one marked, then the line being typed.
func (m model) barView() []string {
	c := m.c
	var lines []string
	for i, cand := range m.bar.cands {
		text := trunc(cand.label, max(c.w-2, 1))
		if i == m.bar.sel {
			lines = append(lines, c.st.reverse(selMarker+text))
		} else {
			lines = append(lines, "  "+text)
		}
	}
	if len(m.bar.cands) == 0 {
		lines = append(lines, c.st.faint(trunc("  nothing matches: type the start of a place or a name; to change or delete a thing, open it first", c.w)))
	}
	text, _ := m.bar.input.render(c.w - 2)
	return append(lines, "/ "+text)
}

// barKeys are the keys the bar shows on the hint line.
func barKeys() []keyHelp {
	return []keyHelp{{"type", "where to go"}, {"up/down", "choose"}, {"tab", "complete"}, {"enter", "go"}, {"esc", "close"}}
}
