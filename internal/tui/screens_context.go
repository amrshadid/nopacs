// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/contexts"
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
	l := newList(c, topicContexts, "Contexts", []column{{"NAME", 6, 40}, {"SERVER", 10, 60}, {"TENANT", 6, 40}, {"STATE", 5, 20}, {"NOTE", 4, 22}},
		"no context saved; add one with tab, then add a context (or nopacs context add)")
	l.cmd = "nopacs context list"
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		checked, _ := l.params.(bool)
		return contextsPage(c, l.id, l.gen, checked)
	}
	l.note = func(r row) string {
		e, _ := r.ref.(contextEntry)
		if e.saved.Pending {
			return waitingNote(e.name)
		}
		if e.found != nil && e.found.Reason != "" {
			return e.found.State.Text() + ": " + clean(e.found.Reason)
		}
		if e.found == nil {
			// The screen sends no key to any server until it is asked to,
			// so a state is unknown until then; say how to learn it.
			return "STATE not checked: no server has been asked yet; tab, then check servers asks every one whether it is up and who its key is. enter switches to this context; tab, then make default saves it as the default"
		}
		return "enter: switch to this context without leaving the program; tab, then make default, add, remove or check servers"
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
	l.actions = []action{
		{key: "a", help: "add a context: a server and a key file, checked before it is saved", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newConnectForm(c, false), nil)
		}},
		{key: "d", help: "remove the context under the cursor from the file; its key file stays", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			e, _ := ref.(contextEntry)
			return push(newRemoveContext(c, e), nil)
		}},
		{key: "r", help: "renew your own key: the key this program uses makes its successor, saved to a file", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			if c.client == nil {
				return say("no key is in use yet: switch to a context that works first")
			}
			return push(newRenewOwnKey(c), nil)
		}},
		{key: "m", help: "make default: make the context under the cursor the default: the one every command and the next start of the program use when none is named (as nopacs context use)", needsRow: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
			e, _ := ref.(contextEntry)
			if e.saved.Pending {
				return push(waitingRefusal(c, e.name), nil)
			}
			return makeDefaultContext(c, self.sid(), e)
		}},
		{key: "c", help: "check servers", do: func(_ *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			return func() tea.Msg { return deliverMsg{to: cur.id, msg: contextsCheckMsg{}} }
		}},
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		e, _ := r.ref.(contextEntry)
		if e.saved.Pending {
			return push(waitingRefusal(c, e.name), nil)
		}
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

// newRemoveContext asks for the context's name before it is removed from the
// file. Only the entry goes: the key file it names is never touched, and the
// program stays connected when the context is the one in use.
func newRemoveContext(c *ctx, e contextEntry) screen {
	intro := []string{
		"This removes the context " + clean(e.name) + " (" + clean(e.server) + ") from the file of contexts, and nothing else. The key file it names is not touched, and no server is told.",
		"To undo: add it again (a on the Contexts screen, or nopacs context add " + clean(e.name) + " --server " + clean(e.server) + " --key-file PATH).",
	}
	if e.inUse {
		intro = append([]string{"This is the context in use now: the program stays connected to it until it ends or you switch; only the saved entry goes."}, intro...)
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Remove context " + clean(e.name),
		intro:    intro,
		fields:   []formField{{label: lblTypeName, hint: e.name}},
		want:     e.name,
		confirms: true,
		verb:     "remove",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs context remove " + clean(e.name),
		topic:    topicContexts,
	}
	getenv := c.getenv
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(context.Context) tea.Msg {
			loc, err := contexts.Locate(getenv)
			if err != nil {
				return failMsg{err}
			}
			file, err := contexts.Load(loc)
			if err != nil {
				return failMsg{err}
			}
			cx, ok := file.Contexts[e.name]
			if !ok {
				return failMsg{fault.New(fault.NotFound, "there is no context "+clean(e.name)+" in "+loc.Path)}
			}
			if cx != e.saved {
				// The person confirmed the entry the list showed.
				return actionDoneMsg{note: "context " + clean(e.name) + " changed in the file since the list was made; nothing was removed, choose again"}
			}
			file.Remove(e.name)
			if err := file.Save(loc); err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "context " + clean(e.name) + " removed from " + clean(loc.Path) + "; its key file was not touched"}
		}), nil
	}
	return f
}

// makeDefaultContext saves the context of e as the file's current one, as
// "nopacs context use" does, so commands and the next start of the program
// use it when none is named. The program itself stays connected where it
// is: switching is enter's, and a default changes nothing already running.
func makeDefaultContext(c *ctx, owner int, e contextEntry) tea.Cmd {
	getenv := c.getenv
	return c.call(owner, func(context.Context) tea.Msg {
		loc, err := contexts.Locate(getenv)
		if err != nil {
			return failMsg{err}
		}
		file, err := contexts.Load(loc)
		if err != nil {
			return failMsg{err}
		}
		cx, ok := file.Contexts[e.name]
		if !ok {
			return failMsg{fault.New(fault.NotFound, "there is no context "+clean(e.name)+" in "+loc.Path)}
		}
		if cx.Pending {
			return failMsg{fault.New(fault.Precondition, waitingText(e.name))}
		}
		if file.Current == e.name {
			return actionDoneMsg{note: "context " + clean(e.name) + " is the default already"}
		}
		file.Current = e.name
		if err := file.Save(loc); err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "context " + clean(e.name) + " is now the default: commands and the next start of the program use it when none is named (nopacs context use " + clean(e.name) + ")"}
	})
}
