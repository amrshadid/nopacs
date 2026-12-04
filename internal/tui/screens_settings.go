// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newSettingList makes the list of the settings set on a scope.
func newSettingList(c *ctx, scope *v1.Scope) (screen, tea.Cmd) {
	l := newList(c, topicSettings, "Settings of "+scopeName(scope), []column{{"NAME", 8, 40}, {"VALUE", 5, 60}, {"FROM", 4, 30}},
		"nothing is set here")
	state := &settingListState{scope: scope}
	l.params = state
	l.crumbText = "settings"
	l.cmd = "nopacs setting list" + auditScopeFlag(scope)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return settingsPage(c, l.id, l.gen, token, l.params.(*settingListState).scope)
	}
	if c.acc.maskedKey() {
		// This list does not know which settings the server refuses a
		// masked key (a setting's definition says, and the areas screen
		// reads it): a masked key changes settings there, never here.
		l.empty = "nothing is set here"
		nl, cmd := l.start(c)
		return nl, tea.Batch(cmd, say(maskedSettingRefusal))
	}
	// The list remembers the last change made from it, so u puts it back as
	// the settings screen's u does.
	l.onMsg = func(_ *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(settingChangedMsg)
		if !ok {
			return l, nil, false
		}
		state.undo = &m.was
		if m.cleared || m.was.secret {
			state.undo = nil
		}
		return l, nil, true
	}
	l.actions = []action{{key: "a", help: "add a value", do: func(c *ctx, s screen, _ any) tea.Cmd {
		return newSetSetting(c, scope, listID(s))
	}}}
	// A value set on either scope can be removed: a tenant's override, or the
	// installation's value, after which the built-in default applies.
	l.actions = append(l.actions, action{key: "d", help: "remove its value", needsRow: true, do: func(c *ctx, owner screen, ref any) tea.Cmd {
		st, _ := ref.(*v1.Setting)
		s, cmd := newUnsetSetting(c, listID(owner), settingWas{name: st.GetName(), scope: scope, had: true, value: st.GetValue()})
		return push(s, cmd)
	}}, action{key: "u", help: "undo the last change made here", do: func(c *ctx, owner screen, _ any) tea.Cmd {
		if state.undo == nil {
			return say("nothing to undo: no setting was changed on this list yet, or its earlier value was a secret, which is never kept")
		}
		return pushSettingUndo(c, listID(owner), *state.undo)
	}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// settingListState is what the plain list of settings keeps beside its rows:
// its scope, and what the last change made from it held before, for u.
type settingListState struct {
	scope *v1.Scope
	undo  *settingWas
}

// listID is the id of the list an action runs on, or 0 when the screen is
// not a list.
func listID(s screen) int {
	if l, ok := s.(listScreen); ok {
		return l.id
	}
	return 0
}

// The labels of the setting form's fields.
const (
	lblSettingName  = "Setting"
	lblSettingValue = "Value"
)

// newSetSetting opens the form that sets a setting on a scope: the setting is
// picked from the definitions the server lists (only those the scope may
// set: a tenant's overrides, or the installation's own), each with its form
// and meaning, and the value field is then fitted to the one picked: a
// choice of true or false, of the setting's own words, lines, or a line of
// text with the form and range said under it, holding what applies now.
func newSetSetting(c *ctx, scope *v1.Scope, owner int) tea.Cmd {
	heading := "Set a setting on " + scopeName(scope)
	return withChoices(c, scope.GetTenant(), heading, settingCommand(scope, "", "", false), choiceWant{settingDefs: true}, func(c *ctx, set choiceSet) screen {
		defs := map[string]*v1.SettingDefinition{}
		var items []pickItem
		for i, d := range set.defs {
			if settableOn(d, scope) {
				defs[d.GetName()] = d
				items = append(items, set.picks[pickSetting][i])
			}
		}
		name := pickerField(lblSettingName, "the setting to set; type part of its name or meaning to narrow", "setting", items, "")
		f := formScreen{
			base:    base{id: c.newID()},
			heading: heading,
			intro:   []string{"Pick the setting, then its value; what applies now is filled in."},
			fields:  []formField{name, {label: lblSettingValue, hint: "pick the setting first", empty: true}},
			verb:    "set",
			topic:   topicSettings,
		}
		f.changed = func(_ *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
			if f.fields[i].label != lblSettingName {
				return f, nil
			}
			f.fields = append([]formField{}, f.fields...)
			if d := defs[f.valueOf(lblSettingName)]; d != nil {
				now, from := output.SettingApplies(d)
				f.fields[1] = settingValueField(lblSettingValue, d, now)
				if d.GetSecret() && len(f.fields[1].choices) == 0 {
					// A secret's value is never shown back, and is drawn as
					// stars as it is typed.
					f.fields[1].hidden, f.fields[1].in, now = true, field{}, "withheld"
				}
				f.intro = []string{clean(d.GetMeaning()) + ".", "Now: " + clean(shownValue(now)) + " (" + from + ")."}
			}
			return f, nil
		}
		f.cmdOf = func(f formScreen) string {
			d := defs[f.valueOf(lblSettingName)]
			return settingCommand(scope, f.valueOf(lblSettingName), f.valueOf(lblSettingValue), d.GetSecret())
		}
		f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
			d := defs[f.valueOf(lblSettingName)]
			if d == nil {
				return nil, fault.New(fault.Invalid, "pick the setting: enter on it opens the list")
			}
			// The value may be empty: whether a setting takes an empty value
			// is the setting's own rule, which the server applies.
			return overForm(f.id, pushSettingSummary(c, owner, scope, d, f.valueOf(lblSettingValue))), nil
		}
		return f
	})
}

// settableOn says whether a setting may be set on a scope: on a tenant, one
// a tenant may override or that only a tenant has; on the installation, any
// but those only a tenant has.
func settableOn(d *v1.SettingDefinition, scope *v1.Scope) bool {
	if scope.GetTenant() != "" {
		return d.GetTenantOverride() || d.GetTenantOnly()
	}
	return !d.GetTenantOnly()
}

// settingValueField is a value field fitted to a setting's form: a choice of
// true or false for a bool, of the setting's choices for a choice, lines for
// a setting of one entry a line, and otherwise a line of
// text with the form and the range said under it. It holds now, the value
// that applies.
func settingValueField(label string, d *v1.SettingDefinition, now string) formField {
	fld := formField{label: label}
	switch d.GetForm() {
	case v1.SettingForm_SETTING_FORM_BOOL:
		fld.choices = []string{"true", "false"}
	case v1.SettingForm_SETTING_FORM_CHOICE:
		fld.choices = d.GetChoices()
	}
	switch {
	case len(fld.choices) > 0:
		fld.sel = max(slices.Index(fld.choices, now), 0)
	case d.GetForm() == v1.SettingForm_SETTING_FORM_LINES:
		// One entry a line: the line breaks are the value's, so the field
		// keeps them.
		fld = linesField(label, output.SettingForm(d)+"; ctrl+j starts a new line", now, 6)
	default:
		fld.hint = output.SettingForm(d)
		if r := output.SettingRange(d); r != "" {
			fld.hint += ", " + r
		}
		fld.in = field{}.set(now)
	}
	return fld
}

// settingCommand is "nopacs setting set" with the name and the value chosen
// so far; a secret's value is never written into it.
func settingCommand(scope *v1.Scope, name, value string, secret bool) string {
	if name == "" {
		name = "NAME"
	}
	switch {
	case secret:
		value = "VALUE"
	case value == "":
		value = "''"
	default:
		value = shellArg(value)
	}
	cmd := "nopacs setting set " + clean(name) + " " + value
	if t := scope.GetTenant(); t != "" {
		cmd += " --tenant " + clean(t)
	}
	return cmd
}

// shellArg quotes a value for a POSIX shell when it holds anything but
// letters, digits and the few marks a shell leaves alone, so the command
// shown runs as the form would.
func shellArg(s string) string {
	plain := s != "" && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-_.,:/@%+=", r)
	}) < 0
	if plain {
		return clean(s)
	}
	return "'" + strings.ReplaceAll(clean(s), "'", `'\''`) + "'"
}

// newUnsetSetting asks for the setting's name to be typed before the value
// set on a scope is removed; areasID is the settings screen under it, which
// is told what to put back.
func newUnsetSetting(c *ctx, areasID int, was settingWas) (screen, tea.Cmd) {
	name, scope := was.name, was.scope
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Remove the value of " + clean(name),
		intro:    []string{unsetIntro(scope, name), "Undone by: " + was.undoWords()},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		topic:    topicSettings,
		cmd:      "nopacs setting unset " + clean(name) + settingScopeFlag(scope),
		result:   settingChanged(areasID, 1),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return unsetSetting(c, f.id, was), nil }
	return f, nil
}

// settingScopeFlag is the flag that names a tenant's scope; empty for the
// installation's.
func settingScopeFlag(scope *v1.Scope) string {
	if t := scope.GetTenant(); t != "" {
		return " --tenant " + clean(t)
	}
	return ""
}

// unsetIntro says what unsetting name on scope does.
func unsetIntro(scope *v1.Scope, name string) string {
	if scope.GetTenant() != "" {
		return "Remove " + scopeName(scope) + "'s override of " + name + "; what applies on the installation applies again."
	}
	return "Remove the installation's value of " + name + "; the built-in default applies again."
}
