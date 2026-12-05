// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/fault"
)

// newCreateRuleSetForm asks for the file of a new rule set version, as
// "route create" takes it: the API's RuleSet as JSON, which "route export"
// writes. The version is made as the next one; with activate the receiver runs
// it at once, in the same change, and a refusal (a storage, sender or profile
// version the tenant lacks, or a profile version not tried) is shown on the
// form with nothing stored. Forcing past the missing trial needs a reason, which
// the server audits.
func newCreateRuleSetForm(c *ctx, tenant, receiver string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Make a rule set version for " + clean(receiver),
		intro: []string{
			"The file is the API's RuleSet as JSON: archiveRules, quarantineUnmatched, forwardRules and comment, as \"nopacs route export\" writes one. It is read when you say go.",
			"The version is the receiver's next. Without activate it only exists; with activate the receiver runs it for receptions identified from then on, and a study already made keeps where it went.",
		},
		fields: []formField{
			{label: "File", hint: "the path of the rule set's JSON file on this machine, up to 4 MiB"},
			{label: "Comment", hint: "optional: why the version is made; replaces the file's own comment; type \"\" (two quotes) to send none"},
			{label: "Activate", choices: []string{"no", "yes"}},
			{label: "Force", choices: []string{"no", "yes"}, hint: "yes: activate although a profile version was not tried over the receiver's last receptions"},
			{label: "Force reason", hint: "only with force: why, kept in the audit log"},
		},
		verb:    "make",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "give the path of the rule set's file")
		}
		activate, force := f.value(2) == "yes", f.value(3) == "yes"
		if err := forceChoice(activate, force, f.value(4)); err != nil {
			return nil, err
		}
		var comment *string
		switch v := f.value(1); v {
		case "":
		case clearComment:
			// An explicit empty comment, as --comment "" is: it replaces the
			// file's own.
			empty := ""
			comment = &empty
		default:
			comment = &v
		}
		return createRuleSet(c, f.id, tenant, receiver, f.value(0), comment, activate, force, f.value(4)), nil
	}
	return f
}

// clearComment is what the comment field holds to send an empty comment: the
// field's empty value leaves the file's own comment as it is.
const clearComment = `""`

// forceChoice checks what the contract asks of a forced activation: it is for
// an activation, a reason is given with it, and none without it.
func forceChoice(activate, force bool, reason string) error {
	switch {
	case force && !activate:
		return fault.New(fault.Invalid, "force is for an activation: choose activate yes, or force no")
	case force && reason == "":
		return fault.New(fault.Invalid, "say why the activation is forced")
	case !force && reason != "":
		return fault.New(fault.Invalid, "a force reason goes with force yes; clear it or choose force yes")
	}
	return nil
}

// newForceActivateForm asks for the version's number to be typed and for the
// reason, then makes the receiver run it although a profile version one of its
// archive rules names was not tried over the receiver's last receptions, or its
// trial held files. The reason is audited. Every other check of an activation
// still holds, and the server says which refused.
func newForceActivateForm(c *ctx, tenant, receiver string, version int32) screen {
	word := strconv.Itoa(int(version))
	f := formScreen{
		base:    base{c.newID()},
		heading: "Force rule set " + word + " on " + clean(receiver),
		intro: []string{
			"The receiver runs this version although an archive rule names a profile version that was not tried over its last receptions, or whose trial read no file or found files it would hold.",
			"Files that profile cannot archive are then held in quarantine as they arrive. The reason is kept in the audit log.",
		},
		fields:   []formField{{label: "Type the version", hint: word}, {label: "Reason", hint: "why the activation is forced"}},
		want:     word,
		confirms: true,
		verb:     "force",
		pop:      1,
		refusal:  true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the activation is forced")
		}
		return activateRuleSet(c, f.id, tenant, receiver, version, true, f.value(1)), nil
	}
	return f
}
