package tui

import (
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// menuItem is one line of the menu: what it opens and a few words about it.
type menuItem struct {
	label string
	about string
	// allow says whether the caller's grants let the screen be used; nil
	// means any caller with a grant. The server checks every call anyway:
	// this only keeps the menu from offering what would be refused.
	allow func(a *access) bool
	open  func(c *ctx) tea.Cmd
}

// menuScreen is the first screen: the nouns the program can show.
type menuScreen struct {
	base
	// all is every item the program has; items are those the caller may use.
	all    []menuItem
	items  []menuItem
	cursor int
	// backup says the caller may back the installation up, so the keys say b.
	backup bool

	// The summary of the archive the home screen shows: its call's generation,
	// whether it is on its way, whether its timer is armed, the status of each
	// tenant, whether there are more tenants than shown, why it could not be
	// read, and who the caller is as the header words it.
	gen     int
	asked   bool
	loading bool
	ticking bool
	tenants []*v1.TenantStatus
	more    bool
	sumErr  string
	who     *v1.Principal
	caller  string
	// updated is when the summary was last read.
	updated time.Time
}

// visible keeps the items the caller's grants let it use.
func visible(all []menuItem, a *access) []menuItem {
	var out []menuItem
	for _, it := range all {
		if it.allow == nil && a.anyGrant() || it.allow != nil && it.allow(a) {
			out = append(out, it)
		}
	}
	return out
}

// newMenu makes the menu from the places reached from home, in their order.
func newMenu(c *ctx) menuScreen {
	var all []menuItem
	for _, p := range children("home") {
		if p.offMenu {
			continue
		}
		need := p.need
		all = append(all, menuItem{label: p.Title, about: p.about,
			allow: func(a *access) bool { return need.allows(a, "") },
			open:  func(c *ctx) tea.Cmd { return openPlace(c, p, placeArgs{}) }})
	}
	m := menuScreen{base: base{c.newID()}, all: all, items: visible(all, c.acc)}
	m.backup = m.mayBackUp(c)
	return m
}

// update applies a message: keys move the cursor, and enter or a number opens
// an item.
func (m menuScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case whoamiMsg:
		// The caller is known now: leave out what its grants do not allow, and
		// read what the archive holds.
		m.items = visible(m.all, c.acc)
		m.backup = m.mayBackUp(c)
		m.cursor = max(min(m.cursor, len(m.items)-1), 0)
		m.who, m.caller = msg.principal, callerText(msg.principal)
		return m.start(c)
	case summaryMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.loading = false
		m.tenants, m.more, m.sumErr = msg.tenants, msg.more, msg.err
		names := make([]string, 0, len(msg.tenants))
		for _, t := range msg.tenants {
			names = append(names, t.GetTenant())
		}
		c.names.remember("tenant", "", names)
		m.updated = c.now()
		return m, nil
	case reloadMsg:
		return m.start(c)
	case tickMsg:
		cmd := tick(c, m.id)
		if c.topID != m.id || m.loading || c.paused {
			return m, cmd
		}
		nm, fetch := m.start(c)
		return nm, tea.Batch(cmd, fetch)
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	name := k.String()
	if name == "ctrl+r" {
		return m.start(c)
	}
	if len(m.items) == 0 {
		return m, nil
	}
	if name == "b" && m.mayBackUp(c) {
		return m, openPlaceByID(c, "backup")
	}
	switch name {
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.items)-1)
	case "home":
		m.cursor = 0
	case "end":
		m.cursor = len(m.items) - 1
	case "enter":
		return m, m.items[m.cursor].open(c)
	default:
		for i, it := range m.items {
			if name == strconv.Itoa(i+1) {
				m.cursor = i
				return m, it.open(c)
			}
		}
	}
	return m, nil
}

// title is the heading.
func (menuScreen) title(*ctx) string { return "Home" }

// helpTopic is the home page's help.
func (menuScreen) helpTopic() topic { return topicHome }

// isLive says the home screen refreshes its summary by itself.
func (m menuScreen) isLive() bool { return m.ticking }

// refreshedAt is when the summary was last read.
func (m menuScreen) refreshedAt() time.Time { return m.updated }

// editing is false: the menu takes no text.
func (menuScreen) editing() bool { return false }

// keys lists the keys of the menu; b backs the installation up, for an admin
// of the installation.
func (m menuScreen) keys() []keyHelp {
	keys := []keyHelp{{"up/down", "move"}, {"enter", "open"}, {"1-" + strconv.Itoa(max(len(m.items), 1)), "open"}, {"ctrl+r", "refresh"}}
	if m.backup {
		keys = append(keys, keyHelp{"b", "back up"})
	}
	return keys
}

// mayBackUp says whether the caller may back the installation up: the place's
// own rule, as every place has it.
func (m menuScreen) mayBackUp(c *ctx) bool {
	p, ok := placeByID("backup")
	return ok && p.need.allows(c.acc, "")
}

// openPlaceByID opens the place with the id, from nowhere in particular.
func openPlaceByID(c *ctx, id string) tea.Cmd {
	p, ok := placeByID(id)
	if !ok {
		return nil
	}
	return openPlace(c, p, placeArgs{})
}
