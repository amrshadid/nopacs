// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Labels of the topic forms' fields.
const (
	lblTopicsInUse   = "Topics in use"
	lblTopicsNew     = "New topics"
	lblTopicsRemove  = "Topics to remove"
	topicNameHint    = "1 to 64 of a-z, 0-9, . _ - ; several separated by commas or spaces"
	topicsAreNotKeys = "A topic grants nothing: no route, retention rule, hold or send reads it, and it never widens what a key may read."
)

// topicAction is the k key of the catalog lists: the topics of the row under
// the cursor. Any key that may read the row sees them.
func topicAction(tenant string, ref func(any) []string) action {
	return action{key: "k", help: "topics", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		ns, cmd := newTopicRowList(c, tenant, strings.Join(ref(r), "/"))
		return push(ns, cmd)
	}}
}

// newTopicRowList lists the topics of one patient, study or series: when each
// was added and by which key. A writer on the tenant adds topics (a) and
// removes the one under the cursor (d).
func newTopicRowList(c *ctx, tenant, path string) (screen, tea.Cmd) {
	l := newList(c, topicTopics, "Topics of "+clean(path), []column{{"TOPIC", 5, 64}, {"ADDED", 5, 19}, {"ADDED BY", 8, 24}},
		"this row holds no topic"+emptyHint(c, tenant))
	l.crumbText = "topics"
	l.cmd = "nopacs topic show " + clean(tenant) + " " + clean(path)
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		return topicRowPage(c, l.id, l.gen, tenant, path)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) {
		l.actions = []action{
			{key: "a", help: "add topics", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newTopicAddFlow(c, tenant, path) }},
			{key: "d", help: "remove topics", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
				e, _ := r.(*v1.TopicEntry)
				return newTopicRemoveFlow(c, tenant, path, e.GetTopic())
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// emptyHint tells a writer how to give an empty row its first topic.
func emptyHint(c *ctx, tenant string) string {
	if c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) {
		return ": a adds one"
	}
	return ""
}

// newTopicNameList lists the topic names in use in the tenant, each with its
// level and how many rows of that level hold it.
func newTopicNameList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicTopics, "Topics of "+clean(tenant), []column{{"TOPIC", 5, 64}, {"LEVEL", 5, 8}, {"ROWS", 4, 10}},
		"no topic in use: add one from a patient, study or series in the catalog (tab, then topics)")
	l.crumbText = "topics"
	l.cmd = "nopacs topic list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return topicNamesPage(c, l.id, l.gen, token, tenant)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newTopicAddFlow reads the row's topics and the names in use at its level,
// then opens the form that adds some.
func newTopicAddFlow(c *ctx, tenant, path string) tea.Cmd {
	return topicFlow(c, tenant, path, "nopacs topic list "+clean(tenant)+" --level "+topicLevelName(topicLevelOf(path)), true,
		func(c *ctx, set choiceSet) screen { return newTopicAddForm(c, tenant, path, set) })
}

// newTopicAddForm asks which topics to put on the row: names already in use
// at its level to pick, and new names to type, each checked before any call.
func newTopicAddForm(c *ctx, tenant, path string, set choiceSet) screen {
	var offered []string
	labels := map[string]string{}
	for _, n := range set.topicNames {
		if n.GetLevel() != topicLevelOf(path) {
			continue
		}
		if !containsString(set.rowTopics, n.GetTopic()) {
			offered = append(offered, n.GetTopic())
			labels[n.GetTopic()] = n.GetTopic() + " (" + plural(int(n.GetRows()), "row") + ")"
		}
	}
	intro := []string{
		"Adds topics to " + clean(path) + ": short names a person or a platform puts on a row so it can be found again. A search finds the rows that carry one, and an event tells a platform each change.",
		topicsAreNotKeys + " A row holds at most " + itoa(maxTopicsPerRow) + ".",
	}
	var fields []formField
	if len(offered) > 0 {
		hint := "space marks a name already in use at this level; reuse beats a second spelling"
		if set.topicsCut {
			hint += " (the first names only: type any other)"
		}
		fields = append(fields, multiOf(lblTopicsInUse, hint, offered, labels, nil))
	}
	fields = append(fields, filled(lblTopicsNew, topicNameHint, ""))
	f := formScreen{
		base: base{c.newID()}, heading: "Add topics to " + clean(path), intro: intro, fields: fields,
		verb: "add", pop: 1, refusal: true, topic: topicTopics,
	}
	words := func(f formScreen) []string {
		return topicWords(f.valueOf(lblTopicsInUse), f.valueOf(lblTopicsNew))
	}
	f.cmdOf = func(f formScreen) string {
		return topicCommand("add", tenant, path, words(f))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		names := words(f)
		if err := checkTopicWords(names, len(set.rowTopics), true); err != nil {
			return nil, err
		}
		return addTopicsCall(c, f.id, tenant, path, names), nil
	}
	return f
}

