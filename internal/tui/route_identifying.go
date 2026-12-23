// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/fault"
)

// lblKeepIdentifying is the question's one field: keep, or send nothing.
const lblKeepIdentifying = "Save anyway"

// identifyingRefused says whether err is the server's refusal of a rule set
// one of whose archive rules' naming rules would put a value identifying a
// person into the labels of a receiver that archives as received: a
// precondition failure that names allow_identifying_labels, the one way to
// keep such a rule.
func identifyingRefused(err error) bool {
	return fault.KindOf(err) == fault.Precondition && strings.Contains(refusalLine(err), "allow_identifying_labels")
}

// keepIdentifyingLabels is the result of a rule set's form for that
// refusal: the refusal stays on the form, and a question is asked first, as
// the receiver's form asks before saving such a rule. A label is never
// withheld, so keeping one that names a person is a person's choice, never
// a retry: yes sends the change again with the allow (again, made with the
// question's own id), its command line carrying --allow-identifying-labels;
// no sends nothing. done, when set, handles the answer of the call made
// again, one screen further than the form's own; other messages are left to
// the form.
func keepIdentifyingLabels(c *ctx, f formScreen, msg tea.Msg, again func(c *ctx, owner int) tea.Cmd, done func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool)) (screen, tea.Cmd, bool) {
	if done != nil {
		if s, cmd, ok := done(c, f, msg); ok {
			return s, cmd, true
		}
	}
	fail, ok := msg.(failMsg)
	if !ok || !identifyingRefused(fail.err) {
		return nil, nil, false
	}
	f.busy, f.msg = false, withRequestID(refusalLine(fail.err), fail.err)
	cmd := f.cmd
	if f.cmdOf != nil {
		cmd = f.cmdOf(f)
	}
	q := formScreen{
		base: base{id: c.newID()}, heading: f.heading + ": save anyway", topic: f.topic,
		intro: []string{
			"The server refused it: " + refusalLine(fail.err) + ".",
			"Labels are never withheld: every key that lists the archive reads them, a masked key's too, and so do the logs, events, audit entries and webhooks. Save anyway keeps the labels readable as received, and the audit log names the placeholders.",
		},
		fields: []formField{{label: lblKeepIdentifying, choices: []string{"no", "yes"}}},
		verb:   "go ahead", pop: f.pop + 1, refusal: true, cmd: cmd + " --allow-identifying-labels",
		result: done,
	}
	q.submit = func(c *ctx, q formScreen) (tea.Cmd, error) {
		if q.value(0) != "yes" {
			return back(false, "nothing saved"), nil
		}
		return again(c, q.id), nil
	}
	return f, push(q, nil), true
}

// madeVersionResult is the result of a form that makes a rule set version:
// the version made lands on what comes next (madeVersion), leaving the
// form's screens.
func madeVersionResult(tenant string) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(ruleSetMadeMsg)
		if !ok {
			return nil, nil, false
		}
		return f, madeVersion(c, tenant, m.rs, f.pop), true
	}
}
