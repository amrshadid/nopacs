// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
)

// readScreen is shown while a flow reads what its first screen needs from the
// server, and is replaced by that screen when the answer comes. A refusal
// stays on it with the server's words, and esc goes back.
type readScreen struct {
	base
	heading string
	cmd     string
	topic   topic
	failed  string
	build   func(c *ctx, v any) (screen, tea.Cmd)
}

// readDoneMsg is the answer of a readScreen's read.
type readDoneMsg struct{ v any }

// readThen opens a readScreen: read runs as a call, and build makes the
// screen that replaces it from what was read.
func readThen(c *ctx, heading, command string, tp topic, read func(ctx context.Context, cl *client.Client) (any, error), build func(c *ctx, v any) (screen, tea.Cmd)) tea.Cmd {
	l := readScreen{base: base{c.newID()}, heading: heading, cmd: command, topic: tp, build: build}
	cl := c.client
	call := c.call(l.id, func(ctx context.Context) tea.Msg {
		v, err := read(ctx, cl)
		if err != nil {
			return failMsg{err}
		}
		return readDoneMsg{v: v}
	})
	return push(l, call)
}

// update replaces the screen with the one built from the read.
func (l readScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case readDoneMsg:
		next, cmd := l.build(c, msg.v)
		if next == nil {
			// The read only found what a command needs: leave this screen and
			// run it, which opens the screens of the same place.
			if ref, ok := c.placeOf(l.id); ok {
				c.nextPlace = &ref
			}
			return l, backThen(1, "", cmd)
		}
		return l, func() tea.Msg { return replaceMsg{s: next, cmd: cmd} }
	case failMsg:
		l.failed = refusalLine(msg.err)
	case canceledMsg:
		l.failed = "canceled"
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return l, back(false, "")
		}
	}
	return l, nil
}

// view says what is being read, or why it could not be.
func (l readScreen) view(c *ctx) []string {
	if l.failed != "" {
		return append(wrap("Could not read from the server: "+clean(l.failed), c.w), "", "esc goes back.")
	}
	return []string{c.st.faint("reading from the server")}
}

// title is the heading of the screen to come.
func (l readScreen) title(*ctx) string { return l.heading }

// command is the command of the screen to come.
func (l readScreen) command(*ctx) string { return l.cmd }

// keys lists the one key.
func (readScreen) keys() []keyHelp { return []keyHelp{{"esc", "back"}} }

// editing is false: the screen takes no text.
func (readScreen) editing() bool { return false }

// helpTopic is the feature's page.
func (l readScreen) helpTopic() topic { return l.topic }
