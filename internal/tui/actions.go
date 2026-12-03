package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// This file is the one widget that draws a screen's actions as a list moved
// through by the arrows, each with its letter beside it: the places of a
// tenant's screen, the actions of a detail screen, and the menu tab opens over
// a list's row. A letter stays a shortcut; the arrows and enter reach every
// action, so a person never has to learn a letter to use the program.

// selMarker stands in front of the selected action, so the selection reads
// without color (NO_COLOR, a screen reader) as well as with it.
const selMarker = "› "

// orderActions puts actions in the order they are drawn: grouped under their
// headings, each group where its first action stands, the actions of a group
// in the order the screen gave them. The selection of an action list counts
// in this order, so what the arrows reach is what the eye reads.
func orderActions(acts []action) []action {
	var order []string
	byGroup := map[string][]action{}
	for _, a := range acts {
		g := a.group
		if g == "" {
			g = defaultKeyGroup
		}
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], a)
	}
	out := make([]action, 0, len(acts))
	for _, g := range order {
		out = append(out, byGroup[g]...)
	}
	return out
}

// keyGroupsSel groups a screen's actions under their headings, as
// keyGroupsOf does, with the action at sel (in orderActions' order) marked
// as the selected one.
func keyGroupsSel(acts []action, sel int) []keyColumn {
	groups := keyGroupsOf(acts)
	n := 0
	for i := range groups {
		for j := range groups[i].keys {
			if n == sel {
				groups[i].mark = j + 1
			}
			n++
		}
	}
	return groups
}

// The keys of an action list, as a screen with one names them.
var (
	keyChoose = keyHelp{"up/down", "choose"}
	keyDoIt   = keyHelp{"enter", "do it"}
)

// actionListKey says a key is one that works an action list.
func actionListKey(k keyHelp) bool { return k == keyChoose || k == keyDoIt }

// moveSel moves a selection by delta inside n entries, staying at the ends.
func moveSel(sel, delta, n int) int {
	if n == 0 {
		return 0
	}
	return max(min(sel+delta, n-1), 0)
}

// selectedAt is the index of the line that holds the selected action, or -1.
func selectedAt(lines []string) int {
	for i, l := range lines {
		if strings.Contains(l, selMarker) {
			return i
		}
	}
	return -1
}

// rowMenu is the menu tab opens over a list's row: the row's actions as an
// arrow list, each with its letter, so every action of a list is reachable
// without its letter. Enter closes the menu and does the action on the row,
// as its letter would on the list.
type rowMenu struct {
	base
	about string
	acts  []action
	sel   int
	// list is the list the menu was opened over, as it was, which an action
	// receives as the screen it was pressed on; ref is the row's thing.
	list screen
	ref  any
}

// newRowMenu makes the menu of a list's actions for its selected row.
func newRowMenu(c *ctx, l listScreen, acts []action) rowMenu {
	about := "the list"
	var ref any
	if r, ok := l.selected(); ok {
		ref = r.ref
		about = paneTitle(&r)
	}
	return rowMenu{base: base{c.newID()}, about: clean(about), acts: acts, list: l, ref: ref}
}

// title names the row the menu acts on.
func (m rowMenu) title(*ctx) string { return "Actions on " + m.about }

// crumb names the menu in the path.
func (rowMenu) crumb() string { return "actions" }

// helpTopic is the list's.
func (m rowMenu) helpTopic() topic { return m.list.helpTopic() }

// editing is false: the menu takes no text.
func (rowMenu) editing() bool { return false }

// keys lists the keys of the menu: the arrows and enter, each action's
// letter, and the two that close it.
func (m rowMenu) keys() []keyHelp {
	ks := []keyHelp{keyChoose, keyDoIt}
	for _, a := range orderActions(m.acts) {
		ks = append(ks, keyHelp{a.key, a.help})
	}
	return append(ks, keyHelp{"tab", "close"}, keyHelp{"esc", "back"})
}

// update moves the selection, does the selected action or the one whose
// letter is pressed, and esc closes the menu.
func (m rowMenu) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch name := k.String(); name {
	case "up", "k":
		m.sel = moveSel(m.sel, -1, len(m.acts))
	case "down", "j":
		m.sel = moveSel(m.sel, 1, len(m.acts))
	case "home":
		m.sel = 0
	case "end":
		m.sel = max(len(m.acts)-1, 0)
	case "esc", "tab":
		return m, back(false, "")
	case "enter":
		if m.sel < len(m.acts) {
			return m, m.do(c, m.acts[m.sel])
		}
	default:
		for _, a := range m.acts {
			if a.key == name {
				return m, m.do(c, a)
			}
		}
	}
	return m, nil
}

// do closes the menu, then does the action on the row as the list would.
func (m rowMenu) do(c *ctx, a action) tea.Cmd {
	if a.needsRow && m.ref == nil {
		return back(false, "")
	}
	then := a.do(c, m.list, m.ref)
	return func() tea.Msg { return backMsg{then: then} }
}

// view draws the actions as a list, the selected one marked, each with its
// letter and its words.
func (m rowMenu) view(c *ctx) []string {
	groups := keyGroupsSel(m.acts, m.sel)
	lines := []string{c.st.faint(trunc("up/down choose, enter does it on "+m.about+"; the letter beside each does it from the list too", c.w)), ""}
	return append(lines, keyRowsList(c, groups, c.w)...)
}

// keyRowsList draws groups of keys one entry to a line under their headings,
// the selected entry marked: the shape of an arrow list.
func keyRowsList(c *ctx, groups []keyColumn, w int) []string {
	var out []string
	for gi, g := range groups {
		if len(g.keys) == 0 {
			continue
		}
		if gi > 0 && len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, c.st.bold(trunc(g.heading, w)))
		for j, k := range g.keys {
			out = append(out, entryText(c, k, j+1 == g.mark, w))
		}
	}
	return out
}

// entryText is one action of a list: the marker when selected, the letter in
// bold, its words, cut to w cells.
func entryText(c *ctx, k keyHelp, selected bool, w int) string {
	gutter := "  "
	if selected {
		gutter = selMarker
	}
	text := trunc(k.what, max(w-width(gutter)-width(k.key)-1, 1))
	if selected {
		return c.st.reverse(gutter + k.key + " " + text)
	}
	return gutter + c.st.bold(k.key) + " " + text
}
