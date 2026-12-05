// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is asking a node which studies, series or instances it holds: a
// form for the node, the level, the condition and the fields, and a table of
// what the node answers. What a node answers are its ORIGINAL values, as it
// holds them and not de-identified: the table says so at the top, keeps them
// in this screen's memory only (never on disk, in a log or in a file), and
// forgets them when the screen is left. From a table of studies, rows marked
// with x are pulled in with R.

// The labels of the query form's fields.
const (
	lblQNode      = "Node"
	lblQLevel     = "Level"
	lblQCondition = "Condition"
	lblQFields    = "More fields"
	lblQLimit     = "Limit"
)

var queryLevels = []string{"study", "series", "image"}

// maxConditionRunes is how long a condition typed into the query form may be:
// a long list of identifiers or a range of several keys is more than the 256
// characters an ordinary field takes.
const maxConditionRunes = 4096

// queryShowEvery is how often the table of a query that is still streaming
// takes the rows that arrived since it last did.
const queryShowEvery = 250 * time.Millisecond

// queryCommand is the command that asks the same.
func queryCommand(tenant, node string) string {
	return "nopacs node query " + clean(tenant) + " " + orWords(clean(node), "NODE") + " '<condition>' [--level study|series|image] [--fields K,...] [--limit N]"
}

// newQueryFlow reads the tenant's nodes, then opens the form that asks one of
// them; first is the node the person came from.
func newQueryFlow(c *ctx, tenant, first string) tea.Cmd {
	return withChoices(c, tenant, "Ask a node of "+clean(tenant), queryCommand(tenant, first), choiceWant{nodes: true},
		func(c *ctx, set choiceSet) screen { return newQueryForm(c, tenant, first, set) })
}

// queryLevelOf is the level a form's word names.
func queryLevelOf(word string) v1.QueryLevel {
	switch word {
	case "series":
		return v1.QueryLevel_QUERY_LEVEL_SERIES
	case "image":
		return v1.QueryLevel_QUERY_LEVEL_IMAGE
	}
	return v1.QueryLevel_QUERY_LEVEL_STUDY
}

// nodePickField is the picker of the tenant's nodes for a query or a
// retrieve, the node the person came from picked; with no node, a field that
// says so.
func nodePickField(label string, set choiceSet, first string) formField {
	items := set.picks[pickNode]
	if len(items) == 0 {
		return emptyChoice(label, "the tenant has no node: add one first (a on the nodes screen)")
	}
	return pickerField(label, "the node to ask", "node", items, first)
}

// pickedNode is the node a form's picker holds, refusing a form with none
// picked.
func pickedNode(f formScreen, label string) (string, error) {
	if n := f.valueOf(label); n != "" {
		return n, nil
	}
	return "", fault.New(fault.Invalid, "pick the node: enter on the Node field opens the tenant's nodes")
}

// missingNode is the line a form says when the node it was opened from is
// not among the nodes read (past the pages a form reads, or removed since),
// so the node it offers first is never taken for that one unseen; empty when
// it is among them or none was named.
func missingNode(set choiceSet, first string) []string {
	if first == "" {
		return nil
	}
	for _, n := range set.nodes {
		if n.name == first {
			return nil
		}
	}
	return []string{"Node " + clean(first) + " is not among the " + num(int64(len(set.nodes))) + " nodes read: choose one below, or name it on the command line shown."}
}

// queryOpenMsg asks the query form to open the table of what the node
// answers: the form is left as it is, so esc brings the person back to refine
// the condition.
type queryOpenMsg struct {
	s   screen
	cmd tea.Cmd
}

