package tui

import (
	"context"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// settingInfo is one setting a tenant may hold, with what it means in a line.
type settingInfo struct{ name, meaning string }

// settingArea is a group of settings a person recognizes, with its heading.
type settingArea struct {
	name     string
	settings []settingInfo
}

// settingAreas group the settings a tenant may hold by what a person comes to
// change. The meanings are the first line of each setting's entry in the
// settings reference; a setting the server has that this list lacks is shown
// under "other" without one.
var settingAreas = []settingArea{
	{"Receiving", []settingInfo{
		{"receiver.ports", "the ports this tenant's DICOM receivers may use"},
		{"receiver.allow-as-received", "whether a receiver may archive what it gets without de-identifying it"},
		{"receiver.start-limit", "the longest the reception pipeline may take to start"},
		{"import.max-units", "how many import units this tenant works at once"},
		{"import.allowed-roots", "the folders this tenant's imports may read"},
	}},
	{"De-identification", []settingInfo{
		{"deid.base-profile", "the profile every receiver and route must be at least as strict as"},
		{"deid.pixel-limit", "the largest decoded image de-identification works on"},
		{"deid.change-trial-sessions", "how many recent sessions a new profile version is tried over"},
	}},
	{"Storage and space", []settingInfo{
		{"incoming.limit", "the most unarchived data the tenant may hold; 0 is no limit"},
		{"scrub.interval", "how often each storage is checked against the catalog"},
		{"scrub.rate", "the most bytes a second a scrub reads from one storage"},
		{"scrub.archive-sample", "the share of archive-tier objects a scrub reads"},
		{"replica.repair", "whether damaged objects are repaired from a replica by themselves"},
		{"replica.lag-alert", "how far behind a replica may fall before an alert"},
		{"replica.rate", "the most bytes a second the replicator puts; 0 is no bound"},
		{"recall.wait", "how long a recall from an archive tier may take"},
	}},
	{"Retention", []settingInfo{
		{"retention.shorten-notice", "how long before a change that makes data due sooner takes effect"},
		{"retention.max-per-pass", "the most sessions one daily pass disposes of"},
		{"delete.grace", "how long a deleted file's bytes stay, undoable, before they are purged"},
		{"events.retention", "how long the tenant's events are kept"},
	}},
	{"Sending", []settingInfo{
		{"sender.tenant-max-associations", "the most DICOM associations the tenant's senders hold open"},
		{"transfer.wait", "how long a transfer to another tenant may wait on refusals"},
		{"job.failures-kept", "how many refused instances a job lists"},
	}},
	{"Quotas and warnings", []settingInfo{
		{"quota.bytes", "the most bytes of files the tenant may hold; empty is no bound"},
		{"quota.instances", "the most files the tenant may hold; empty is no bound"},
		{"quota.warn", "the share of a quota at which the status warns"},
		{"quarantine.warn-age", "how old a held file may get before the status warns"},
		{"quarantine.warn-bytes", "how much held data the status tolerates before it warns"},
	}},
	{"Search", []settingInfo{
		{"search.facet-rows", "the most rows a search counts to answer how many match"},
	}},
	{"Other", []settingInfo{
		{"access.tenant-networks", "the networks every key used on this tenant must come from"},
		{"correction.batch-max", "the most subjects, sessions or scans one batch delete names"},
	}},
}

// settingEntry is one line the areas screen can stand on.
type settingEntry struct {
	area, name, meaning string
	// value is what applies, own whether the tenant's own value is set, and
	// from says where a value that is not the tenant's comes from; known says
	// the installation's value could be read at all.
	value, from string
	own, known  bool
}

// areasMsg is the answer of the calls that read a tenant's settings: its own
// values, and the installation's, which a caller below an installation admin
// may be refused.
type areasMsg struct {
	gen        int
	own, inst  map[string]*v1.Setting
	instDenied bool
}

// settingsAreasScreen is a tenant's settings in areas: each with its value,
// whether the tenant's own or inherited, and a line of what it means. Enter
// changes the one under the cursor, u removes the tenant's own value, and a
// shows the plain list.
type settingsAreasScreen struct {
	base
	tenant  string
	gen     int
	loaded  bool
	entries []settingEntry
	cursor  int
	// admin and installation say what the caller may change: a setting is the
	// tenant admin's, except one only the installation's admin sets for a tenant.
	// The server checks every change whatever the keys offer.
	admin, installation bool
}

// builtinSettings is the table of the settings the server ships, which says
// which a tenant's admin may not change.
var builtinSettings = settings.MustBuiltin()

// mayChange says whether the caller may change, or remove the tenant's own
// value of, the setting named name.
func (s settingsAreasScreen) mayChange(name string) bool {
	if s.installation {
		return true
	}
	if def, ok := builtinSettings.Lookup(name); ok && def.TenantSetByInstallation {
		return false
	}
	return s.admin
}

// mayChangeCursor says whether the caller may change the setting under the
// cursor.
func (s settingsAreasScreen) mayChangeCursor() bool {
	return s.cursor < len(s.entries) && s.mayChange(s.entries[s.cursor].name)
}

// allSettingAreas reads a tenant's settings with the installation's.
func allSettingAreas(c *ctx, owner, gen int, tenant string) tea.Cmd {
	cl := c.client
	read := func(ctx context.Context, scope *v1.Scope) (map[string]*v1.Setting, error) {
		out := map[string]*v1.Setting{}
		token := ""
		for {
			res, err := client.Call(ctx, cl, "setting list", func(ctx context.Context) (*v1.ListSettingsResponse, error) {
				return cl.Settings.ListSettings(ctx, &v1.ListSettingsRequest{Scope: scope, PageSize: 1000, PageToken: token})
			})
			if err != nil {
				return nil, err
			}
			for _, s := range res.GetSettings() {
				out[s.GetName()] = s
			}
			if token = res.GetNextPageToken(); token == "" {
				return out, nil
			}
		}
	}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		own, err := read(ctx, tenantScope(tenant))
		if err != nil {
			return failMsg{err}
		}
		inst, err := read(ctx, installationScope())
		return areasMsg{gen: gen, own: own, inst: inst, instDenied: err != nil}
	})
}

