// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newCoverage makes the screen of a tenant's coverage report: the elements
// archived files held that no rule of their profile named, with how many
// instances held each, and never a value. The line under the table says when
// the report was made and whether it is partial. r builds it again as a job and
// asks first; the list refreshes itself, so the new report appears when the job
// ends.
func newCoverage(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCoverage, "De-identification coverage of "+clean(tenant), []column{{"TAG", 9, 24}, {"VR", 2, 4}, {"PRIVATE CREATOR", 8, 40}, {"INSTANCES", 9, 10}, {"OCCURRENCES", 11, 12}},
		"no coverage report yet; tab, then refresh, builds one")
	l.live = true
	l.crumbText = "coverage"
	l.cmd = "nopacs deid coverage " + clean(tenant) + "     (--refresh builds a new report)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return coveragePage(c, l.id, l.gen, token, tenant) }
	l.paneRows = 7
	l.pane = func(*ctx, listScreen, *row) []string { return nil }
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(coveragePageMsg)
		if !ok {
			return l, nil, false
		}
		if m.first {
			text := coverageSummary(c, m)
			ps := coveragePairs(c, m)
			// The report's summary stands under the table whichever element is
			// selected: it is about the report, not the row.
			l.pane = func(c *ctx, l listScreen, _ *row) []string { return paneCard(c, l.paneRoom(c), "report", ps) }
			l.empty = text
			if m.report != nil {
				l.empty = text + "; no element lacks a rule"
			}
		}
		next, cmd := l.page(c, m.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		l.actions = []action{{key: "r", help: "refresh", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newRefreshCoverage(c, tenant), nil)
		}}}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newRefreshCoverage asks before the report is built again: the job reads the
// metadata of every series once, which is work the server does for a while.
func newRefreshCoverage(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Build the coverage report of " + clean(tenant),
		intro: []string{
			"This queues a job that reads the metadata file of every series once and builds the report again.",
			"Nothing is read from an instance's file and no value is kept. The report before it stands until the job ends.",
		},
		fields:  []formField{{label: "Build the report", choices: []string{"no", "yes"}}},
		verb:    "build",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to build the report")
		}
		return refreshCoverage(c, f.id, tenant), nil
	}
	return f
}
