// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screen retention opens on: whether retention runs, when
// it next acts, what is due now and a forecast of what comes due, month by
// month, and the keys that lead to the rules, the studies due and the holds.

// retentionSummary is what the retention screen shows: the tenant's retention
// state and, for an admin, the forecast by month of what the rules make due.
type retentionSummary struct {
	status *v1.RetentionStatus
	months []*v1.RetentionDueMonth
	// forecast says why there are no months: the caller may not ask for them,
	// there is no rule yet, or the server did not answer; empty when months
	// hold the forecast.
	forecast string
}

// comingDueWindows are the spans the summary lists the studies coming due in.
var comingDueWindows = []struct {
	key, words string
	days       int
}{{"m", "30 days", 30}, {"o", "90 days", 90}, {"y", "a year", 365}}

// newRetentionSummary makes the screen of a tenant's retention: its state and
// the forecast by month, read together. Its keys open the rules, the studies
// due now and those coming due in 30 days, 90 days or a year, and the holds;
// an admin adds a rule and confirms the clock.
func newRetentionSummary(c *ctx, tenant string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Retention of " + clean(tenant), ref: &retentionSummary{status: &v1.RetentionStatus{}}, loading: true}
	d.panels = func(c *ctx, ref any) []panelSpec {
		s, _ := ref.(*retentionSummary)
		return summaryPanels(c, s)
	}
	d.topic = topicRetention
	d.crumbText = "retention"
	d.cmd = "nopacs retention clock " + clean(tenant)
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return getRetentionSummary(c, id, tenant) }
	acts := []action{
		{key: "r", help: "rules", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newRuleList(c, tenant)
			return push(s, cmd)
		}},
		{key: "n", help: "due now", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newDueList(c, tenant, "")
			return push(s, cmd)
		}},
	}
	for _, w := range comingDueWindows {
		acts = append(acts, action{key: w.key, help: "coming due in " + w.words, group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newComingDueList(c, tenant, "", w.days)
			return push(s, cmd)
		}})
	}
	acts = append(acts, action{key: "h", help: "holds", group: "Open", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		s, cmd := newHoldList(c, tenant)
		return push(s, cmd)
	}},
		action{key: "a", help: "add a rule", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newRuleFlow(c, tenant, nil, false)
		}},
		action{key: "c", help: "confirm clock", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newConfirmClock(c, tenant), nil)
		}})
	d.actions = allowed(c, tenant, acts)
	return d, getRetentionSummary(c, d.id, tenant)
}

// summaryPanels are the panels of the retention screen: the tenant's state,
// and the forecast by month, or why there is none.
func summaryPanels(c *ctx, s *retentionSummary) []panelSpec {
	panels := retentionPanels(c, s.status)
	forecast := panelSpec{title: "Coming due by month", wide: true, lines: func(inner int) []string {
		if s.forecast != "" {
			return wrap(s.forecast, inner)
		}
		return monthLines(c, s.months, inner)
	}}
	return append(panels, forecast)
}

// monthLines draws the studies that come due in each of the next months as a
// bar scaled to the busiest month, with the count and size beside it. The
// server's months are calendar months in UTC and the first starts now; the
// last line says so, and in which zone the other times of the program are.
func monthLines(c *ctx, months []*v1.RetentionDueMonth, inner int) []string {
	var top int64
	for _, m := range months {
		top = max(top, m.GetStudies())
	}
	if top == 0 {
		return wrap("no study comes due in the next 12 months as the rules stand", inner)
	}
	var out []string
	numW := 0
	for _, m := range months {
		numW = max(numW, len(num(m.GetStudies())))
	}
	for _, m := range months {
		full := int(float64(m.GetStudies())/float64(top)*float64(barCells) + 0.5)
		if m.GetStudies() > 0 && full == 0 {
			full = 1
		}
		label := m.GetEndTime().AsTime().Add(-time.Nanosecond).UTC().Format("2006-01")
		line := label + " " + strings.Repeat("█", full) + strings.Repeat("░", barCells-full) + " " +
			strings.Repeat(" ", numW-len(num(m.GetStudies()))) + num(m.GetStudies())
		if m.GetStudies() > 0 {
			line += " studies, " + output.Human(m.GetBytes())
		}
		out = append(out, trunc(line, inner))
	}
	zone, _ := c.now().In(c.loc).Zone()
	return append(out, hangLines("", c.st.faint("months are calendar months in UTC, the first from now; times elsewhere are shown in "+zone), inner)...)
}

