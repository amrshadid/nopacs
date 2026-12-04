// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the check that ends the steps of a rule (what it would make
// due, as the server counts it, and the save that is its own step) and the
// removal of a rule, which says what it changes before it asks.

// rulePreviewScreen is the check of a rule: what it would make due, as the
// server counts it, with the keys that save it, go back to its values or
// leave. Nothing is saved on this screen until a key says so, and a rule that
// deletes is saved only after its name is typed.
type rulePreviewScreen struct {
	detailScreen
	fl    ruleFlow
	ask   ruleAsk
	first ruleValues
	form  formScreen
	// msg is why the last save was refused.
	msg string
	// busy says a save is on its way.
	busy bool
}

// previewScreen builds the screen of the check.
func (fl ruleFlow) previewScreen(c *ctx, m rulePreviewMsg, first ruleValues, form formScreen) screen {
	heading := "Create a retention rule"
	if m.ask.change {
		heading = "Change rule " + clean(m.ask.rule.GetName())
	}
	d := detailScreen{base: base{c.newID()}, heading: heading + ": what it would make due", ref: m, topic: topicRetention, crumbText: "preview",
		panels: rulePreviewPanels}
	s := rulePreviewScreen{detailScreen: d, fl: fl, ask: m.ask, first: first, form: form}
	// The change of the values stands first, so the cursor starts on a key
	// that saves nothing: an enter pressed twice at the end of the steps must
	// not save a rule.
	s.actions = []action{
		{key: "e", help: "change the values", group: "Save", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "save the rule", group: "Save", do: func(c *ctx, self screen, _ any) tea.Cmd { return s.saveOrConfirm(c, self) }},
		{key: "x", help: "cancel, saving nothing", group: "Save", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return backMsg{n: 3} }
		}},
	}
	if m.ask.change {
		s.actions[1].help = "save the change"
	}
	return s
}

// command is the check's command: the one that does the same, asking only for
// the check.
func (s rulePreviewScreen) command(*ctx) string {
	return s.fl.ruleCommand(s.fl.allValues(s.first, s.form), true)
}

// saveOrConfirm saves a rule that reviews; a rule that deletes asks for its
// name first.
func (s rulePreviewScreen) saveOrConfirm(c *ctx, _ screen) tea.Cmd {
	if s.ask.rule.GetAction() == v1.RetentionAction_RETENTION_ACTION_DELETE {
		return push(s.confirmForm(c), nil)
	}
	return func() tea.Msg { return deliverMsg{to: s.id, msg: ruleSaveMsg{}} }
}

// ruleSaveMsg tells the check to save.
type ruleSaveMsg struct{}

// confirmForm asks for the name of a rule that deletes to be typed: its due
// studies are queued for deletion by the daily pass, and a preview is not a
// delete, so the save is its own confirmed step.
func (s rulePreviewScreen) confirmForm(c *ctx) formScreen {
	name := s.ask.rule.GetName()
	f := formScreen{
		base: base{c.newID()}, heading: "Save rule " + clean(name) + " that deletes", verb: "save", topic: topicRetention, refusal: true,
		intro: []string{
			"The rule's action is delete: from the next daily pass the studies it makes due are queued for deletion, each an ordinary delete with its grace period.",
			"What the check showed is not a delete. Type the rule's name to save the rule.",
		},
		fields: []formField{{label: "Type the rule name", hint: name}}, want: name, confirms: true,
	}
	f.cmdOf = func(formScreen) string { return s.fl.ruleCommand(s.fl.allValues(s.first, s.form), false) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return saveRule(c, f.id, s.ask), nil }
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(ruleSavedMsg)
		if !ok {
			return nil, nil, false
		}
		return f, s.fl.landRule(c, m, 4), true
	}
	return f
}