// newQueryForm asks which node to ask, at which level, under which condition.
// The condition is the language of routing and search restricted to what a
// query can say (PS3.4 C.2.2.2); the server refuses the rest with the leaf
// named, and its words show on the form.
func newQueryForm(c *ctx, tenant, first string, set choiceSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Ask a node of " + clean(tenant),
		intro: append([]string{
			"A node answers with ORIGINAL values: its patients' names and identifiers as it holds them, never de-identified. They are shown on the next screen and kept nowhere (not on disk, not in a log, not in the audit, which records only the node, the level and how many); leaving that screen forgets them.",
			"The condition is an \"and\" of attributes, each by keyword: PatientID == \"P-0042\" and StudyDate >= 2024-01-01. Allowed: == (one value), in (\"CT\", \"MR\"), >= and <= or between X and Y on dates and times, like with * and ?, present. Not allowed: or, not, catalog fields. A series query names its study (StudyInstanceUID == \"...\"), an image query its series too. Empty asks for every study, which a node may refuse or bound.",
		}, missingNode(set, first)...),
		fields: []formField{
			nodePickField(lblQNode, set, first),
			{label: lblQLevel, choices: queryLevels},
			{label: lblQCondition, hint: "such as PatientID == \"P-0042\"; empty asks for every study; up to 4096 characters", in: field{limit: maxConditionRunes}},
			{label: lblQFields, hint: "optional: more attributes to ask for, by keyword, separated by commas, such as StudyDescription,ModalitiesInStudy"},
			{label: lblQLimit, hint: "optional: the most matches, 1 to 10000 (default 1000)"},
		},
		verb:    "ask",
		refusal: true,
		cmd:     queryCommand(tenant, first),
		topic:   topicQuery,
	}
	f.cmdOf = func(f formScreen) string { return queryCommand(tenant, f.valueOf(lblQNode)) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.nodes) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no node: add one first")
		}
		node, err := pickedNode(f, lblQNode)
		if err != nil {
			return nil, err
		}
		req := &v1.QueryRequest{Tenant: tenant, Node: node, Condition: f.valueOf(lblQCondition),
			Level: queryLevelOf(f.valueOf(lblQLevel))}
		for _, k := range strings.Split(f.valueOf(lblQFields), ",") {
			if k = strings.TrimSpace(k); k != "" {
				req.Fields = append(req.Fields, k)
			}
		}
		if len(req.Fields) > 64 {
			return nil, fault.New(fault.Invalid, "ask for at most 64 more fields")
		}
		if v := f.valueOf(lblQLimit); v != "" {
			n, err := wholeIn(v, "the limit", 1, 10000)
			if err != nil {
				return nil, err
			}
			req.Limit = n
		}
		s, cmd := newQueryResults(c, req)
		// The form is told by a call of its own, so the message reaches it and
		// it is left waiting only for as long as the screen takes to open.
		return c.call(f.id, func(context.Context) tea.Msg { return queryOpenMsg{s: s, cmd: cmd} }), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(queryOpenMsg)
		if !ok {
			return f, nil, false
		}
		f.busy = false
		return f, push(m.s, m.cmd), true
	}
	return f
}

// queryRow is what a row of the results stands for: the attributes the node
// answered, each with its keyword, and the UID of the level's own key.
type queryRow struct {
	attrs []pair
	// uid is the Study Instance UID of a study-level row, which a retrieve
	// takes; empty at the other levels.
	uid string
}

// queryResult is a node's answer kept in memory for as long as the table is
// open: the columns, the rows' attributes, how many came and whether the
// answer was cut.
type queryResult struct {
	tags       []tagName
	names      []string
	rows       []queryRow
	total      int64
	truncated  bool
	unsupports bool
}

// queryState is what the results screen keeps: the node asked, the level, the
// answer once it came and the studies marked. It is the only copy of the
// original values the program holds, and it goes with the screen.
type queryState struct {
	tenant, node string
	level        v1.QueryLevel
	// res is what the node has answered so far, and done says it has ended:
	// rows are shown as they arrive, from the stream that collects them.
	res     *queryResult
	done    bool
	started bool
	stream  *queryStream
	marked  map[string]bool
	order   []string
}

// queryStream collects a node's answer as it streams, so the table can show
// the rows that arrived while the node is still answering. The values stay in
// memory for as long as the screen lives, as the table's own do.
type queryStream struct {
	mu    sync.Mutex
	res   queryResult
	seen  map[string]bool
	level v1.QueryLevel
}

// add takes the matches of one message of the stream.
func (s *queryStream) add(m *v1.QueryResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	for _, match := range m.GetMatches() {
		r := queryRow{}
		for _, at := range match.GetAttributes() {
			name := at.GetKeyword()
			if name == "" {
				name = at.GetTag()
			}
			if !s.seen[at.GetTag()] {
				s.seen[at.GetTag()] = true
				s.res.tags = append(s.res.tags, tagName{at.GetTag(), name})
			}
			r.attrs = append(r.attrs, pair{name, at.GetValue()})
			if at.GetTag() == "0020000D" && s.level <= v1.QueryLevel_QUERY_LEVEL_STUDY {
				r.uid = at.GetValue()
			}
		}
		s.res.rows = append(s.res.rows, r)
	}
	if m.GetLast() {
		s.res.total, s.res.truncated, s.res.unsupports = m.GetTotal(), m.GetTruncated(), m.GetKeysNotSupported()
	}
}

// snapshot is what has arrived so far, with its columns in tag order.
func (s *queryStream) snapshot() *queryResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &queryResult{rows: slices.Clone(s.res.rows), tags: slices.Clone(s.res.tags),
		total: s.res.total, truncated: s.res.truncated, unsupports: s.res.unsupports}
	r.settle()
	return r
}

