// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// topic names the help page of a feature. Every screen has one, or inherits the
// one of the screen it was opened from, so what a person reads under "?" is
// about the thing on the screen and not only about the keys.
type topic string

// helpKey opens the help of a screen that takes text, where "?" is a letter
// to type. It is the key nano uses for the same.
const helpKey = "ctrl+g"

// helpPage is what "?" shows for a feature: what it is and why a person uses
// it, each key with what it changes and whether it asks first, the commands of
// the command line that do the same, and where to read more.
type helpPage struct {
	// name is the feature's plain name, for the title.
	name string
	// what is a few plain sentences, one paragraph each.
	what []string
	// keys are the feature's keys, each with what it does and whether it asks
	// first. A key the screen has and this list lacks is added from the
	// screen's own list, so no key is left unexplained.
	keys []keyHelp
	// cmds are the commands of the command line for the same, each with one
	// line of what it does: the key field holds the command.
	cmds []keyHelp
	// more is the page of the documentation that goes further.
	more string
}

// complete says whether a page has every part: what the feature is, its
// commands and where to read more. A page with a part missing is a defect, and
// a test fails on it.
func (p helpPage) complete() bool {
	return p.name != "" && len(p.what) > 0 && len(p.cmds) > 0 && p.more != ""
}

// pageFor is the page of a topic, or the page about the program as a whole when
// the topic has none.
func pageFor(t topic) helpPage {
	if p, ok := helpPages[t]; ok {
		return p
	}
	return helpPages[topicProgram]
}

// topicOf is the topic of the screen on top of a stack: its own, or the nearest
// one below it that has one, so a form or a detail screen opened from a list
// explains the list's feature.
func topicOf(stack []screen) topic {
	for i := len(stack) - 1; i >= 0; i-- {
		if t := stack[i].helpTopic(); t != "" {
			return t
		}
	}
	return topicProgram
}

// helpScreen is the help page of the screen it was opened over. It scrolls,
// because a page is longer than a small terminal, and any other key closes it.
type helpScreen struct {
	base
	about   string
	page    helpPage
	entries []keyHelp
	scroll  int
}

// commonKeys are the keys every list has, written once so each page need not.
func commonKeys(below screen) []keyHelp {
	var ks []keyHelp
	if _, isList := below.(listScreen); isList {
		ks = append(ks, keyHelp{"/", "opens the bar: what is typed filters the rows (esc puts the filter back), or names a place, a thing or an action to go to"},
			keyHelp{"pgup/pgdown", "a page at a time"}, keyHelp{"home/end", "first and last row"},
			keyHelp{"ctrl+r", "fetch the rows again"})
	} else if !below.editing() {
		if _, guarded := below.(guard); !guarded {
			ks = append(ks, keyHelp{"/", "opens the bar: type the start of a place, a thing's name or an action, then enter goes there"})
		}
	}
	if lv, ok := below.(liver); ok && lv.isLive() {
		ks = append(ks, keyHelp{"ctrl+p", "pause the live refresh, or resume it"})
	}
	return ks
}

// newHelp makes the help for the screen on top of stack: the page of its
// topic, then the keys of the screen that the page did not explain, then the
// keys every screen has.
func newHelp(c *ctx, stack []screen) helpScreen {
	below := stack[len(stack)-1]
	page := pageFor(topicOf(stack))
	// Each key is explained by the screen's own words for it and by nothing
	// else: a page serves every screen of its feature, and one letter means
	// another thing on another screen of it (a rule added in the editor, a
	// version made in the list), so the page's words for a letter would
	// describe a different screen's key. The keys are the screen's, so a
	// caller whose grants leave a key out is not told about it; a page key
	// written with a parenthesis, such as "r (on a file)", is about a screen
	// opened from this one and is always shown.
	notes := map[string]string{}
	var opened []keyHelp
	for _, k := range page.keys {
		if strings.Contains(k.key, "(") {
			opened = append(opened, k)
		} else {
			notes[k.key] = k.what
		}
	}
	entries := append([]keyHelp{}, below.keys()...)
	if ph, ok := below.(interface{ placeHelp() []placeEntry }); ok {
		for _, pe := range ph.placeHelp() {
			// An action the screen draws with no letter is told by the page's
			// words about it, keyed by the letter it has in the code, in place
			// of the screen's, never joined to them.
			what := pe.via + ": " + pe.how
			// Two actions of one feature may have the same letter on two of its
			// screens: the page then names one of them by its words.
			note, ok := notes[pe.words]
			if !ok {
				note, ok = notes[pe.letter]
			}
			if ok && !below.editing() {
				what = note
			}
			entries = append(entries, keyHelp{pe.words, what})
		}
	}
	if _, guarded := below.(guard); below.editing() && !guarded {
		entries = append(entries, keyHelp{helpKey, "this help, on a screen where ? is a letter to type"})
	}
	if !below.editing() {
		entries = append(entries, opened...)
		have := map[string]bool{}
		for _, k := range entries {
			have[k.key] = true
		}
		common := append(commonKeys(below), keyHelp{"?", "this help"})
		if _, guarded := below.(guard); !guarded {
			common = append(common, keyHelp{"q", "quit"})
		}
		for _, k := range common {
			if !have[k.key] {
				entries = append(entries, k)
			}
		}
	}
	return helpScreen{base: base{c.newID()}, about: below.title(c), page: page, entries: entries}
}