// update saves on the check's own message and takes the answer of the save.
func (s rulePreviewScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case ruleSaveMsg:
		s.busy, s.msg = true, ""
		return s, saveRule(c, s.id, s.ask)
	case ruleSavedMsg:
		s.busy = false
		return s, s.fl.landRule(c, msg, 3)
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		if fault.KindOf(msg.err) == fault.Aborted {
			s.msg = "not saved: the rule changed since you opened it; leave and open it again (" + s.msg + ")"
		}
		return s, nil
	case canceledMsg:
		s.busy = false
		return s, nil
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// view is the detail screen's, with why the last save was refused, or that it
// is under way, at the foot.
func (s rulePreviewScreen) view(c *ctx) []string {
	lines := s.detailScreen.view(c)
	switch {
	case s.busy:
		lines = append(lines, c.st.faint("saving; esc cancels"))
	case s.msg != "":
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// landRule ends the steps after a save: it leaves the n screens they opened,
// says what was saved and how to undo it, and opens the rule's screen, unless
// the steps began on it, which is then read again.
func (fl ruleFlow) landRule(c *ctx, m ruleSavedMsg, n int) tea.Cmd {
	name := m.rule.GetName()
	note := "retention rule " + clean(name) + " added; undo: nopacs retention rule delete " + clean(fl.tenant) + " " + clean(name)
	if m.change {
		note = "retention rule " + clean(name) + " changed; undo: change it back with nopacs retention rule update " + clean(fl.tenant) + " " + clean(name) + " to its earlier values"
	}
	if fl.fromRule {
		return backThen(n, note, nil)
	}
	s, cmd := newRuleScreen(c, fl.tenant, m.rule)
	return backThen(n, note, push(s, cmd))
}

// rulePreviewPanels are the panels of a rule's check: the rule as it would be
// stored, what it would make due now beside what the rules make due as they
// stand, the first studies whose due time moves, and the months.
func rulePreviewPanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(rulePreviewMsg)
	r := m.rule
	rule := []pair{{"Name", r.GetName()}, {"Matches", output.RetentionSelector(r.GetSelector())}, {"Keep at least", periodWords(r.GetKeepAtLeast())},
		{"Due after", periodWords(r.GetDisposeAfter())}, {"Action", output.RetentionAction(r.GetAction())}}
	if r.GetAction() == v1.RetentionAction_RETENTION_ACTION_DELETE {
		rule = append(rule, pair{"Saving", "queues what is due for deletion at the daily pass; asks for the name first"})
	}
	return []panelSpec{
		rowsPanel(c, "The rule as it would be stored", rule),
		{title: "What it would make due", wide: true, lines: func(inner int) []string { return planLines(c.st, previewPlan(c, m.prev), inner) }},
		{title: "Coming due by month", wide: true, lines: func(inner int) []string { return monthLines(c, m.prev.GetMonths(), inner) }},
	}
}

// previewPlan is a rule preview as a plan: the server's counts, what the
// notice holds back and until when, and the first studies it moves.
func previewPlan(c *ctx, p *v1.RetentionRulePreview) planView {
	v := planView{
		counts: []planCount{
			{"Due now after the change", p.GetStudiesDueNow(), "studies"},
			{"Due now as the rules stand", p.GetStudiesDueNowBefore(), "studies"},
			{"Studies whose due time moves", p.GetStudiesChanged(), ""},
			{"Held back by the notice", p.GetStudiesHeldBack(), "studies"},
		},
		bytes: p.GetBytesDueNow(), hasBytes: true,
		notes: []string{"Size is that of the studies due now after the change; they hold " + output.Human(p.GetBytesDueNow()) + " as archived"},
	}
	if p.GetStudiesHeldBack() > 0 {
		v.notes = append(v.notes, "the notice holds them back until "+whenText(c, p.GetNoticeUntil()))
	}
	if len(p.GetStudies()) > 0 {
		v.sample = append(v.sample, []string{"STUDY", "DUE NOW", "DUE AFTER", "RULE", "NOTE"})
		for _, s := range p.GetStudies()[:min(len(p.GetStudies()), 5)] {
			note := ""
			if s.GetHeld() {
				note = "held"
			}
			v.sample = append(v.sample, []string{s.GetPatientLabel() + "/" + s.GetStudyLabel(), listDate(s.GetDueTimeBefore(), c.loc, "never"),
				listDate(s.GetDueTime(), c.loc, "never"), orWords(s.GetRule(), "-"), orWords(note, "-")})
		}
	}
	return v
}

// removePreview is the screen that says what removing a rule changes before it
// asks for the rule's name: what stops being due under it and what becomes due
// when the tenant's notice ends. A check is not a removal.
type removePreview struct {
	detailScreen
	tenant, name string
	// leave is how many screens above this one to leave once the rule is
	// removed.
	leave int
}

// newRemoveRule makes the screen of a removal: the server's check of what
// removing the rule changes, which asks for nothing until its key is pressed.
// leave is how many screens beneath the check also go when the rule is gone
// (the rule's own screen).
func newRemoveRule(c *ctx, tenant, name string, leave int) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Remove rule " + clean(name), ref: removePreviewMsg{rule: &v1.RetentionRule{Name: name}, prev: &v1.RetentionRulePreview{}}, loading: true,
		topic: topicRetention, crumbText: "remove", cmd: "nopacs retention rule delete " + clean(tenant) + " " + clean(name) + " --test-only"}
	d.panels = removePreviewPanels
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return previewRemoveRule(c, id, tenant, name) }
	d.actions = allowed(c, tenant, []action{{key: "d", help: "remove the rule", group: "Remove", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newRemoveConfirm(c, tenant, name, leave), nil)
	}}})
	return removePreview{detailScreen: d, tenant: tenant, name: name, leave: leave}, d.refetch(c, d.id, nil)
}