// queryTickMsg asks the table to take the rows that arrived since the last;
// queryShowMsg asks it to draw what it has, with no timer behind it.
type (
	queryTickMsg struct{}
	queryShowMsg struct{}
)

// queryTick is the timer that makes the table take what has arrived; it is
// armed only for a program that refreshes its screens.
func queryTick(c *ctx, to int) tea.Cmd {
	if c.refresh <= 0 {
		return nil
	}
	return tea.Tick(queryShowEvery, func(time.Time) tea.Msg { return deliverMsg{to: to, msg: queryTickMsg{}} })
}

// queryResultMsg is the answer of a query, for the table it was asked for.
type queryResultMsg struct {
	gen int
	res *queryResult
}

// queryMarkMsg toggles the mark of a study; queryMarkAllMsg marks every study
// or, when all are marked, none.
type (
	queryMarkMsg    struct{ uid string }
	queryMarkAllMsg struct{}
)

// columns are the table's columns: a mark for a study, then each attribute any
// match carries, in tag order as the command line's table does.
func (q *queryState) columns() []column {
	cols := []column{}
	if q.level == v1.QueryLevel_QUERY_LEVEL_STUDY {
		cols = append(cols, column{"MARK", 4, 4})
	}
	for _, n := range q.res.names {
		maxW := 32
		if strings.HasSuffix(n, "UID") {
			maxW = 64
		}
		cols = append(cols, column{n, min(width(n), 12), maxW})
	}
	return cols
}

// rows are the table's rows, each cell cleaned as every list does.
func (q *queryState) rows() []row {
	out := make([]row, 0, len(q.res.rows))
	for _, r := range q.res.rows {
		var cells []string
		if q.level == v1.QueryLevel_QUERY_LEVEL_STUDY {
			mark := "[ ]"
			if q.marked[r.uid] {
				mark = "[x]"
			}
			cells = append(cells, mark)
		}
		for _, name := range q.res.names {
			v := "-"
			for _, a := range r.attrs {
				if a.label == name && a.value != "" {
					v = a.value
				}
			}
			// A node's answer is drawn as rows set straight into the list
			// when a mark changes, past the page that cleans them, so each
			// cell is cleaned here.
			cells = append(cells, clean(v))
		}
		out = append(out, row{cells: cells, ref: r})
	}
	return out
}

// runQuery asks the node and collects what it streams into the stream the
// table reads as it goes. The values stay in memory and in the message that
// carries the end of the answer to the screen.
func runQuery(c *ctx, owner, gen int, req *v1.QueryRequest, stream *queryStream) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		err := cl.Query(ctx, req, func(m *v1.QueryResponse) error {
			stream.add(m)
			return nil
		})
		if err != nil {
			return failMsg{err}
		}
		return queryResultMsg{gen: gen, res: stream.snapshot()}
	})
}

// newQueryResults makes the table of what a node answers. Its first command
// asks the node; asking again is leaving the table and asking from the form,
// so a reload never makes a second query unseen.
func newQueryResults(c *ctx, req *v1.QueryRequest) (screen, tea.Cmd) {
	level := req.GetLevel()
	if level == v1.QueryLevel_QUERY_LEVEL_UNSPECIFIED {
		level = v1.QueryLevel_QUERY_LEVEL_STUDY
	}
	q := &queryState{tenant: req.GetTenant(), node: req.GetNode(), level: level, marked: map[string]bool{}, stream: &queryStream{level: level}}
	levelWord := queryLevels[level-1]
	l := newList(c, topicQuery, "ORIGINAL values from node "+clean(q.node)+" ("+levelWord+")", []column{{"MARK", 4, 4}}, "the node matched nothing: esc goes back to the form to widen the condition")
	l.crumbText = "query"
	l.cmd = queryCommand(q.tenant, q.node)
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		r, _ := sel.ref.(queryRow)
		return paneCard(c, l.paneRoom(c), "Match", r.attrs)
	}
	l.note = func(row) string {
		if q.res == nil {
			return ""
		}
		count := strconv.Itoa(len(q.res.rows)) + " matches"
		if len(q.res.rows) == 1 {
			count = "1 match"
		}
		s := count + "; the node's own values, kept nowhere, gone when you leave this screen"
		switch {
		case !q.done:
			s = count + " so far, the node is still answering (esc stops it); the node's own values, kept nowhere"
		case q.res.truncated:
			s = count + ", cut at the limit; gone when you leave this screen"
		}
		if q.res.unsupports {
			s += "; some keys were not supported"
		}
		return s
	}
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		if q.started {
			// Read again after a screen above it closed: what the node said
			// so far is shown as it is, never asked a second time.
			return c.call(l.id, func(context.Context) tea.Msg { return queryShowMsg{} })
		}
		q.started = true
		return tea.Batch(runQuery(c, l.id, l.gen, req, q.stream), queryTick(c, l.id))
	}
	l.openWhat = "match"
	show := func(c *ctx, l listScreen) listScreen {
		l.cols = q.columns()
		nl, _ := l.page(c, pageMsg{gen: l.gen, rows: q.rows(), whole: true})
		return nl.(listScreen)
	}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		switch m := msg.(type) {
		case queryResultMsg:
			q.res, q.done = m.res, true
			return show(c, l), nil, true
		case queryTickMsg:
			// The rows that arrived since the last tick, while the node is
			// still answering; a tick after the end shows nothing more.
			if q.done {
				return l, nil, true
			}
			q.res = q.stream.snapshot()
			return show(c, l), queryTick(c, l.id), true
		case queryShowMsg:
			if !q.done {
				q.res = q.stream.snapshot()
			}
			return show(c, l), nil, true
		case queryMarkMsg:
			if q.res == nil || m.uid == "" {
				return l, nil, true
			}
			q.toggle(m.uid)
			l.rows = q.rows()
			return l, say(q.markedWords()), true
		case queryMarkAllMsg:
			if q.res == nil {
				return l, nil, true
			}
			q.toggleAll()
			l.rows = q.rows()
			return l, say(q.markedWords()), true
		case failMsg, canceledMsg:
			// What arrived before the node refused or esc stopped it stays on
			// the table, as the answer so far.
			q.done = true
			if q.res = q.stream.snapshot(); len(q.res.rows) > 0 {
				l = show(c, l)
			} else {
				q.res = nil
			}
			l.loading = false
			return l, nil, false
		}
		return l, nil, false
	}
	l.actions = queryActions(c, q)
	nl, cmd := l.start(c)
	return nl, cmd
}