// newTenantSettings opens the areas of a tenant's settings.
func newTenantSettings(c *ctx, tenant string) (screen, tea.Cmd) {
	s := settingsAreasScreen{base: base{c.newID()}, tenant: tenant, gen: 1,
		admin: c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN), installation: c.acc.onInstallation(v1.Role_ROLE_ADMIN)}
	return s, allSettingAreas(c, s.id, s.gen, tenant)
}

// entriesOf joins what the server answered with the areas: every setting of the
// table, in its area, and any other the tenant has a value for under "Other".
func entriesOf(m areasMsg) []settingEntry {
	var out []settingEntry
	seen := map[string]bool{}
	add := func(area string, info settingInfo) {
		seen[info.name] = true
		e := settingEntry{area: area, name: info.name, meaning: info.meaning, known: !m.instDenied}
		switch own, ok := m.own[info.name]; {
		case ok:
			e.value, e.own = own.GetValue(), true
		default:
			if in, ok := m.inst[info.name]; ok {
				e.value, e.from = in.GetValue(), output.SettingFrom(in)
			} else {
				e.from = "inherited"
			}
		}
		out = append(out, e)
	}
	for _, a := range settingAreas {
		for _, info := range a.settings {
			add(a.name, info)
		}
	}
	var extra []string
	for name := range m.own {
		if !seen[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		add("Other", settingInfo{name: name})
	}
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
			keep = s.entries[s.cursor].name
		}
		s.entries, s.loaded = entriesOf(msg), true
		for i, e := range s.entries {
			if e.name == keep {
				s.cursor = i
			}
		}
		return s, nil
	case reloadMsg:
		s.gen++
		return s, allSettingAreas(c, s.id, s.gen, s.tenant)
	case tea.KeyPressMsg:
		return s.key(c, msg)
	}
	return s, nil
}

