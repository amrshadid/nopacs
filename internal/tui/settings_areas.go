// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// settingAreaOrder is the order of the headings settings are grouped under,
// by what a person comes to change.
var settingAreaOrder = []string{"Receiving", "De-identification", "Storage and space", "Retention", "Sending",
	"Quotas and warnings", "Query/Retrieve", "Worklist", "Prepared studies", "Search", "Access and audit", "Other"}

// settingAreaOf names the heading a setting is shown under, from the first
// word of its name; what each setting is comes from the server.
func settingAreaOf(name string) string {
	first, _, _ := strings.Cut(name, ".")
	switch first {
	case "receiver", "import", "incoming", "commitment":
		return "Receiving"
	case "deid":
		return "De-identification"
	case "storage", "scrub", "replica", "recall":
		return "Storage and space"
	case "retention", "delete", "events":
		return "Retention"
	case "sender", "transfer", "job", "retrieve", "webhook":
		return "Sending"
	case "quota", "quarantine":
		return "Quotas and warnings"
	case "qr":
		return "Query/Retrieve"
	case "worklist", "mpps":
		return "Worklist"
	case "prepared":
		return "Prepared studies"
	case "search":
		return "Search"
	case "access", "key", "api", "audit", "backup", "read":
		return "Access and audit"
	}
	return "Other"
}

// settingEntry is one line the areas screen can stand on: a setting as the
// server defined it, with its values on the screen's scope.
type settingEntry struct {
	area string
	def  *v1.SettingDefinition
}

// name is the setting's name.
func (e settingEntry) name() string { return e.def.GetName() }

// own reports whether the screen's scope holds a value of its own: the
// tenant's on a tenant, the installation's on the installation.
func (e settingEntry) own(tenant string) bool {
	if tenant != "" {
		return e.def.GetTenantValueSet()
	}
	return e.def.GetInstallationValueSet()
}

// areasMsg is the answer of the call that reads the settings of the screen's
// scope.
type areasMsg struct {
	gen  int
	defs []*v1.SettingDefinition
}

// settingsAreasScreen is the settings of a tenant, or of the installation,
// in areas: each with the value that applies and whose it is, a line of what
// it means and, on the line under the cursor, its own, the installation's and
// the built-in value. Enter changes the one under the cursor with a form
// fitted to its form, d removes its own value (a tenant's goes back to the
// installation's, the installation's to the built-in default), u puts the
// last change back, and l shows the plain list.
type settingsAreasScreen struct {
	base
	// tenant is the tenant whose settings are shown; "" for the installation.
	tenant  string
	gen     int
	loaded  bool
	entries []settingEntry
	cursor  int
	// admin and installation say what the caller may change: a tenant's
	// setting is the tenant admin's, except one only the installation's admin
	// sets for a tenant; the installation's are the installation admin's. The
	// server checks every change whatever the keys offer.
	admin, installation bool
	// masked says the caller is a masked key, which is never offered a
	// setting the server marks refused to one.
	masked bool
	// undo is what the scope held before the last change made here, which u
	// puts back; nil when there is nothing to put back.
	undo *settingWas
}

// scope is the screen's scope as the contract writes it.
func (s settingsAreasScreen) scope() *v1.Scope {
	if s.tenant == "" {
		return installationScope()
	}
	return tenantScope(s.tenant)
}

// mayChange says whether the caller may change, or remove the scope's own
// value of, the setting def.
func (s settingsAreasScreen) mayChange(def *v1.SettingDefinition) bool {
	switch {
	case s.masked && def.GetRefusedToMasked():
		// The server says which settings hold a person's decision.
		return false
	case s.tenant == "":
		return s.installation
	case s.installation:
		return true
	case def.GetSetByInstallation():
		return false
	}
	return s.admin
}

// mayChangeCursor says whether the caller may change the setting under the
// cursor.
func (s settingsAreasScreen) mayChangeCursor() bool {
	return s.cursor < len(s.entries) && s.mayChange(s.entries[s.cursor].def)
}

