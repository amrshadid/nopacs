// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	tenantrules "github.com/amrshadid/nopacs/internal/tenant"
)

// Labels of the change-by-search form's fields.
const (
	lblBatchAddInUse = "Add, names in use"
	lblBatchAddNew   = "Add, new names"
	lblBatchRemove   = "Remove, names in use"
)

// topicsBatchAction is the T key of a search's results: add or remove topics
// on every row the search finds. It needs the writer role, and it is left
// out of the instance level (an instance holds no topics) and of a saved
// search, which the server cannot take by name.
func topicsBatchAction(c *ctx, tenant string, p searchParams) (action, bool) {
	level, ok := topicsBatchLevel(p.level)
	if !ok || !c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) {
		return action{}, false
	}
	return action{key: "T", help: "change topics of these rows", do: func(c *ctx, self screen, _ any) tea.Cmd {
		cur, _ := self.(listScreen)
		st, _ := cur.params.(searchState)
		if st.params.saved != "" {
			return say("a change of topics takes the condition: run the search from the search screen to change the topics of its rows")
		}
		return newTopicsBatchFlow(c, tenant, level, st.params.query)
	}}, true
}

// newTopicsBatchFlow reads the names in use at the level, then opens the form
// that changes the topics of the rows a search finds.
func newTopicsBatchFlow(c *ctx, tenant string, level v1.TopicLevel, query string) tea.Cmd {
	l := loadScreen{base: base{c.newID()}, heading: "Change the topics of the rows of the search of " + clean(tenant), cmd: topicsBatchCommand(tenant, topicLevelName(level), query, nil, nil),
		build: func(c *ctx, set choiceSet) screen { return newTopicsBatchForm(c, tenant, level, query, set) }}
	return push(l, topicsBatchChoicesCall(c, l.id, tenant, level))
}

// topicsBatchCommand is the command that does the same as the change, with
// what is known of it now.
func topicsBatchCommand(tenant, level, query string, add, remove []string) string {
	cmd := "nopacs topic change " + clean(tenant) + " --level " + level
	if query != "" {
		cmd += " --query '" + strings.ReplaceAll(clean(query), "'", `'\''`) + "'"
	}
	if len(add) > 0 {
		cmd += " --add " + clean(strings.Join(add, ","))
	}
	if len(remove) > 0 {
		cmd += " --remove " + clean(strings.Join(remove, ","))
	}
	if len(add)+len(remove) == 0 {
		cmd += " --add NAME"
	}
	return cmd
}

