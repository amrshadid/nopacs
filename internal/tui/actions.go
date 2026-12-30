// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// This file is the one widget that draws a screen's actions as a list moved
// through by the arrows, each with its letter beside it: the places of a
// tenant's screen, the actions of a detail screen, and the menu tab opens over
// a list's row. A letter stays a shortcut; the arrows and enter reach every
// action, so a person never has to learn a letter to use the program.

// selMarker stands in front of the selected action, so the selection reads
// without color (NO_COLOR, a screen reader) as well as with it. It is ASCII,
// as a list's selected row is marked: a terminal whose font lacks a glyph
// draws it as U+FFFD.
const selMarker = "> "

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

// placeEntry is an action that has no letter on its screen, as its help page
// lists it: its words, the key that reaches it (tab on a list, enter on a
// detail screen), what to say when the page has no note for it, and the letter
// the page's notes know it by.
type placeEntry struct{ letter, words, via, how string }

// sharedLetters are the letters of actions that mean the same on every screen
// that has them: add, change, remove, test and undo, and space, which marks. A
// letter outside this set never does anything: every other action is reached
// by the arrows and enter, from the screen's action list or the menu tab
// opens, so a person learns no letter that opens a place.
var sharedLetters = map[string]bool{"a": true, "e": true, "d": true, "t": true, "u": true, "space": true}

// withSharedLetters clears the key of every entry that is not a shared
// letter, so the entry is drawn by its words alone.
func withSharedLetters(groups []keyColumn) []keyColumn {
	for i := range groups {
		ks := make([]keyHelp, len(groups[i].keys))
		for j, k := range groups[i].keys {
			ks[j] = k
			if !sharedLetters[k.key] {
				ks[j].key = ""
			}
		}
		groups[i].keys = ks
	}
	return groups
}

// acrossGroups moves the selection of an action list to the first action of
// the next group (forward) or the previous one, in orderActions' order; at the
// last or first group it stays where it is.
func acrossGroups(acts []action, sel int, forward bool) int {
	group := func(a action) string {
		if a.group == "" {
			return defaultKeyGroup
		}
		return a.group
	}
	sel = max(min(sel, len(acts)-1), 0)
	here := group(acts[sel])
	if forward {
		for i := sel + 1; i < len(acts); i++ {
			if group(acts[i]) != here {
				return i
			}
		}
		return sel
	}
	// Back: the first action of this group when not already there, else of the
	// group before it.
	start := sel
	for start > 0 && group(acts[start-1]) == here {
		start--
	}
	if start < sel {
		return start
	}
	if start == 0 {
		return 0
	}
	prev := group(acts[start-1])
	for start > 0 && group(acts[start-1]) == prev {
		start--
	}
	return start
}

// withoutLetters clears the key of every entry, so an action list is drawn by
// its words alone.
func withoutLetters(groups []keyColumn) []keyColumn {
	for i := range groups {
		ks := make([]keyHelp, len(groups[i].keys))
		for j, k := range groups[i].keys {
			ks[j] = keyHelp{what: k.what}
		}
		groups[i].keys = ks
	}
	return groups
}

// moveSel moves a selection by delta inside n entries, staying at the ends.
func moveSel(sel, delta, n int) int {
	if n == 0 {
		return 0
	}
	return max(min(sel+delta, n-1), 0)
}

// selectedAt is the index of the line that holds the selected action, or -1.
// The actions are drawn last, so it is read from the end: a value above them,
// such as a holder named "bridge -> pacs", can hold the marker's characters.
func selectedAt(lines []string) int {
	for i, l := range slices.Backward(lines) {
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
	// The actions are kept in the order they are drawn, so the one the arrows
	// select is the one drawn selected.
	return rowMenu{base: base{c.newID()}, about: clean(about), acts: orderActions(acts), list: l, ref: ref}
}

// newActionMenu makes a menu of actions for a screen that is not a list: the
// actions are done as they are from a list's menu, with the screen as the one
// they were pressed on.
func newActionMenu(c *ctx, about string, host screen, acts []action) rowMenu {
	return rowMenu{base: base{c.newID()}, about: clean(about), acts: orderActions(acts), list: host}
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
		if sharedLetters[a.key] {
			ks = append(ks, keyHelp{a.key, a.help})
		}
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
	case "up":
		m.sel = moveSel(m.sel, -1, len(m.acts))
	case "down":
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
			if a.key == name && sharedLetters[name] {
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
	groups := withSharedLetters(keyGroupsSel(m.acts, m.sel))
	// What the menu is for wraps at spaces: it names the row the choice is
	// done on, which a cut would lose.
	var lines []string
	for _, l := range fold("up/down choose, enter does it on "+clean(m.about)+"; a letter beside an action does it from the list too", c.w) {
		lines = append(lines, c.st.faint(l))
	}
	lines = append(lines, "")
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
	if k.key == "" {
		// An entry with no letter is reached by the arrows alone.
		text := trunc(k.what, max(w-width(gutter), 1))
		if selected {
			return c.st.reverse(gutter + text)
		}
		return gutter + text
	}
	text := trunc(k.what, max(w-width(gutter)-width(k.key)-1, 1))
	if selected {
		return c.st.reverse(gutter + k.key + " " + text)
	}
	return gutter + c.st.bold(k.key) + " " + text
}