// section draws a heading of the help page.
func (h helpScreen) section(c *ctx, name string) []string {
	return []string{"", "  " + c.st.bold(name)}
}

// lines are every line of the page before scrolling.
func (h helpScreen) lines(c *ctx) []string {
	indent := "    "
	room := max(c.w-len(indent), 10)
	var out []string
	out = append(out, h.section(c, "About "+h.page.name)...)
	for i, p := range h.page.what {
		if i > 0 {
			out = append(out, "")
		}
		for _, l := range wrap(p, room) {
			out = append(out, indent+l)
		}
	}
	out = append(out, h.section(c, "Keys")...)
	keyW := 0
	for _, k := range h.entries {
		// An action with no letter is named by its words, which need more room
		// than a key; a name is cut at a third of the page.
		keyW = max(keyW, min(width(k.key), max(14, room/3)))
	}
	for _, k := range h.entries {
		wrapped := wrap(k.what, max(room-keyW-2, 10))
		for i, l := range wrapped {
			lead := strings.Repeat(" ", keyW)
			if i == 0 {
				lead = c.st.bold(padRight(trunc(k.key, keyW), keyW))
			}
			out = append(out, indent+lead+"  "+l)
		}
	}
	if len(h.page.cmds) > 0 {
		out = append(out, h.section(c, "The same on the command line")...)
		for _, k := range h.page.cmds {
			for i, l := range wrap(k.key, room-2) {
				if i > 0 {
					l = "  " + l
				}
				out = append(out, indent+"$ "+l)
			}
			for _, l := range wrap(k.what, room-2) {
				out = append(out, c.st.faint(indent+"  "+l))
			}
		}
	}
	out = append(out, h.section(c, "Read more")...)
	out = append(out, indent+h.page.more)
	for i, l := range out {
		out[i] = trunc(l, c.w)
	}
	return out
}

// maxScroll is how far the page can scroll.
func (h helpScreen) maxScroll(c *ctx) int {
	return max(len(h.lines(c))-c.bodyHeight(), 0)
}

// update scrolls on the movement keys and closes on any other.
func (h helpScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return h, nil
	}
	switch k.String() {
	case "up":
		h.scroll = max(h.scroll-1, 0)
	case "down":
		h.scroll = min(h.scroll+1, h.maxScroll(c))
	case "pgup":
		h.scroll = max(h.scroll-(c.bodyHeight()-1), 0)
	case "pgdown", "space":
		h.scroll = min(h.scroll+(c.bodyHeight()-1), h.maxScroll(c))
	case "home":
		h.scroll = 0
	case "end":
		h.scroll = h.maxScroll(c)
	default:
		return h, back(false, "")
	}
	return h, nil
}

// view draws the page from the scroll position.
func (h helpScreen) view(c *ctx) []string {
	lines := h.lines(c)
	from := min(h.scroll, h.maxScroll(c))
	return lines[from:]
}

// crumb names the help in the path.
func (helpScreen) crumb() string { return "help" }

// title is the heading.
func (h helpScreen) title(*ctx) string { return "Help: " + h.about }

// editing is false.
func (helpScreen) editing() bool { return false }

// helpTopic is the page about the program: the help of the help.
func (helpScreen) helpTopic() topic { return topicProgram }

// keys lists the keys of the help screen itself.
func (helpScreen) keys() []keyHelp {
	return []keyHelp{{"up/down", "scroll"}, {"pgup/pgdown", "a page"}, {"any other key", "close"}}
}
