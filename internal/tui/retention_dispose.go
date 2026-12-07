// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newDueList lists the studies due now, held ones marked; rule limits it to
// one rule when given. x disposes of the study on the row alone, X of
// every study due under its rule.
func newDueList(c *ctx, tenant, rule string) (screen, tea.Cmd) {
	return newDueListOf(c, tenant, rule, 0)
}

// newDueListOf lists the studies due now, or with days above zero those due
// within that many days of now, those due already among them: a forecast from
// the rules and the catalog as they stand, so nothing is disposed of from it.
func newDueListOf(c *ctx, tenant, rule string, days int) (screen, tea.Cmd) {
	heading := "Studies due in " + clean(tenant)
	cmd := "nopacs retention due " + clean(tenant)
	if days > 0 {
		heading = "Studies coming due in " + clean(tenant) + " within " + itoa(int64(days)) + " days"
		cmd += " --before " + itoa(int64(days)) + "d"
	}
	if rule != "" {
		heading += " under " + clean(rule)
		cmd += " --rule " + clean(rule)
	}
	l := newList(c, topicRetention, heading, []column{{"STUDY", 8, 50}, {"RULE", 6, 40}, {"ACTION", 6, 8}, {"DUE", 8, 10}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}, {"NOTE", 4, 20}},
		"no study is due")
	l.cmd = cmd + " --held"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return duePage(c, l.id, l.gen, token, tenant, rule, days)
	}
	if days == 0 && c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{
			{key: "x", help: "dispose this study", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				d, _ := ref.(*v1.DueStudy)
				return push(newDisposeReason(c, tenant, d.GetRule(), d), nil)
			}},
			{key: "X", help: "dispose all due under this rule", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				d, _ := ref.(*v1.DueStudy)
				return push(newDisposeReason(c, tenant, d.GetRule(), nil), nil)
			}},
		}
	}
	nl, start := l.start(c)
	return nl, start
}

// disposeCommand is the command that previews, or with a token makes, a
// disposal, with the studies chosen when there are some.
func disposeCommand(tenant, rule string, chosen []*v1.ChosenStudy, token string) string {
	cmd := "nopacs retention dispose " + clean(tenant) + " --rule " + clean(rule) + " --reason TEXT"
	for _, s := range chosen {
		cmd += " --study " + clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel())
	}
	if token != "" {
		return cmd + " --confirm " + clean(token)
	}
	return cmd + " --preview"
}

// newDisposeReason is the first step of a disposal: why. The server's preview
// needs the reason as the disposal does, and shows what would be deleted.
// With study given the disposal takes that study alone, by its labels,
// and the server refuses it if it is no longer due or a hold covers it.
func newDisposeReason(c *ctx, tenant, rule string, study *v1.DueStudy) screen {
	heading := "Dispose of what is due under " + clean(rule)
	intro := []string{
		"The next screen lists the studies that would be deleted, the oldest due first and none held, and what that deletes in all.",
		"Nothing is deleted until you confirm it there. Each delete carries your reason and can be undone in its grace period.",
	}
	var chosen []*v1.ChosenStudy
	if study != nil {
		name := study.GetPatientLabel() + "/" + study.GetStudyLabel()
		heading = "Dispose of study " + clean(name) + " under " + clean(rule)
		intro = []string{
			"Only this study is disposed of; the rest of the rule's due studies stay as they are.",
			"The next screen shows what it deletes. Nothing is deleted until you confirm it there, and the delete can be undone in its grace period.",
		}
		chosen = []*v1.ChosenStudy{{PatientLabel: study.GetPatientLabel(), StudyLabel: study.GetStudyLabel()}}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro:   intro,
		fields:  []formField{{label: "Reason", hint: "why, kept with every delete"}},
		verb:    "preview",
		pop:     1,
		topic:   topicRetention,
		cmd:     disposeCommand(tenant, rule, chosen, ""),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "say why the studies are disposed of")
		}
		return previewDispose(c, f.id, tenant, rule, f.value(0), chosen), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(disposePreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newDisposePreview(c, tenant, m), nil, true
	}
	return f
}

// disposePreviewScreen shows what a disposal would delete.
type disposePreviewScreen struct {
	detailScreen
}

// newDisposePreview shows a preview: the counts, the studies listed and the
// token; c goes on to the confirmation.
func newDisposePreview(c *ctx, tenant string, m disposePreviewMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Dispose under " + clean(m.rule), ref: m, panels: disposePreviewPanels, topic: topicRetention,
		cmd: disposeCommand(tenant, m.rule, m.chosen, "")}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		p, _ := ref.(disposePreviewMsg)
		if p.res.GetConfirm() == "" || len(p.res.GetStudies()) == 0 {
			return nil
		}
		return push(newDisposeConfirm(c, tenant, p), nil)
	}}}
	return disposePreviewScreen{detailScreen: d}
}

// update is the detail screen's.
func (s disposePreviewScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// disposePairs are the lines of a disposal's preview.
func disposePairs(c *ctx, ref any) []pair {
	m, _ := ref.(disposePreviewMsg)
	p := m.res
	n := p.GetCounts()
	ps := []pair{
		{"Rule", p.GetRule()},
		{"Studies", itoa(int64(len(p.GetStudies()))) + " listed, " + itoa(p.GetStudiesNotListed()) + " not listed, " + itoa(p.GetStudiesHeld()) + " held and skipped"},
		{"Deletes", itoa(n.GetInstances()) + " instances, " + output.Bytes(n.GetBytes())},
		{"Confirm token", p.GetConfirm()},
	}
	for i, s := range p.GetStudies() {
		label := ""
		if i == 0 {
			label = "Studies listed"
		}
		ps = append(ps, pair{label, s.GetPatientLabel() + "/" + s.GetStudyLabel() + ", due " + listDate(s.GetDueTime(), c.loc, "-")})
	}
	return ps
}

// newDisposeConfirm asks for the rule's name to be typed, then queues the
// deletion of exactly the studies the preview listed.
func newDisposeConfirm(c *ctx, tenant string, m disposePreviewMsg) screen {
	n := int64(len(m.res.GetStudies()))
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete " + itoa(n) + " studies under " + clean(m.rule),
		intro: []string{
			"This queues a job that deletes exactly the studies the preview listed, each as an ordinary delete with your reason.",
			"Each can be undone during its grace period; after it the bytes are purged from every copy.",
			"If data fell due or a hold was placed since the preview, the server refuses, and you preview again.",
		},
		fields:   []formField{{label: "Type the rule name", hint: m.rule}},
		want:     m.rule,
		confirms: true,
		verb:     "delete",
		pop:      2,
		topic:    topicRetention,
		result:   landOnJobPop(tenant),
		cmd:      disposeCommand(tenant, m.rule, m.chosen, m.res.GetConfirm()),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return dispose(c, f.id, tenant, m.rule, m.reason, m.res.GetConfirm(), m.chosen), nil
	}
	return f
}