// getRetentionSummary reads a tenant's retention state and, for an admin of
// the tenant who has a rule, the forecast: a check of the first rule with its
// own action, which the server answers with what the rules make due now and
// in each of the next months, and saves nothing.
func getRetentionSummary(c *ctx, owner int, tenant string) tea.Cmd {
	cl, admin := c.client, c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention clock", func(ctx context.Context) (*v1.GetStatusResponse, error) {
			return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(tenant)})
		})
		if err != nil {
			return failMsg{err}
		}
		sum := &retentionSummary{}
		for _, t := range res.GetTenants() {
			if t.GetTenant() == tenant && t.GetRetention() != nil {
				sum.status = t.GetRetention()
			}
		}
		if sum.status == nil {
			// A status that holds none is an error and not an empty state: a
			// screen that showed nothing would read as a retention with no rules.
			return failMsg{fault.New(fault.NotFound, "the server answered no retention state for tenant "+clean(tenant))}
		}
		sum.months, sum.forecast = forecastMonths(ctx, cl, tenant, admin)
		return detailMsg{ref: sum}
	})
}

// forecastMonths asks what the rules make due in each coming month. It is a
// check of the first rule with the action it already has, which changes
// nothing; only an admin may ask, and a tenant with no rule has nothing to
// forecast. The second answer says why there is no forecast.
func forecastMonths(ctx context.Context, cl *client.Client, tenant string, admin bool) ([]*v1.RetentionDueMonth, string) {
	if !admin {
		return nil, "the forecast by month needs an admin of the tenant; the lists of studies coming due show the same studies"
	}
	rules, err := client.Call(ctx, cl, "retention rule list", func(ctx context.Context) (*v1.ListRetentionRulesResponse, error) {
		return cl.Retention.ListRetentionRules(ctx, &v1.ListRetentionRulesRequest{Tenant: tenant, PageSize: 1})
	})
	if err != nil {
		return nil, "the forecast could not be made: " + refusalLine(err)
	}
	if len(rules.GetRules()) == 0 {
		return nil, "no rule yet: the forecast starts with the first rule"
	}
	rule := rules.GetRules()[0]
	res, err := client.Call(ctx, cl, "retention rule update", func(ctx context.Context) (*v1.UpdateRetentionRuleResponse, error) {
		return cl.Retention.UpdateRetentionRule(ctx, &v1.UpdateRetentionRuleRequest{Tenant: tenant,
			Rule: &v1.RetentionRule{Name: rule.GetName(), Action: rule.GetAction()}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"action"}}, ValidateOnly: true})
	})
	if err != nil {
		return nil, "the forecast could not be made: " + refusalLine(err)
	}
	return res.GetPreview().GetMonths(), ""
}

// newComingDueList lists the studies due within days from now, those due
// already among them, oldest due first: a forecast from the rules and the
// catalog as they stand. rule limits it to one rule when given.
func newComingDueList(c *ctx, tenant, rule string, days int) (screen, tea.Cmd) {
	return newDueListOf(c, tenant, rule, days)
}

// dueBefore is the time the studies coming due within days of now are asked
// for: the server compares it as an instant, so the span is counted in UTC days.
func dueBefore(now time.Time, days int) *timestamppb.Timestamp {
	return timestamppb.New(now.UTC().AddDate(0, 0, days))
}

