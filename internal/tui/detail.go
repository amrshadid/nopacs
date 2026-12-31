// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// pair is one labeled value of a detail screen.
type pair struct{ label, value string }

// detailScreen shows one thing whole: a tenant, a key, an audit entry. A long
// value wraps under its label, and the screen scrolls when there is more than
// fits. (A list never wraps a row; a detail screen exists to show what a row
// had to cut.)
type detailScreen struct {
	base
	heading string
	ref     any
	// panels draws the thing as grouped panels of labeled values, two side by
	// side on a wide terminal, with the screen's keys in their groups under
	// them. It is a function of the thing shown, so a fresh copy is drawn the
	// same way.
	panels func(c *ctx, ref any) []panelSpec
	// body, when set, draws the screen's lines itself in place of panels: a
	// dashboard with its own layout.
	body func(c *ctx, ref any) []string
	// refetch asks for the thing again; nil when it cannot change under the
	// person's hands, as an audit entry cannot.
	refetch func(c *ctx, id int, ref any) tea.Cmd
	loading bool
	scroll  int
	actions []action
	// crumbText is the screen's name in the path of the header; empty takes it
	// from the heading. cmd is the command of the command line that shows the
	// same, for the hint line.
	crumbText string
	cmd       string
	// topic is the help page of the screen; empty takes the feature of the
	// screen it was opened from.
	topic topic
	// purpose, when set, is what the screen says it is for, under its title:
	// a screen opened from a row stands for no place of the registry.
	purpose string
	// autoRefresh says the screen takes fresh data by itself (an event stream
	// or a timer), and updated is when it last did.
	autoRefresh bool
	updated     time.Time
	// sel is the action the arrows have selected, in the order the actions
	// are drawn (orderActions), which enter does; follow says the arrows moved
	// it last, so the view scrolls to keep it on screen.
	sel    int
	follow bool
	// arrowsOnly says the actions are reached by the arrows and enter alone:
	// no letter does one, none is drawn beside it, and left and right move
	// between the groups. A screen with many places to go uses it, so a person
	// learns no letters.
	arrowsOnly bool
}

// helpTopic is the screen's help page.
func (d detailScreen) helpTopic() topic { return d.topic }

// ownPurpose is what the screen says it is for when no place does.
func (d detailScreen) ownPurpose() string { return d.purpose }

// isLive says whether the screen refreshes itself.
func (d detailScreen) isLive() bool { return d.autoRefresh }

// refreshedAt is when the screen last took fresh data.
func (d detailScreen) refreshedAt() time.Time { return d.updated }

// crumb is the screen's name in the path.
func (d detailScreen) crumb() string { return d.crumbText }

// command is the command that shows the same.
func (d detailScreen) command(*ctx) string { return d.cmd }

// update applies a message.
func (d detailScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case detailMsg:
		d.ref, d.loading = msg.ref, false
		d.updated = c.now()
	case failMsg, canceledMsg:
		d.loading = false
	case reloadMsg:
		if d.refetch != nil && !d.loading {
			d.loading = true
			return d, d.refetch(c, d.id, d.ref)
		}
	case actionDoneMsg:
		// A change made from a key of this screen itself, with no form: the
		// thing is read again and the change is said at the bottom.
		if d.refetch != nil {
			d.loading = true
			return d, tea.Batch(d.refetch(c, d.id, d.ref), say(msg.note))
		}
		return d, say(msg.note)
	case tea.KeyPressMsg:
		return d.key(c, msg)
	}
	return d, nil
}

// key applies a key press. On a screen with actions the arrows move through
// them and enter does the selected one, the page keys scroll; on one without,
// the arrows scroll.
func (d detailScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	name := k.String()
	acts := orderActions(d.actions)
	if len(acts) > 0 {
		switch name {
		case "up", "down":
			delta := 1
			if name == "up" {
				delta = -1
			}
			d.scroll, d.sel, d.follow = d.shownFrom(c), moveSel(d.sel, delta, len(acts)), true
			return d, nil
		case "left", "right":
			d.scroll, d.sel, d.follow = d.shownFrom(c), acrossGroups(acts, d.sel, name == "right"), true
			return d, nil
		case "enter":
			if d.actionAbove(c) || d.actionBelow(c) {
				// The selected action is past an edge of a small screen: it is
				// brought into view first, so enter never does what is not seen.
				d.scroll, d.follow = d.shownFrom(c), true
				return d, nil
			}
			return d, acts[min(d.sel, len(acts)-1)].do(c, d, d.ref)
		}
	}
	switch name {
	case "up":
		d.scroll = max(d.scroll-1, 0)
	case "down":
		d.scroll = min(d.scroll+1, d.maxScroll(c))
	case "pgup":
		d.scroll, d.follow = max(d.shownFrom(c)-(c.bodyHeight()-1), 0), false
	case "pgdown":
		d.scroll, d.follow = min(d.shownFrom(c)+(c.bodyHeight()-1), d.maxScroll(c)), false
	case "home":
		d.scroll, d.follow = 0, false
	case "end":
		d.scroll, d.follow = d.maxScroll(c), false
	case "esc":
		return d, back(false, "")
	default:
		for _, a := range d.actions {
			if a.key == name && sharedLetters[name] && !d.arrowsOnly {
				return d, a.do(c, d, d.ref)
			}
		}
	}
	return d, nil
}