// newTopicsBatchForm asks which topics to add to and remove from every row of
// the search: names in use at the level to pick, new names to type, each
// checked before any call. Its answer is the preview; nothing is changed
// until it is confirmed there.
func newTopicsBatchForm(c *ctx, tenant string, level v1.TopicLevel, query string, set choiceSet) screen {
	var offered []string
	labels := map[string]string{}
	for _, n := range set.topicNames {
		if n.GetLevel() == level {
			offered = append(offered, n.GetTopic())
			labels[n.GetTopic()] = n.GetTopic() + " (" + plural(int(n.GetRows()), "row") + ")"
		}
	}
	word := topicLevelName(level)
	var fields []formField
	if len(offered) > 0 {
		hint := "space marks a name already in use at this level"
		if set.topicsCut {
			hint += " (the first names only: type any other)"
		}
		fields = append(fields, multiOf(lblBatchAddInUse, hint, offered, labels, nil))
	}
	fields = append(fields, filled(lblBatchAddNew, topicNameHint, ""))
	if len(offered) > 0 {
		fields = append(fields, multiOf(lblBatchRemove, "space marks the names to take off every row that holds them", offered, labels, nil))
	}
	f := formScreen{
		base: base{c.newID()}, heading: "Change the topics of the rows of the search of " + clean(tenant),
		intro: []string{
			"Adds topics to, or removes them from, every " + word + " the search finds" + queryNote(query) + ", up to 100000 rows, as a job. A name a row holds already is left; a row that would hold more than " + itoa(maxTopicsPerRow) + " is left as it is.",
			topicsAreNotKeys + " The next screen says how many rows the search finds now and shows the first of them; nothing changes until you confirm it there.",
		},
		fields: fields, verb: "preview", pop: 1, refusal: true, topic: topicTopics, askLeave: true,
	}
	add := func(f formScreen) []string { return topicWords(f.valueOf(lblBatchAddInUse), f.valueOf(lblBatchAddNew)) }
	remove := func(f formScreen) []string { return topicWords(f.valueOf(lblBatchRemove)) }
	f.cmdOf = func(f formScreen) string { return topicsBatchCommand(tenant, word, query, add(f), remove(f)) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		a, r := add(f), remove(f)
		if err := checkTopicBatchWords(a, r); err != nil {
			return nil, err
		}
		return previewTopicsBatch(c, f.id, &v1.ChangeTopicsBySearchRequest{Tenant: tenant, Level: level, Query: query, Add: a, Remove: r}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(topicsBatchPreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newTopicsBatchConfirm(c, m), nil, true
	}
	return f
}

// queryNote says the search a form changes the rows of, in words.
func queryNote(query string) string {
	if query == "" {
		return " (no condition: every row of the level)"
	}
	return " (" + clean(query) + ")"
}

// checkTopicBatchWords refuses, before any call, names the server would
// refuse: none at all, one that cannot be a topic, or one on both sides.
func checkTopicBatchWords(add, remove []string) error {
	if len(add)+len(remove) == 0 {
		return fault.New(fault.Invalid, "give at least one topic to add or to remove: space marks a name, or type one")
	}
	for _, names := range [][]string{add, remove} {
		if len(names) == 0 {
			continue
		}
		if err := checkTopicWords(names, 0, false); err != nil {
			return err
		}
	}
	for _, n := range add {
		if containsString(remove, n) {
			return fault.New(fault.Invalid, "\""+clean(n)+"\" is both added and removed: leave it on one side")
		}
	}
	return nil
}

// newTopicsBatchConfirm shows how many rows the change reaches and the first
// of them, and asks for the tenant's name to be typed before it makes the job
// and follows it.
func newTopicsBatchConfirm(c *ctx, m topicsBatchPreviewMsg) screen {
	tenant := m.req.GetTenant()
	rows := m.prev.GetRows()
	var first []string
	// The preview names the first rows only; the job reads the rest from the
	// server in pages. A screen keeps at most the bound the server names, so
	// a preview that answered more holds no more of them here.
	for _, t := range m.prev.GetFirst()[:min(len(m.prev.GetFirst()), tenantrules.MaxTopicsBatchPreview)] {
		first = append(first, clean(topicTargetPath(t)))
	}
	intro := []string{
		"The search finds " + plural(int(rows), topicLevelName(m.req.GetLevel())+" row") + " now. Add: " + orWords(clean(strings.Join(m.req.GetAdd(), ", ")), "nothing") +
			". Remove: " + orWords(clean(strings.Join(m.req.GetRemove(), ", ")), "nothing") + ".",
	}
	if len(first) > 0 {
		line := "The first " + itoa(int64(len(first))) + ": " + strings.Join(first, ", ")
		if rest := rows - int64(len(first)); rest > 0 {
			line += ", and " + itoa(rest) + " more"
		}
		intro = append(intro, line+".")
	}
	intro = append(intro, "This starts a job that changes each row as adding and removing a topic does, in pages that survive a restart; one runs at a time in a tenant. The jobs screen follows it.")
	f := formScreen{
		base: base{c.newID()}, heading: "Change the topics of " + plural(int(rows), topicLevelName(m.req.GetLevel())+" row"),
		intro:    intro,
		fields:   []formField{{label: "Type the tenant", hint: tenant}},
		want:     tenant,
		confirms: true,
		verb:     "change",
		pop:      1,
		refusal:  true,
		topic:    topicTopics,
	}
	if rows == 0 {
		// An empty want can never be matched, so the form cannot be sent.
		f.want = ""
		f.msg = "the search finds no row: go back and change the search"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return startTopicsBatch(c, f.id, m.req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		started, ok := msg.(topicsBatchStartedMsg)
		if !ok {
			return nil, nil, false
		}
		job, cmd := newJobDetail(c, tenant, started.res.GetJob().GetId())
		return f, backThen(f.pop, "topics job "+started.res.GetJob().GetId()+" started: "+plural(int(started.res.GetRows()), "row")+"; follow it here",
			push(job, cmd)), true
	}
	return f
}

// topicTargetPath writes a topic target as the path that names the row.
func topicTargetPath(t *v1.TopicTarget) string {
	parts := []string{t.GetPatientLabel()}
	if t.GetStudyLabel() != "" {
		parts = append(parts, t.GetStudyLabel())
	}
	if t.GetSeriesLabel() != "" {
		parts = append(parts, t.GetSeriesLabel())
	}
	return strings.Join(parts, "/")
}

// topicsText writes a row's topics for a column: the names, comma separated,
// or "-" for none.
func topicsText(topics []string) string {
	return orWords(clean(strings.Join(topics, ", ")), "-")
}