// newClockList makes the list of every tenant's retention state, from the
// status of the installation: which tenants are paused for a clock jump and why,
// how many studies are due, and when the last daily pass ran. enter opens one
// tenant's state, and c confirms the time for every paused tenant at once; a
// per-tenant screen alone cannot say that one tenant of many is paused.
func newClockList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicClocks, "Retention clocks", []column{{"TENANT", 6, 40}, {"RETENTION", 7, 60}, {"RULES", 5, 6}, {"DUE", 3, 8}, {"LAST PASS", 9, 19}},
		"no tenant yet")
	l.live = true
	l.crumbText = "retention clocks"
	l.cmd = "nopacs retention clock <tenant>     (one tenant at a time; --confirm TIME --reason TEXT)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return clocksPage(c, l.id, l.gen, token) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		t, _ := r.ref.(*v1.TenantStatus)
		s, cmd := newRetentionSummary(c, t.GetTenant())
		return push(s, cmd)
	}
	l.actions = []action{{key: "c", help: "confirm clock of every paused tenant", do: func(c *ctx, s screen, _ any) tea.Cmd {
		var paused []string
		more := false
		if l, ok := s.(listScreen); ok {
			more = l.next != ""
			for _, r := range l.rows {
				if t, ok := r.ref.(*v1.TenantStatus); ok && t.GetRetention().GetPaused() {
					paused = append(paused, t.GetTenant())
				}
			}
		}
		return push(newConfirmClockAll(c, paused, more), nil)
	}}}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newConfirmClock asks for the time the person read from a clock they trust,
// typed in, never filled from the server, and a reason, to resume one tenant.
func newConfirmClock(c *ctx, tenant string) screen {
	return newConfirmClockOf(c, tenantScope(tenant), "Confirm the time for "+clean(tenant), []string{
		"Retention paused because the clock moved on by more than retention.max-clock-step since the last check: it jumped, or the server was off that long. Read the time from a clock you trust and type it with its offset.",
		"The server takes its own clock as right from then, and refuses a time more than five minutes from its own.",
	})
}

// newConfirmClockAll is the same confirmation for the installation: it resumes
// every tenant whose retention is paused for a clock jump, and the answer names
// those the server refused, which stay paused. It is an admin of the
// installation's. paused are the tenants the list holds as paused, and more says
// the list has pages not read: the request names none, so the form says which
// tenants the person has seen and that the server decides the rest.
func newConfirmClockAll(c *ctx, paused []string, more bool) screen {
	return newConfirmClockOf(c, installationScope(), "Confirm the time for every paused tenant", []string{
		"Retention pauses by itself in each tenant when the server's clock jumps. Read the time from a clock you trust and type it with its offset.",
		"Every tenant paused resumes; one the server refuses stays paused and is named. A time more than five minutes from the server's own is refused.",
		pausedTenantsLine(paused, more),
		"The server resumes every tenant paused when it handles the request.",
	})
}

// maxNamedPaused is how many paused tenants the confirmation names before it
// says how many more.
const maxNamedPaused = 10

// pausedTenantsLine says which tenants the screen holds as paused: the request
// names none, so what the server resumes may be more or fewer than these.
func pausedTenantsLine(paused []string, more bool) string {
	var b strings.Builder
	if len(paused) == 0 {
		b.WriteString("No tenant is paused on the screen you came from.")
	} else {
		shown := paused
		if len(shown) > maxNamedPaused {
			shown = shown[:maxNamedPaused]
		}
		b.WriteString("Paused on the screen you came from (" + itoa(int64(len(paused))) + "): ")
		for i, t := range shown {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(clean(t))
		}
		if len(paused) > len(shown) {
			b.WriteString(" and " + itoa(int64(len(paused)-len(shown))) + " more")
		}
		b.WriteString(".")
	}
	if more {
		b.WriteString(" Not every page is read yet.")
	}
	return b.String()
}

// newConfirmClockOf asks for the time and the reason of a confirmation for a
// scope.
func newConfirmClockOf(c *ctx, scope *v1.Scope, heading string, intro []string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro:   intro,
		fields:  []formField{{label: "The time you read", hint: "2026-11-26T09:30:00+03:00"}, {label: "Reason", hint: "why that clock is right"}},
		verb:    "confirm",
		pop:     1,
		topic:   topicClocks,
	}
	f.cmdOf = func(f formScreen) string {
		target := "TENANT"
		if t := scope.GetTenant(); t != "" {
			target = clean(t)
		}
		return "nopacs retention clock " + target + " --confirm " + orWords(f.valueOf("The time you read"), "TIME") + " --reason TEXT"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		t, err := time.Parse(time.RFC3339, f.value(0))
		if err != nil {
			return nil, fault.New(fault.Invalid, "type a time with its offset, such as 2026-11-26T09:30:00+03:00")
		}
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the time is right")
		}
		return confirmClock(c, f.id, scope, t, f.value(1)), nil
	}
	return f
}