// tagName pairs a tag with the name its column carries.
type tagName struct{ tag, name string }

// settle fixes the columns of an answer in the order of the tags, the level's
// own UID last since it is the longest and the pane shows it whole.
func (r *queryResult) settle() {
	slices.SortFunc(r.tags, func(a, b tagName) int { return strings.Compare(a.tag, b.tag) })
	var last []string
	for _, t := range r.tags {
		if strings.HasSuffix(t.name, "UID") {
			last = append(last, t.name)
			continue
		}
		r.names = append(r.names, t.name)
	}
	r.names = append(r.names, last...)
}

// toggle marks a study or unmarks it.
func (q *queryState) toggle(uid string) {
	if q.marked[uid] {
		delete(q.marked, uid)
		q.order = slices.DeleteFunc(q.order, func(u string) bool { return u == uid })
		return
	}
	q.marked[uid] = true
	q.order = append(q.order, uid)
}

// toggleAll marks every study, or none when all are marked.
func (q *queryState) toggleAll() {
	all := true
	for _, r := range q.res.rows {
		all = all && q.marked[r.uid]
	}
	q.marked, q.order = map[string]bool{}, nil
	if all {
		return
	}
	for _, r := range q.res.rows {
		if r.uid != "" && !q.marked[r.uid] {
			q.marked[r.uid] = true
			q.order = append(q.order, r.uid)
		}
	}
}

// markedWords say how many studies are marked and what R does with them.
func (q *queryState) markedWords() string {
	return strconv.Itoa(len(q.order)) + " marked: tab, then retrieve, pulls them in; the studies marked are in this screen only"
}

// queryActions are the keys of the results: mark a study, mark all, and pull
// the marked studies in. Pulling in is the operator's and never a masked key's,
// as the server asks, since the selection is made of original identifiers.
func queryActions(c *ctx, q *queryState) []action {
	acts := []action{}
	if q.level == v1.QueryLevel_QUERY_LEVEL_STUDY {
		acts = append(acts,
			action{key: "x", help: "mark", needsRow: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
				r, _ := ref.(queryRow)
				return func() tea.Msg { return deliverMsg{to: self.sid(), msg: queryMarkMsg{uid: r.uid}} }
			}},
			action{key: "a", help: "mark all", do: func(c *ctx, self screen, _ any) tea.Cmd {
				return func() tea.Msg { return deliverMsg{to: self.sid(), msg: queryMarkAllMsg{}} }
			}},
			action{key: "R", help: "retrieve", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				uids := slices.Clone(q.order)
				if len(uids) == 0 {
					r, ok := ref.(queryRow)
					if !ok || r.uid == "" {
						return say("mark the studies to pull in (tab, then mark), then tab and choose retrieve")
					}
					uids = []string{r.uid}
				}
				return newRetrieveFlow(c, q.tenant, q.node, uids)
			}})
	}
	return allowed(c, q.tenant, acts)
}
