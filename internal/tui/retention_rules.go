// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's retention rules: the list, and
// one rule with its keys; the steps that add or change one are in
// retention_flow.go and its check and removal in retention_check.go.

// newRuleList makes the list of a tenant's retention rules. Its keys add,
// change and remove a rule and list the studies due under it; enter opens one.
func newRuleList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicRetention, "Retention rules of "+clean(tenant), []column{{"NAME", 8, 40}, {"MATCHES", 8, 40}, {"KEEP", 4, 10}, {"DUE AFTER", 5, 12}, {"ACTION", 6, 8}, {"DUE NOW", 4, 8}},
		"no rule yet; a: add one")
	l.crumbText = "rules"
	l.cmd = "nopacs retention rule list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return rulesPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rule, _ := r.ref.(*v1.RetentionRule)
		s, cmd := newRuleScreen(c, tenant, rule)
		return push(s, cmd)
	}
	l.actions = []action{
		{key: "n", help: "due now under the rule", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rule, _ := ref.(*v1.RetentionRule)
			s, cmd := newDueList(c, tenant, rule.GetName())
			return push(s, cmd)
		}},
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = append(l.actions,
			action{key: "a", help: "add a rule", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newRuleFlow(c, tenant, nil, false) }},
			action{key: "e", help: "change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rule, _ := ref.(*v1.RetentionRule)
				return newRuleFlow(c, tenant, rule, false)
			}},
			action{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rule, _ := ref.(*v1.RetentionRule)
				s, cmd := newRemoveRule(c, tenant, rule.GetName(), 0)
				return push(s, cmd)
			}},
			action{key: "x", help: "dispose all due under this rule", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rule, _ := ref.(*v1.RetentionRule)
				return push(newDisposeReason(c, tenant, rule.GetName(), nil), nil)
			}})
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newRuleScreen shows one rule and reads it again, so a change made from it
// carries the etag the rule has now. Its keys list the studies due under it
// and coming due, and an admin changes it, removes it or disposes of what is
// due under it.
func newRuleScreen(c *ctx, tenant string, rule *v1.RetentionRule) (screen, tea.Cmd) {
	name := rule.GetName()
	d := detailScreen{base: base{c.newID()}, heading: "Rule " + clean(name), ref: rule, topic: topicRetention, crumbText: "rule " + clean(name),
		cmd: "nopacs retention rule show " + clean(tenant) + " " + clean(name), loading: true,
		panels: func(c *ctx, ref any) []panelSpec {
			r, _ := ref.(*v1.RetentionRule)
			return rulePanels(c, r)
		}}
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return getRule(c, id, tenant, name) }
	acts := []action{
		{key: "n", help: "due now under the rule", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newDueList(c, tenant, name)
			return push(s, cmd)
		}},
	}
	for _, w := range comingDueWindows {
		acts = append(acts, action{key: w.key, help: "coming due in " + w.words, group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newComingDueList(c, tenant, name, w.days)
			return push(s, cmd)
		}})
	}
	acts = append(acts,
		action{key: "e", help: "change", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, self screen, ref any) tea.Cmd {
			r, _ := ref.(*v1.RetentionRule)
			return newRuleFlow(c, tenant, r, true)
		}},
		action{key: "d", help: "remove", group: "Remove", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newRemoveRule(c, tenant, name, 1)
			return push(s, cmd)
		}},
		action{key: "x", help: "dispose all due under this rule", group: "Remove", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDisposeReason(c, tenant, name, nil), nil)
		}})
	d.actions = allowed(c, tenant, acts)
	return d, d.refetch(c, d.id, rule)
}

// periodField reads a period typed in a form: empty or "none" for none.
func periodField(label, s string) (*v1.RetentionPeriod, error) {
	if s == "" || strings.EqualFold(s, "none") {
		return nil, nil
	}
	p, err := output.ParseRetentionPeriod(s)
	if err != nil {
		return nil, fault.New(fault.Invalid, label+" is not a period: "+err.Error())
	}
	return p, nil
}

// periodText writes a period as a form field holds it: empty for none.
func periodText(p *v1.RetentionPeriod) string {
	if p == nil {
		return ""
	}
	if s := output.RetentionPeriod(p); s != "-" {
		return strings.ReplaceAll(s, " ", "")
	}
	return "0d"
}

// periodShorter says a is shorter than b, years first.
func periodShorter(a, b *v1.RetentionPeriod) bool {
	if a.GetYears() != b.GetYears() {
		return a.GetYears() < b.GetYears()
	}
	return a.GetDays() < b.GetDays()
}

// The labels of the rule steps' fields.
const (
	lblRuleName     = "Name"
	lblRuleMatches  = "Matches"
	lblRuleReceiver = "Receiver"
	lblRuleRoute    = "Route"
	lblRuleStorage  = "Storage"
	lblRuleKeep     = "Keep at least"
	lblRuleDue      = "Due after"
	lblRuleAction   = "Action"
)

// What a rule can match, as the first step offers it.
var ruleMatches = []string{"every study", "a receiver", "a route of a receiver", "a primary storage"}