// allSettingAreas reads every setting with its values on a scope, in one
// call: what each is comes from the server, so the program keeps no list of
// its own.
func allSettingAreas(c *ctx, owner, gen int, scope *v1.Scope) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "setting list", func(ctx context.Context) (*v1.ListSettingDefinitionsResponse, error) {
			return cl.Settings.ListSettingDefinitions(ctx, &v1.ListSettingDefinitionsRequest{Scope: scope})
		})
		if err != nil {
			return failMsg{err}
		}
		return areasMsg{gen: gen, defs: res.GetDefinitions()}
	})
}

// newTenantSettings opens the areas of a tenant's settings.
func newTenantSettings(c *ctx, tenant string) (screen, tea.Cmd) {
	s := settingsAreasScreen{base: base{c.newID()}, tenant: tenant, gen: 1,
		admin: c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN), installation: c.acc.onInstallation(v1.Role_ROLE_ADMIN), masked: c.acc.maskedKey()}
	return s, allSettingAreas(c, s.id, s.gen, s.scope())
}

// newInstallationSettings opens the areas of the installation's settings.
func newInstallationSettings(c *ctx) (screen, tea.Cmd) {
	s := settingsAreasScreen{base: base{c.newID()}, gen: 1, installation: c.acc.onInstallation(v1.Role_ROLE_ADMIN), masked: c.acc.maskedKey()}
	return s, allSettingAreas(c, s.id, s.gen, s.scope())
}

// entriesOf groups the settings a scope may hold under their areas, in the
// areas' order and by name within each: on a tenant, those a tenant may
// override; on the installation, those with an installation value.
func entriesOf(defs []*v1.SettingDefinition, tenant string) []settingEntry {
	var out []settingEntry
	for _, d := range defs {
		if (tenant != "" && !d.GetTenantOverride()) || (tenant == "" && d.GetTenantOnly()) {
			continue
		}
		out = append(out, settingEntry{area: settingAreaOf(d.GetName()), def: d})
	}
	slices.SortStableFunc(out, func(a, b settingEntry) int {
		if d := slices.Index(settingAreaOrder, a.area) - slices.Index(settingAreaOrder, b.area); d != 0 {
			return d
		}
		return strings.Compare(a.name(), b.name())
	})
	return out
}

// update takes the answer, keeps the cursor on the same setting when the values
// are read again, and handles the keys.
func (s settingsAreasScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case areasMsg:
		if msg.gen != s.gen {
			return s, nil
		}
		keep := ""
		if s.cursor < len(s.entries) {
			keep = s.entries[s.cursor].name()
		}
		s.entries, s.loaded = entriesOf(msg.defs, s.tenant), true
		for i, e := range s.entries {
			if e.name() == keep {
				s.cursor = i
			}
		}
		return s, nil
	case reloadMsg:
		s.gen++
		return s, allSettingAreas(c, s.id, s.gen, s.scope())
	case settingChangedMsg:
		s.undo = &msg.was
		if msg.cleared || msg.was.secret {
			s.undo = nil
		}
		return s, nil
	case tea.KeyPressMsg:
		return s.key(c, msg)
	}
	return s, nil
}

