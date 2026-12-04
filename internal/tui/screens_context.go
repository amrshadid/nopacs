// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/fault"
)

// newContextList makes the list of the command line's contexts, the ways it
// knows to reach an installation, with the one in use and the file's default
// marked. enter opens the switch to the one under the cursor, which asks first.
// It lists only what the file holds: the path of a key file is not shown and a
// key never is. It asks no server anything until c is pressed; then each
// server is asked whether it serves, without a key, and then who the key is,
// and the STATE column shows up, not serving, down or key refused, with the
// reason on the line under the table for the context under the cursor.
func newContextList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicContexts, "Contexts", []column{{"NAME", 6, 40}, {"SERVER", 10, 60}, {"TENANT", 6, 40}, {"STATE", 5, 11}, {"NOTE", 4, 22}},
		"no context saved; \"nopacs context add\" saves one")
	l.cmd = "nopacs context list"
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		checked, _ := l.params.(bool)
		return contextsPage(c, l.id, l.gen, checked)
	}
	l.note = func(r row) string {
		if e, _ := r.ref.(contextEntry); e.found != nil && e.found.Reason != "" {
			return e.found.State.Text() + ": " + clean(e.found.Reason)
		}
		return "enter: switch to this context without leaving the program; c: ask every server whether it is up; the file is read-only here"
	}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		switch msg := msg.(type) {
		case contextsCheckMsg:
			l.params = true
			nl, cmd := l.start(c)
			return nl, cmd, true
		case pageMsg:
			// The check is asked for once: the page that carries its answers
			// ends the request, so a later reload (ctrl+r, coming back from
			// another screen) reads the file again and dials nothing until c
			// is pressed again.
			if checked, _ := l.params.(bool); checked && msg.gen == l.gen {
				l.params = false
				s, cmd := l.page(c, msg)
				nl, _ := s.(listScreen)
				return nl, cmd, true
			}
		}
		return l, nil, false
	}
	l.actions = []action{{key: "c", help: "check servers", do: func(_ *ctx, self screen, _ any) tea.Cmd {
		cur, _ := self.(listScreen)
		return func() tea.Msg { return deliverMsg{to: cur.id, msg: contextsCheckMsg{}} }
	}}}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		e, _ := r.ref.(contextEntry)
		return push(newSwitchContext(c, e), nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSwitchContext asks before the program reconnects. A switch closes every
// screen opened over the server in use, so that none shows what another
// server's key may not see, and brings back the menu for the new key.
func newSwitchContext(c *ctx, e contextEntry) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Switch to context " + clean(e.name),
		intro: []string{
			"The program reconnects to " + clean(e.server) + " with the key in this context's key file, and asks who the key is before it changes anything.",
			"Every screen opened now is closed and the menu comes back, built from what the new key may do. A server that does not answer leaves the program as it is.",
		},
		fields:  []formField{{label: "Switch", choices: []string{"no", "yes"}}},
		verb:    "switch",
		refusal: true,
	}
	if e.inUse {
		f.intro = append([]string{"This is the context in use now."}, f.intro...)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to switch")
		}
		return switchContext(c, f.id, e.name, e.saved), nil
	}
	return f
}