// key applies a key press.
func (s settingsAreasScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	n := len(s.entries)
	scope := tenantScope(s.tenant)
	switch k.String() {
	case "up", "k":
		s.cursor = max(s.cursor-1, 0)
	case "down", "j":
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
			return s, push(newSetOneSetting(c, scope, s.entries[s.cursor]), nil)
		}
	case "u":
		if n > 0 && s.entries[s.cursor].own && s.mayChangeCursor() {
			s2, cmd := newUnsetSetting(c, s.entries[s.cursor].name, scope)
			return s, push(s2, cmd)
		}
	case "a":
		s2, cmd := newSettingList(c, scope)
		return s, push(s2, cmd)
	}
	return s, nil
}

// newSetOneSetting asks for the new value of one setting of a tenant, saying
// what it means and what applies now.
func newSetOneSetting(c *ctx, scope *v1.Scope, e settingEntry) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change " + clean(e.name),
		intro:   []string{clean(e.meaning) + ".", "Now: " + clean(valueText(e)) + ". The server checks the value and refuses a wrong one."},
		fields:  []formField{{label: "New value", hint: "such as " + clean(e.value), in: field{}.set(e.value)}},
		verb:    "set",
		cmd:     "nopacs setting set " + clean(e.name) + " VALUE --tenant " + clean(scope.GetTenant()),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return setSetting(c, f.id, e.name, scope, f.value(0)), nil
	}
	return f
}

// valueText words a setting's value and whose it is.
func valueText(e settingEntry) string {
	v := e.value
	if v == "" {
		v = "empty"
	}
	switch {
	case e.own:
		return v + " (the tenant's own)"
	case e.known:
		return v + " (" + e.from + ")"
	}
	return "not read (" + e.from + ")"
}

// rowsOf are the lines of the screen and, for each setting, the line it stands
// on, so the cursor can be kept in view: a heading for each area and two lines
// for each setting.
func (s settingsAreasScreen) rowsOf(c *ctx) (lines []string, at []int) {
	nameW := 0
	for _, e := range s.entries {
		nameW = max(nameW, width(e.name))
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
		val := valueText(e)
		own := c.st.faint
		if e.own {
			own = c.st.good
		}
		line := "  " + padRight(trunc(clean(e.name), nameW), nameW) + "  " + own(trunc(clean(val), valW))
		if i == s.cursor {
			line = c.st.reverse(fit("> "+line[2:], c.w))
		}
		lines = append(lines, line)
		if e.meaning != "" {
			lines = append(lines, c.st.faint(trunc("    "+e.meaning, c.w)))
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
		// The cursor's line and the line of its meaning stay in view.
		from = max(at[s.cursor]+2-room, 0)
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
func (s settingsAreasScreen) title(*ctx) string { return "Settings of tenant " + clean(s.tenant) }

// crumb names the screen in the path.
func (settingsAreasScreen) crumb() string { return "settings" }

// command is the command that lists the same settings.
func (s settingsAreasScreen) command(*ctx) string {
	return "nopacs setting list --tenant " + clean(s.tenant) + "   (values the tenant sets; the installation's: nopacs setting list)"
}

// editing is false.
func (settingsAreasScreen) editing() bool { return false }

// helpTopic is the tenant settings' help page.
func (settingsAreasScreen) helpTopic() topic { return topicTenantSetting }

// keys lists the keys of the screen.
func (s settingsAreasScreen) keys() []keyHelp {
	ks := []keyHelp{{"up/down", "move"}}
	if s.mayChangeCursor() {
		ks = append(ks, keyHelp{"enter", "change"})
		if s.entries[s.cursor].own {
			ks = append(ks, keyHelp{"u", "remove own value"})
		}
	}
	return append(ks, keyHelp{"a", "plain list"}, keyHelp{"esc", "back"})
}