// key applies a key press.
func (s settingsAreasScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	n := len(s.entries)
	switch k.String() {
	case "up":
		s.cursor = max(s.cursor-1, 0)
	case "down":
		s.cursor = min(s.cursor+1, max(n-1, 0))
	case "pgup":
		s.cursor = max(s.cursor-(c.bodyHeight()/2), 0)
	case "pgdown":
		s.cursor = min(s.cursor+(c.bodyHeight()/2), max(n-1, 0))
	case "home":
		s.cursor = 0
	case "end":
		s.cursor = max(n-1, 0)
	case "esc":
		return s, back(false, "")
	case "ctrl+r":
		return s.update(c, reloadMsg{})
	case "enter":
		if n > 0 && s.mayChangeCursor() {
			return s, push(newSetOneSetting(c, s.id, s.scope(), s.entries[s.cursor]), nil)
		}
	case "d":
		if n > 0 && s.entries[s.cursor].own(s.tenant) && s.mayChangeCursor() {
			s2, cmd := newUnsetSetting(c, s.id, ownValue(s.entries[s.cursor].def, s.scope()))
			return s, push(s2, cmd)
		}
	case "u":
		if s.undo != nil {
			return s, pushSettingUndo(c, s.id, *s.undo)
		}
		return s, say("nothing to undo: no setting was changed on this screen yet, or its earlier value was a secret, which is never kept")
	case "tab":
		return s, push(newActionMenu(c, "settings", s, s.menu()), nil)
	}
	return s, nil
}

// menu is what tab opens on the settings: the plain list of settings, as the
// command lists them.
func (s settingsAreasScreen) menu() []action {
	return []action{{key: "l", help: "the plain list of settings", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		s2, cmd := newSettingList(c, s.scope())
		return push(s2, cmd)
	}}}
}

// newSetOneSetting asks for the new value of one setting on a scope, with a
// field fitted to its form: a choice of true or false for a bool, of the
// setting's choices for a choice, and otherwise a line of text with the form
// and the range said beside it; the value that applies now is shown, and the
// server checks the value and refuses a wrong one.
func newSetOneSetting(c *ctx, areasID int, scope *v1.Scope, e settingEntry) screen {
	d := e.def
	now, from := output.SettingApplies(d)
	fld := settingValueField("New value", d, now)
	intro := []string{clean(d.GetMeaning()) + ".", "Now: " + clean(shownValue(now)) + " (" + from + "). Built-in default: " + clean(shownValue(d.GetDefaultValue())) + "."}
	if d.GetForm() == v1.SettingForm_SETTING_FORM_LINES {
		intro = append(intro, "One entry a line: ctrl+j starts a new line, and a pasted value keeps its own.")
	}
	cmd := "nopacs setting set " + clean(d.GetName()) + " VALUE"
	if t := scope.GetTenant(); t != "" {
		cmd += " --tenant " + clean(t)
	}
	f := formScreen{base: base{c.newID()}, heading: "Change " + clean(d.GetName()), intro: intro, fields: []formField{fld}, verb: "go on to the summary", cmd: cmd, topic: topicSettings}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		// The value that applies now, sent again, would turn an inherited
		// value into the scope's own and stop it following the level above.
		if f.value(0) == strings.TrimSpace(now) {
			return nil, fault.New(fault.Invalid, "nothing changed: "+clean(shownValue(now))+" is what applies now ("+from+"); change the value, or esc")
		}
		return overForm(f.id, pushSettingSummary(c, areasID, scope, d, f.value(0))), nil
	}
	return f
}

// shownValue words a value, "empty" for the empty one.
func shownValue(v string) string {
	if v == "" {
		return "empty"
	}
	return v
}

// valueText words the value that applies on the screen's scope and whose it
// is.
func valueText(e settingEntry) string {
	v, from := output.SettingApplies(e.def)
	return shownValue(v) + " (" + from + ")"
}

// levelsText words the three values of a setting, own, installation and
// built-in, for the line under the cursor.
func levelsText(e settingEntry, tenant string) string {
	d := e.def
	var parts []string
	if tenant != "" {
		own := "none"
		if d.GetTenantValueSet() {
			own = shownValue(d.GetTenantValue())
		}
		parts = append(parts, "tenant's own: "+own)
	}
	if !d.GetTenantOnly() {
		inst := "none"
		if d.GetInstallationValueSet() {
			inst = shownValue(d.GetInstallationValue())
		}
		parts = append(parts, "installation: "+inst)
	}
	parts = append(parts, "built-in: "+shownValue(d.GetDefaultValue()))
	if r := output.SettingRange(d); r != "" {
		parts = append(parts, r)
	}
	return strings.Join(parts, " · ")
}

