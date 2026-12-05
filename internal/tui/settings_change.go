// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is how a setting is changed and put back: the summary shown before
// a value is set, the calls, and the record of the value a scope held before,
// which the settings screen offers as its undo.

// settingWas is what a scope held for a setting before a change: the value of
// its own, or that it held none (the value above it applied). A secret's value
// is never kept: nothing here can put it back.
type settingWas struct {
	name   string
	scope  *v1.Scope
	had    bool
	value  string
	secret bool
}

// ownValue is the value a scope holds of its own for a setting definition, as
// the definition was read.
func ownValue(d *v1.SettingDefinition, scope *v1.Scope) settingWas {
	was := settingWas{name: d.GetName(), scope: scope, secret: d.GetSecret()}
	if scope.GetTenant() != "" {
		was.had, was.value = d.GetTenantValueSet(), d.GetTenantValue()
	} else {
		was.had, was.value = d.GetInstallationValueSet(), d.GetInstallationValue()
	}
	if was.secret {
		was.value = ""
	}
	return was
}

// settingChangedMsg is the answer of a change of a setting: its note, and the
// record that puts it back. cleared says the change was the undo, so nothing
// is left to put back.
type settingChangedMsg struct {
	was     settingWas
	note    string
	cleared bool
}

// undoWords says how a change of a setting is put back, for a note.
func (w settingWas) undoWords() string {
	where := ""
	if t := w.scope.GetTenant(); t != "" {
		where = " --tenant " + clean(t)
	}
	switch {
	case w.secret:
		return "cannot be undone here: a secret's earlier value is never shown"
	case w.had:
		return "nopacs setting set " + clean(w.name) + " " + shellArg(w.value) + where
	}
	return "nopacs setting unset " + clean(w.name) + where
}

// setSetting sets a setting on a scope; was is what the scope held before.
func setSetting(c *ctx, owner int, was settingWas, value string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "setting set", func(ctx context.Context) (*v1.SetSettingResponse, error) {
			return cl.Settings.SetSetting(ctx, &v1.SetSettingRequest{Setting: &v1.Setting{Name: was.name, Scope: was.scope, Value: value}})
		})
		return answer(res, err, func(r *v1.SetSettingResponse) tea.Msg {
			return settingChangedMsg{was: was, note: "set " + r.GetSetting().GetName() + " on " + output.Scope(was.scope) + "; undo: " + was.undoWords()}
		})
	})
}

// unsetSetting removes a scope's own value of a setting.
func unsetSetting(c *ctx, owner int, was settingWas) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		_, err := client.Call(ctx, cl, "setting unset", func(ctx context.Context) (*v1.UnsetSettingResponse, error) {
			return cl.Settings.UnsetSetting(ctx, &v1.UnsetSettingRequest{Name: was.name, Scope: was.scope})
		})
		if err != nil {
			return failMsg{err}
		}
		return settingChangedMsg{was: was, note: was.name + " unset on " + output.Scope(was.scope) + "; undo: " + was.undoWords()}
	})
}

// putSettingBack sets a setting to the value its scope held before a change,
// or unsets it when the scope held none.
func putSettingBack(c *ctx, owner int, was settingWas) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if was.had {
			_, err := client.Call(ctx, cl, "setting set", func(ctx context.Context) (*v1.SetSettingResponse, error) {
				return cl.Settings.SetSetting(ctx, &v1.SetSettingRequest{Setting: &v1.Setting{Name: was.name, Scope: was.scope, Value: was.value}})
			})
			if err != nil {
				return failMsg{err}
			}
		} else {
			_, err := client.Call(ctx, cl, "setting unset", func(ctx context.Context) (*v1.UnsetSettingResponse, error) {
				return cl.Settings.UnsetSetting(ctx, &v1.UnsetSettingRequest{Name: was.name, Scope: was.scope})
			})
			if err != nil {
				return failMsg{err}
			}
		}
		return settingChangedMsg{was: was, cleared: true, note: was.name + " is back to what " + output.Scope(was.scope) + " held before"}
	})
}

// settingChanged is what a form that changes a setting does with the answer:
// it leaves, with the note that ends with the undo, and tells the settings
// screen (areasID, when there is one under the form) what to put back.
func settingChanged(areasID, pop int) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(settingChangedMsg)
		if !ok {
			return f, nil, false
		}
		var then tea.Cmd
		if areasID != 0 {
			then = func() tea.Msg { return deliverMsg{to: areasID, msg: m} }
		}
		return f, backThen(max(pop, 1), m.note, then), true
	}
}

