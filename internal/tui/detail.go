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
	// autoRefresh says the screen takes fresh data by itself (an event stream
	// or a timer), and updated is when it last did.
	autoRefresh bool
	updated     time.Time
}

// helpTopic is the screen's help page.
func (d detailScreen) helpTopic() topic { return d.topic }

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

// key applies a key press.
func (d detailScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	name := k.String()
	switch name {
	case "up", "k":
		d.scroll = max(d.scroll-1, 0)
	case "down", "j":
		d.scroll = min(d.scroll+1, d.maxScroll(c))
	case "pgup":
		d.scroll = max(d.scroll-(c.bodyHeight()-1), 0)
	case "pgdown":
		d.scroll = min(d.scroll+(c.bodyHeight()-1), d.maxScroll(c))
	case "home":
		d.scroll = 0
	case "end":
		d.scroll = d.maxScroll(c)
	case "esc":
		return d, back(false, "")
	default:
		for _, a := range d.actions {
			if a.key == name {
				return d, a.do(c, d, d.ref)
			}
		}
	}
	return d, nil
}

// lines are every line of the screen, before scrolling.
func (d detailScreen) lines(c *ctx) []string {
	if d.body != nil {
		return d.body(c, d.ref)
	}
	if d.panels == nil {
		return nil
	}
	// A label can be built from a name the server sent: labeledLines cleans it.
	return panelBodyOf(c, d.panels(c, d.ref), d.actions)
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
	from := min(d.scroll, max(len(lines)-1, 0))
	return lines[from:]
}

// title is the heading.
func (d detailScreen) title(*ctx) string { return d.heading }

// editing is false: a detail screen takes no text.
func (d detailScreen) editing() bool { return false }

// keys lists the keys of the screen.
func (d detailScreen) keys() []keyHelp {
	var ks []keyHelp
	for _, a := range d.actions {
		ks = append(ks, keyHelp{a.key, a.help})
	}
	return append(ks, keyHelp{"up/down", "scroll"}, keyHelp{"esc", "back"})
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
