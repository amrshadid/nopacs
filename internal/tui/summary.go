// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"
)

// summaryScreen is the step before a change that has no server preview: what
// will be done in words, the command that does the same, and an arrow list of
// what may be done next (make it, add to it, go back, leave). Nothing is sent
// until the person chooses the item that sends it: the list starts on the
// first item the screen offers, the change itself, with the ways to adjust it
// or to leave under it, and the screen says in words that nothing is changed
// yet.
type summaryScreen struct {
	base
	heading string
	topic   topic
	// cmd is the command line that does the same, for the hint line.
	cmd func() string
	// lines are the words of what will be done.
	lines func(c *ctx) []string
	// items are what may be done now.
	items func() []stepChoice
	// choose does what an item says; the screen it returns replaces this one.
	choose func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd)
	// answer takes the messages only this screen knows (the answer of the call
	// its choice made); it reports whether it took the message.
	answer func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool)
	cursor int
	busy   bool
	msg    string
}

// title is the heading.
func (s summaryScreen) title(*ctx) string { return s.heading }

// helpTopic is the page of the feature the change belongs to.
func (s summaryScreen) helpTopic() topic { return s.topic }

// editing is false: the screen takes no text.
func (summaryScreen) editing() bool { return false }

// keys lists the screen's keys.
func (summaryScreen) keys() []keyHelp {
	return []keyHelp{{"up/down", "move"}, {"enter", "choose"}, {"esc", "back"}}
}

// command is the command the summary stands for.
func (s summaryScreen) command(*ctx) string {
	if s.cmd == nil {
		return ""
	}
	return s.cmd()
}

// update moves the cursor, does the item chosen, and takes the answer of the
// call it made.
func (s summaryScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if s.answer != nil {
		if next, cmd, ok := s.answer(c, s, msg); ok {
			return next, cmd
		}
	}
	switch msg := msg.(type) {
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
	case canceledMsg:
		s.busy = false
	case tea.KeyPressMsg:
		if s.busy {
			return s, nil
		}
		items := s.items()
		s.cursor = min(s.cursor, len(items)-1)
		switch msg.String() {
		case "up", "k":
			s.cursor = max(s.cursor-1, 0)
		case "down", "j":
			s.cursor = min(s.cursor+1, len(items)-1)
		case "esc":
			return s, back(false, "")
		case "enter":
			if len(items) == 0 {
				return s, nil
			}
			s.msg = ""
			return s.choose(c, s, items[s.cursor].label)
		}
	}
	return s, nil
}

// view draws the words, the arrow list, and why the last attempt failed or
// that a call is under way.
func (s summaryScreen) view(c *ctx) []string {
	var lines []string
	for _, l := range s.lines(c) {
		lines = append(lines, wrap(clean(l), c.w)...)
	}
	lines = append(lines, "")
	items := s.items()
	lines = append(lines, choiceLines(c.st, items, min(s.cursor, len(items)-1), c.w)...)
	switch {
	case s.busy:
		lines = append(lines, "", c.st.faint("working; esc cancels"))
	case s.msg != "":
		lines = append(lines, "")
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// openOverMsg is what a form's submit answers when its next step is a screen
// opened over it (a summary): the form stops waiting and the screen opens, so
// coming back to the form leaves it ready for another try, never stuck on
// "waiting for the server".
type openOverMsg struct{ open tea.Cmd }

// overForm makes the answer of the submit of the form with the id that opens a
// screen over the form.
func overForm(form int, open tea.Cmd) tea.Cmd {
	return func() tea.Msg { return deliverMsg{to: form, msg: openOverMsg{open: open}} }
}