// pushSettingSummary shows what a value does before it is set: the setting,
// where, the value now and the one it gets, and how it is put back. Nothing
// is sent until Set it is chosen.
func pushSettingSummary(c *ctx, areasID int, scope *v1.Scope, d *v1.SettingDefinition, value string) tea.Cmd {
	// cur is the definition as last read: the list's, until the one read made
	// when the summary opens answers, so the undo puts back the value current
	// at the change and not an older one.
	cur := d
	after := shownValue(value)
	if d.GetSecret() {
		after = "withheld"
	}
	s := summaryScreen{base: base{c.newID()}, heading: "Set " + clean(d.GetName()) + ": summary", topic: topicSettings}
	s.cmd = func() string { return settingCommand(scope, d.GetName(), value, d.GetSecret()) }
	s.lines = func(*ctx) []string {
		now, from := output.SettingApplies(cur)
		if cur.GetSecret() {
			now = "withheld"
		}
		return []string{"Nothing is changed yet.", "",
			clean(d.GetName()) + " on " + scopeName(scope) + ": now " + clean(shownValue(now)) + " (" + from + "), then " + clean(after) + ".",
			"Undone by: " + ownValue(cur, scope).undoWords()}
	}
	s.items = func() []stepChoice {
		return []stepChoice{{"Set it", "set it now"}, {"Change the value", "back to the form"}, {"Cancel", "leave, changing nothing"}}
	}
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		switch label {
		case "Change the value":
			return s, back(false, "")
		case "Cancel":
			return s, func() tea.Msg { return backMsg{n: 2} }
		}
		s.busy, s.msg = true, ""
		return s, setSetting(c, s.id, ownValue(cur, scope), value)
	}
	answer := settingAnswer(areasID, 2)
	s.answer = func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		if m, ok := msg.(settingDefMsg); ok {
			if m.def != nil {
				cur = m.def
			}
			return s, nil, true
		}
		return answer(c, s, msg)
	}
	return push(s, readSettingDef(c, s.id, scope, d.GetName()))
}

// settingDefMsg is the answer of the read of one setting's definition; def is
// nil when it could not be read, and the summary keeps what it had.
type settingDefMsg struct{ def *v1.SettingDefinition }

// readSettingDef reads one setting's definition again, with its values on a
// scope, so a summary draws the value that is current.
func readSettingDef(c *ctx, owner int, scope *v1.Scope, name string) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "setting list", func(ctx context.Context) (*v1.ListSettingDefinitionsResponse, error) {
			return cl.Settings.ListSettingDefinitions(ctx, &v1.ListSettingDefinitionsRequest{Scope: scope})
		})
		if err != nil {
			return settingDefMsg{}
		}
		for _, d := range res.GetDefinitions() {
			if d.GetName() == name {
				return settingDefMsg{def: d}
			}
		}
		return settingDefMsg{}
	})
}

// settingAnswer is what a summary does with the answer of a change of a
// setting: leave the stated number of screens, with the note, and tell the
// settings screen under it what to put back.
func settingAnswer(areasID, pop int) func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(settingChangedMsg)
		if !ok {
			return s, nil, false
		}
		var then tea.Cmd
		if areasID != 0 {
			then = func() tea.Msg { return deliverMsg{to: areasID, msg: m} }
		}
		return s, backThen(pop, m.note, then), true
	}
}

// pushSettingUndo asks, in words, before a setting is put back to the value
// it held: what it is now and what it becomes.
func pushSettingUndo(c *ctx, areasID int, was settingWas) tea.Cmd {
	target := "no value of its own: the value above applies again"
	if was.had {
		target = clean(shownValue(was.value))
	}
	s := summaryScreen{base: base{c.newID()}, heading: "Put " + clean(was.name) + " back: summary", topic: topicSettings}
	s.cmd = func() string { return was.undoWords() }
	s.lines = func(*ctx) []string {
		return []string{"Nothing is changed yet.", "",
			clean(was.name) + " on " + scopeName(was.scope) + " goes back to " + target + "."}
	}
	s.items = func() []stepChoice {
		return []stepChoice{{"Put it back", "set it now"}, {"Cancel", "leave, changing nothing"}}
	}
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		if label == "Cancel" {
			return s, back(false, "")
		}
		s.busy, s.msg = true, ""
		return s, putSettingBack(c, s.id, was)
	}
	s.answer = settingAnswer(areasID, 1)
	return push(s, nil)
}