// update is the detail screen's.
func (s removePreview) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// removePreviewPanels are the panels of a removal's check: what the rule is,
// and what removing it changes now and when the tenant's notice ends.
func removePreviewPanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(removePreviewMsg)
	r, p := m.rule, m.prev
	stops := max(p.GetStudiesDueNowBefore()-p.GetStudiesDueNow(), 0)
	notes := []string{"A removal makes nothing due at once: what the rule kept stays kept until the tenant's notice ends"}
	if p.GetStudiesHeldBack() > 0 {
		notes = append(notes, "when the notice ends, "+num(p.GetStudiesHeldBack())+" studies become due, from "+whenText(c, p.GetNoticeUntil()))
	} else {
		notes = append(notes, "no study becomes due when the notice ends")
	}
	plan := planView{counts: []planCount{
		{"Due now as the rules stand", p.GetStudiesDueNowBefore(), "studies"},
		{"Due now without the rule", p.GetStudiesDueNow(), "studies"},
		{"Stop being due under the rule", stops, "studies"},
		{"Become due when the notice ends", p.GetStudiesHeldBack(), "studies"},
	}, notes: notes}
	return []panelSpec{
		rowsPanel(c, "The rule", []pair{{"Name", r.GetName()}, {"Matches", output.RetentionSelector(r.GetSelector())}, {"Keep at least", periodWords(r.GetKeepAtLeast())},
			{"Due after", periodWords(r.GetDisposeAfter())}, {"Action", output.RetentionAction(r.GetAction())}}),
		{title: "What removing it changes", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
	}
}

// newRemoveConfirm asks for the rule's name to be typed before it is removed.
func newRemoveConfirm(c *ctx, tenant, name string, leave int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete rule " + clean(name),
		intro: []string{
			"The rule is removed at once. What it kept stays kept until the tenant's notice ends, so a removal never makes data due in a moment.",
			"Corrections and jobs the rule made keep its name.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      2 + leave,
		topic:    topicRetention,
		refusal:  true,
		cmd:      "nopacs retention rule delete " + clean(tenant) + " " + clean(name) + " --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return removeRule(c, f.id, tenant, name), nil }
	return f
}