// newTopicRemoveFlow reads the row's topics, then opens the form that removes
// some, with the one the cursor was on marked.
func newTopicRemoveFlow(c *ctx, tenant, path, chosen string) tea.Cmd {
	return topicFlow(c, tenant, path, "nopacs topic show "+clean(tenant)+" "+clean(path), false,
		func(c *ctx, set choiceSet) screen { return newTopicRemoveForm(c, tenant, path, chosen, set) })
}

// newTopicRemoveForm asks which of the row's topics to remove: a pick among
// the names it holds, never typed.
func newTopicRemoveForm(c *ctx, tenant, path, chosen string, set choiceSet) screen {
	pick := multiOf(lblTopicsRemove, "space marks the names to remove", set.rowTopics, nil, nil)
	if len(set.rowTopics) == 0 {
		pick = emptyChoice(lblTopicsRemove, "this row holds no topic")
	}
	for i, w := range pick.choices {
		pick.picked[i] = w == chosen
	}
	f := formScreen{
		base: base{c.newID()}, heading: "Remove topics from " + clean(path),
		intro: []string{
			"Removes topics from " + clean(path) + ". Only the names on the row change: nothing archived is touched, and the same names can be added again.",
			topicsAreNotKeys,
		},
		fields: []formField{pick},
		verb:   "remove", pop: 1, refusal: true, topic: topicTopics,
	}
	f.cmdOf = func(f formScreen) string {
		return topicCommand("remove", tenant, path, topicWords(f.valueOf(lblTopicsRemove)))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		names := topicWords(f.valueOf(lblTopicsRemove))
		if err := checkTopicWords(names, 0, false); err != nil {
			return nil, err
		}
		return removeTopicsCall(c, f.id, tenant, path, names), nil
	}
	return f
}

// maxTopicsPerRow is how many topics a row holds at most.
const maxTopicsPerRow = tenant.MaxTopicsPerRow

// topicCommand is the command that does the same as a topic form, with the
// names as they are now.
func topicCommand(verb, tenantName, path string, names []string) string {
	cmd := "nopacs topic " + verb + " " + clean(tenantName) + " " + clean(path)
	if len(names) == 0 {
		return cmd + " NAME..."
	}
	return cmd + " " + clean(strings.Join(names, " "))
}

// checkTopicWords refuses, before any call, names the server would refuse:
// none, one that cannot be a topic, or more than the row can hold with the
// ones it has (held, counted only when adding).
func checkTopicWords(names []string, held int, adding bool) error {
	if len(names) == 0 {
		return fault.New(fault.Invalid, "give at least one topic: space marks a name, or type one")
	}
	for _, n := range names {
		if tenant.ValidateTopicName(n) != nil {
			return fault.New(fault.Invalid, "\""+clean(n)+"\" is not a topic: it is 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\" (lower case, no space)")
		}
	}
	if adding && held+len(names) > tenant.MaxTopicsPerRow {
		return fault.New(fault.Invalid, "the row holds "+itoa(int64(held))+" and a row holds at most "+itoa(tenant.MaxTopicsPerRow)+": remove some first")
	}
	return nil
}
