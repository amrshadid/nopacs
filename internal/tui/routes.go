// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// newRouteList makes the list of a receiver's routes, in the order the
// receiver tries them.
func newRouteList(c *ctx, tenant, receiver string) (screen, tea.Cmd) {
	l := newList(c, topicRoutes, "Routes of "+clean(receiver), []column{{"#", 1, 3}, {"ROUTE", 8, 40}, {"WHEN", 8, 20}, {"STORAGE", 7, 40}, {"PROFILE", 7, 40}},
		"no route: every study goes to the receiver's storage. Rules are made under versions: tab, then rule sets, opens them")
	l.crumbText = "routes"
	l.cmd = "nopacs route list " + shellArg(tenant) + " " + shellArg(receiver)
	l.actions = append(l.actions, action{key: "v", help: "rule sets: where the rules are made", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		s, cmd := newRuleSetList(c, tenant, receiver)
		return push(s, cmd)
	}})
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return routesPage(c, l.id, l.gen, tenant, receiver) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rt, _ := r.ref.(*v1.ArchiveRule)
		d := detailScreen{base: base{c.newID()}, heading: "Route " + clean(rt.GetName()), ref: rt, topic: topicRoutes, panels: func(c *ctx, ref any) []panelSpec {
			rt, _ := ref.(*v1.ArchiveRule)
			profile := "the receiver's own"
			if p := rt.GetProfile(); p != nil {
				profile = p.GetName() + "@" + strconv.Itoa(int(p.GetVersion()))
			}
			return []panelSpec{
				rowsPanel(c, "When", []pair{{"When", orWords(rt.GetWhen(), "every study")}}),
				rowsPanel(c, "Then", []pair{{"Storage", orWords(rt.GetStorage(), "the receiver's own")}, {"Profile", profile}}),
			}
		}}
		return push(d, nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}