// lines are every line of the screen, before scrolling.
func (d detailScreen) lines(c *ctx) []string {
	var lines []string
	switch {
	case d.body != nil:
		lines = d.body(c, d.ref)
	case d.panels != nil:
		// A label can be built from a name the server sent: labeledLines cleans it.
		lines = panelGrid(c, nonEmpty(d.panels(c, d.ref), c.w-4), c.w)
	}
	groups := keyGroupsSel(d.actions, d.sel)
	if d.arrowsOnly {
		groups = withoutLetters(groups)
	} else {
		groups = withSharedLetters(groups)
	}
	return withKeys(c, lines, groups)
}

// shownFrom is the first line drawn: the scroll position, moved as little as
// keeps the selected action on screen after the arrows moved it.
func (d detailScreen) shownFrom(c *ctx) int {
	lines := d.lines(c)
	from := min(d.scroll, max(len(lines)-1, 0))
	if !d.follow {
		return from
	}
	at, h := selectedAt(lines), c.bodyHeight()
	if d.loading && (!d.autoRefresh || d.updated.IsZero()) {
		at++ // the "refreshing" line the view puts first
	}
	switch {
	case at < 0:
	case at < from:
		from = at
	case at >= from+h:
		from = at - h + 1
	}
	return max(from, 0)
}

// actionBelow says whether the selected action is out of sight under the foot
// of the screen.
func (d detailScreen) actionBelow(c *ctx) bool {
	if len(d.actions) == 0 {
		return false
	}
	lines := d.lines(c)
	return selectedAt(lines) >= d.shownFrom(c)+c.bodyHeight()
}

// actionAbove says whether the selected action was scrolled off the top.
func (d detailScreen) actionAbove(c *ctx) bool {
	at := selectedAt(d.lines(c))
	return len(d.actions) > 0 && at >= 0 && at < d.shownFrom(c)
}

// maxScroll is how far the lines can scroll.
func (d detailScreen) maxScroll(c *ctx) int {
	return max(len(d.lines(c))-c.bodyHeight(), 0)
}

// view draws the lines from the scroll position.
func (d detailScreen) view(c *ctx) []string {
	lines := d.lines(c)
	if d.loading && (!d.autoRefresh || d.updated.IsZero()) {
		// A screen that refreshes itself does not announce it: a line that came
		// and went every few seconds would move everything under it.
		lines = append([]string{c.st.faint("refreshing")}, lines...)
	}
	from := min(d.shownFrom(c), max(len(lines)-1, 0))
	lines = lines[from:]
	if h := c.bodyHeight(); h > 1 && len(lines) > h {
		below := ""
		switch {
		case len(d.actions) == 0:
			// Nothing else says that the screen goes on, and what is cut
			// may look whole.
			below = "more below: down or pgdown"
		case d.actionBelow(c):
			below = "more below: enter, down or pgdown shows what you can do here"
		}
		if below != "" {
			lines = append(append([]string{}, lines[:h-1]...), c.st.faint(trunc(below, c.w)))
		}
	}
	return lines
}

// title is the heading.
func (d detailScreen) title(*ctx) string { return d.heading }

// editing is false: a detail screen takes no text.
func (d detailScreen) editing() bool { return false }

// keys lists the keys of the screen.
func (d detailScreen) keys() []keyHelp {
	if len(d.actions) == 0 {
		return []keyHelp{{"up/down", "scroll"}, {"pgup/pgdown", "scroll a page"}, {"home/end", "top and bottom"}, {"esc", "back"}}
	}
	if d.arrowsOnly {
		return []keyHelp{keyChoose, {"left/right", "next group"}, keyDoIt, {"pgup/pgdown", "scroll"}, {"home/end", "top and bottom"}, {"esc", "back"}}
	}
	// The letters come first: the footer shows what fits, and the action
	// list on the screen already marks the one the arrows and enter reach.
	var ks []keyHelp
	for _, a := range orderActions(d.actions) {
		if sharedLetters[a.key] {
			ks = append(ks, keyHelp{a.key, a.help})
		}
	}
	return append(ks, keyChoose, keyHelp{"left/right", "next group"}, keyDoIt, keyHelp{"pgup/pgdown", "scroll"}, keyHelp{"home/end", "top and bottom"}, keyHelp{"esc", "back"})
}

// placeHelp names the actions of a screen that are reached by the arrows and
// enter alone, for its help page, which lists them where it lists the keys:
// each action's words, then its group. An action with a shared letter is
// listed with the keys.
func (d detailScreen) placeHelp() []placeEntry {
	var out []placeEntry
	for _, a := range orderActions(d.actions) {
		if sharedLetters[a.key] && !d.arrowsOnly {
			continue
		}
		g := a.group
		if g == "" {
			g = defaultKeyGroup
		}
		out = append(out, placeEntry{a.key, a.help, "enter", g + ": choose it with the arrows"})
	}
	return out
}

// barActions are the screen's actions as the bar offers them: their words, and
// those of what the screen shows, so "extend key" finds extend on a key's
// screen. One word typed has to be the action's own: the word "key" alone goes
// to the keys, not to the first action of the key shown. Choosing one does what
// choosing it in the action list does.
func (d detailScreen) barActions(c *ctx) []candidate {
	var out []candidate
	for _, a := range orderActions(d.actions) {
		out = append(out, candidate{label: a.help + ": " + d.heading, words: wordsOf(a.help, d.heading), own: wordsOf(a.help), kind: candAction, here: true,
			run: func() tea.Cmd { return a.do(c, d, d.ref) }})
	}
	return out
}

// tonedLabel says whether the value of a labeled line is a state, whose
// leading word is colored by its meaning, the word staying in the text.
func tonedLabel(label string) bool {
	switch label {
	case "State", "Health", "Step", "Outcome", "Database state", "Status", "Enabled":
		return true
	}
	return strings.HasPrefix(label, "Receiver ") || strings.HasPrefix(label, "Sender ")
}
