// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newCreateRuleSetForm asks for the file of a new rule set version, as
// "route create" takes it: the API's RuleSet as JSON, which "route export"
// writes. The version is made as the receiver's next and is never running: the
// next screen says so and offers to try it on the latest studies, which is the
// way to running it. A refusal (a storage, sender or profile version the tenant
// lacks) is shown on the form with nothing stored.
func newCreateRuleSetForm(c *ctx, tenant, receiver string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Make a rule set version for " + clean(receiver) + " from a file",
		intro: []string{
			"The file is the API's RuleSet as JSON: discardRules, archiveRules, quarantineUnmatched, forwardRules and comment, as \"nopacs route export\" writes one. It is read when you say go.",
			"The version is the receiver's next and is not running: the receiver keeps the rules it runs now. The next screen offers to try it on the latest studies, and running it is chosen from that result.",
		},
		fields: []formField{
			{label: "File", hint: "the path of the rule set's JSON file on this machine, up to 4 MiB"},
			{label: "Comment", hint: "optional: why the version is made; replaces the file's own comment; type \"\" (two quotes) to send none"},
		},
		verb:    "make",
		pop:     1,
		refusal: true,
		cmd:     "nopacs route create " + clean(tenant) + " " + clean(receiver) + " FILE",
	}
	// sent holds the rules of the last read of the file, so a yes to the
	// question on identifying labels sends what the person was asked about.
	sent := new(*v1.RuleSet)
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "give the path of the rule set's file")
		}
		*sent = nil
		return createRuleSet(c, f.id, tenant, receiver, f.value(0), ruleSetComment(f.value(1)), sent), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		return keepIdentifyingLabels(c, f, msg, func(c *ctx, owner int) tea.Cmd {
			if *sent == nil {
				return func() tea.Msg {
					return failMsg{fault.New(fault.Invalid, "the rule set's file was not read; make it again")}
				}
			}
			return makeRuleSet(c, owner, tenant, receiver, *sent, true)
		}, madeVersionResult(tenant))
	}
	return f
}

// ruleSetComment is the comment a version is made with from what the
// comment field holds: nil leaves the file's own, and clearComment sends an
// explicit empty one, as --comment "" does, replacing it.
func ruleSetComment(v string) *string {
	switch v {
	case "":
		return nil
	case clearComment:
		empty := ""
		return &empty
	}
	return &v
}

// clearComment is what the comment field holds to send an empty comment: the
// field's empty value leaves the file's own comment as it is.
const clearComment = `""`

// madeVersion leaves the n screens a version was made on and lands on what
// comes next: the version, said not to be running, with the way to try it.
func madeVersion(c *ctx, tenant string, rs *v1.RuleSet, n int) tea.Cmd {
	note := "rule set version " + strconv.Itoa(int(rs.GetVersion())) + " made for receiver " + rs.GetReceiver() + ", not running yet"
	next := newRuleSetMade(c, tenant, rs)
	return func() tea.Msg { return backMsg{n: n, reload: true, note: note, then: push(next, nil)} }
}

// newRuleSetMade is the screen a made version lands on: it says the version is
// stored and not running, and offers to try it on the receiver's latest studies.
// The result of that try is where running it is chosen, so a version is never
// run before its effect on real studies has been seen.
func newRuleSetMade(c *ctx, tenant string, rs *v1.RuleSet) screen {
	receiver, version := rs.GetReceiver(), rs.GetVersion()
	d := detailScreen{base: base{c.newID()}, heading: "Rule set " + clean(receiver) + "@" + strconv.Itoa(int(version)) + " is made, not running", ref: rs, topic: topicRuleSets,
		cmd: "nopacs route dry-run " + clean(tenant) + " " + clean(receiver) + " --version " + strconv.Itoa(int(version))}
	d.panels = func(c *ctx, ref any) []panelSpec {
		next := rowsPanel(c, "What next", []pair{
			{"Now", "stored; the receiver keeps running the rules it runs now"},
			{"Next", "try it on the latest studies: each is shown beside where it went and where this version would send it"},
			{"Then", "the result offers to run it, with the receiver's name typed to confirm"},
			{"Not now", "esc leaves it not running; the rule set list runs it later"},
		})
		next.wide = true
		return append([]panelSpec{next}, ruleSetPanels(c, ref)...)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		d.actions = []action{{key: "t", help: "try it on the latest studies", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDryRunForm(c, tenant, receiver, version, 1), nil)
		}}}
	}
	return d
}

// newForceActivateForm asks for the receiver's name to be typed and for the
// reason, then makes the receiver run the version although a profile version one
// of its archive rules names was not tried over the receiver's last receptions,
// or its trial held files. The reason is audited. Every other check of an
// activation still holds, and the server says which refused. pop is how many
// screens to leave when it is done.
func newForceActivateForm(c *ctx, tenant, receiver string, version int32, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Force rule set " + strconv.Itoa(int(version)) + " on " + clean(receiver),
		intro: []string{
			"The receiver runs this version although an archive rule names a profile version that was not tried over its last receptions, or whose trial read no file or found files it would hold.",
			"Files that profile cannot archive are then held in quarantine as they arrive. The reason is kept in the audit log. To undo, activate the earlier version again.",
		},
		fields:   []formField{{label: lblTypeName, hint: clean(receiver)}, {label: "Reason", hint: "why the activation is forced"}},
		want:     receiver,
		confirms: true,
		verb:     "force",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs route activate " + clean(tenant) + " " + clean(receiver) + " " + strconv.Itoa(int(version)) + " --force --force-reason TEXT",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the activation is forced")
		}
		return activateRuleSet(c, f.id, tenant, receiver, version, true, f.value(1), false), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		return keepIdentifyingLabels(c, f, msg, func(c *ctx, owner int) tea.Cmd {
			return activateRuleSet(c, owner, tenant, receiver, version, true, f.value(1), true)
		}, nil)
	}
	return f
}
