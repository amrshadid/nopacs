// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strconv"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the discard rules of the rule set editor: the form of one,
// which says which files are dropped as they arrive and why.

// lblDiscardReason is the label of the reason's field.
const lblDiscardReason = "Reason"

// maxDiscardReason is the longest reason the server takes, in characters.
const maxDiscardReason = 256

// discardRuleMsg is a rule from the discard rule form, as ruleSetRuleMsg is
// one from the archive rule's.
type discardRuleMsg struct {
	at   int
	add  bool
	rule *v1.DiscardRule
}

// discardLine is one discard rule in a line: its name, its condition and its
// reason.
func discardLine(d *v1.DiscardRule) string {
	return clean(whenOr(d.GetName(), "(no name)")) + "  drops a file when " + clean(d.GetWhen()) + "  because " + clean(d.GetReason())
}

// putDiscard puts the form's rule in the working copy.
func (e ruleSetEditor) putDiscard(m discardRuleMsg) ruleSetEditor {
	next := e.clone()
	switch {
	case m.add:
		at := min(max(m.at, 0), len(next.DiscardRules))
		next.DiscardRules = slices.Insert(next.DiscardRules, at, m.rule)
		e.cursor = at
	case m.at >= 0 && m.at < len(next.DiscardRules):
		next.DiscardRules[m.at] = m.rule
	}
	return e.apply(next, "")
}

// newDiscardRuleForm asks for one discard rule: a new one put at position at,
// or the rule prev at position at changed. The rule goes back to the editor.
func newDiscardRuleForm(c *ctx, e ruleSetEditor, prev *v1.DiscardRule, at int, add bool) (screen, tea.Cmd) {
	heading, name := "Change discard rule "+strconv.Itoa(at+1)+" of "+clean(e.receiver), prev.GetName()
	match := matchWritten
	if add {
		heading, match = "Add a discard rule to "+clean(e.receiver), matchAField
		name = "drop-" + strconv.Itoa(len(e.doc.GetDiscardRules())+1)
		for ruleNameOK(name, e.doc, -1) != nil && len(name) < 60 {
			name += "x"
		}
	}
	fields := []formField{filled(lblArchName, "1 to 63 of a-z, 0-9 and -, starting with a letter; unique in the version; it names the rule in the counts and the audit log", name)}
	fields = append(fields, matchFields([]string{matchAField, matchWritten}, match, prev.GetWhen(),
		"a field is read from the file's header; written out is a condition in the language a search uses. There is no match for every file",
		"such as ImageType[2] == \"LOCALIZER\"")...)
	fields = append(fields, filled(lblDiscardReason, "why such files are not kept, one line; repeated in the audit log and in events, so never a value of a file", prev.GetReason()))
	f := formScreen{base: base{c.newID()}, heading: heading, topic: topicRuleSets, verb: "keep it", refusal: true,
		intro: []string{
			"One discard rule: each file that arrives is judged by itself, and one its match holds for is dropped. It is not archived, not held, and cannot be had back; only how many were dropped is kept.",
			"Say what is to be dropped, not what is to be kept: \"is absent\" and a condition with \"not\" also hold for a file that simply lacks the field. A file the rule cannot be judged over is kept.",
			"The rule goes into the working copy; nothing is stored yet, and the version is tried on the latest studies before it runs.",
		},
		fields: fields,
		cmd:    "nopacs route create " + clean(e.tenant) + " " + clean(e.receiver) + " FILE",
	}
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		skip := at
		if add {
			skip = -1
		}
		name := f.valueOf(lblArchName)
		if err := ruleNameOK(name, e.doc, skip); err != nil {
			return nil, err
		}
		when, err := conditionOf(f)
		if err != nil {
			return nil, err
		}
		reason := f.valueOf(lblDiscardReason)
		if n := utf8.RuneCountInString(reason); n == 0 || n > maxDiscardReason {
			return nil, fault.New(fault.Invalid, "say why such files are not kept, in at most "+strconv.Itoa(maxDiscardReason)+" characters")
		}
		m := discardRuleMsg{at: at, add: add, rule: &v1.DiscardRule{Name: name, When: when, Reason: reason}}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: e.id, msg: m} }}
		}, nil
	}
	return f.startReads(c)
}