// rowsOf are the lines of the screen and, for each setting, the line it stands
// on, so the cursor can be kept in view: a heading for each area, two lines
// for each setting, and a third with its levels under the cursor.
func (s settingsAreasScreen) rowsOf(c *ctx) (lines []string, at []int) {
	nameW := 0
	for _, e := range s.entries {
		nameW = max(nameW, width(e.name()))
	}
	nameW = min(nameW, 30)
	area := ""
	for i, e := range s.entries {
		if e.area != area {
			area = e.area
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+c.st.bold(area))
		}
		at = append(at, len(lines))
		valW := max(c.w-nameW-8, 10)
		own := c.st.faint
		if e.own(s.tenant) {
			own = c.st.good
		}
		line := "  " + padRight(trunc(clean(e.name()), nameW), nameW) + "  " + own(trunc(clean(valueText(e)), valW))
		if i == s.cursor {
			line = c.st.reverse(fit("> "+line[2:], c.w))
		}
		lines = append(lines, line)
		if m := e.def.GetMeaning(); m != "" {
			lines = append(lines, c.st.faint(trunc("    "+clean(m), c.w)))
		}
		if i == s.cursor {
			lines = append(lines, c.st.faint(trunc("    "+clean(levelsText(e, s.tenant)), c.w)))
		}
	}
	return lines, at
}

// view draws the areas from the line that keeps the cursor on screen, and the
// position of the setting on the last line.
func (s settingsAreasScreen) view(c *ctx) []string {
	if !s.loaded {
		return []string{c.st.faint("loading")}
	}
	lines, at := s.rowsOf(c)
	room := max(c.bodyHeight()-1, 1)
	from := 0
	if s.cursor < len(at) {
		// The cursor's line, its meaning and its levels stay in view.
		from = max(at[s.cursor]+3-room, 0)
	}
	end := min(from+room, len(lines))
	out := append([]string{}, lines[from:end]...)
	for len(out) < room {
		out = append(out, "")
	}
	pos := "setting " + itoa(int64(min(s.cursor+1, max(len(s.entries), 1)))) + " of " + itoa(int64(len(s.entries)))
	return append(out, strings.Repeat(" ", max(c.w-width(pos), 0))+c.st.faint(pos))
}

// title is the heading.
func (s settingsAreasScreen) title(*ctx) string {
	if s.tenant == "" {
		return "Settings of the installation"
	}
	return "Settings of tenant " + clean(s.tenant)
}

// crumb names the screen in the path.
func (settingsAreasScreen) crumb() string { return "settings" }

// command is the command that lists the same settings.
func (s settingsAreasScreen) command(*ctx) string {
	if s.tenant == "" {
		return "nopacs setting list --definitions"
	}
	return "nopacs setting list --definitions --tenant " + clean(s.tenant)
}

// editing is false.
func (settingsAreasScreen) editing() bool { return false }

// helpTopic is the settings' help page: the tenant's, or the installation's.
func (s settingsAreasScreen) helpTopic() topic {
	if s.tenant == "" {
		return topicSettings
	}
	return topicTenantSetting
}

// keys lists the keys of the screen.
func (s settingsAreasScreen) keys() []keyHelp {
	ks := []keyHelp{{"up/down", "move"}}
	if s.mayChangeCursor() {
		ks = append(ks, keyHelp{"enter", "change"})
		if s.entries[s.cursor].own(s.tenant) {
			back := "remove its value: back to the installation's value"
			if s.tenant == "" {
				back = "remove its value: back to the built-in default"
			}
			ks = append(ks, keyHelp{"d", back})
		}
	}
	if s.undo != nil {
		ks = append(ks, keyHelp{"u", "undo: set " + clean(s.undo.name) + " back to what it held"})
	}
	return append(ks, keyHelp{"tab", "actions: the plain list"}, keyHelp{"esc", "back"})
}
