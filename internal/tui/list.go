// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// Compile-time proof that the screens that refresh themselves can be asked
// whether they do.
var (
	_ liver = listScreen{}
	_ liver = detailScreen{}
	_ liver = menuScreen{}
)

// pageAhead is how close to the end of the loaded rows the cursor may come
// before the next page is fetched. A list never loads more than it needs: a
// tenant with 300 million instances scrolls the same way as one with ten.
const pageAhead = 10

// column is one column of a list: its heading and how wide it may be. A column
// is cut with an ellipsis to fit, but never below min; when even the minimums do
// not fit, the last columns are left out.
type column struct {
	name     string
	min, max int
}

// toned says whether a column holds states, whose leading word is colored by
// its meaning (the word is always there, color is never the only signal).
func toned(name string) bool {
	switch name {
	case "STATE", "HEALTH", "STEP", "STATUS", "OUTCOME", "HEADER":
		return true
	}
	return false
}

// fitCell cuts and pads a cell to exactly n cells. Every cell starts at the
// left of its column, numbers included: a table is read by where each column
// starts, and one alignment keeps a number beside the text it belongs to.
func fitCell(s string, n int) string {
	return padRight(trunc(s, n), n)
}

// row is one row of a list: the text of each cell, already cleaned, and the
// thing it stands for, which actions and the enter key receive.
type row struct {
	cells []string
	ref   any
}

// action is a key of a list or detail screen. do receives the screen it was
// pressed on and what the cursor is on (nil when there is no row), and returns
// the command that does it, which opens a form, a confirmation or another
// screen. No action calls the API itself.
type action struct {
	key  string
	help string
	// needsRow says the action works on the row under the cursor and does
	// nothing when there is none.
	needsRow bool
	// need is the least role on the tenant a detail screen's key asks of the
	// caller, and installation says it is for an admin on the installation;
	// allowed leaves out the keys the caller's grants refuse. Zero means
	// any caller. The server checks every call whatever the keys offer.
	need         v1.Role
	installation bool
	// plain leaves the key out for a masked key, which the server refuses
	// what writes into archived files, deletes in bulk or chooses where
	// data goes.
	plain bool
	// group is the heading the key stands under on a detail screen drawn as
	// panels, such as "Open" or "Change"; empty puts it under "Keys".
	group string
	do    func(c *ctx, self screen, ref any) tea.Cmd
}

// listScreen is every list of the program: tenants, keys, grants, settings,
// audit entries. They differ in their columns, how a page is asked for and what
// their keys do; paging, scrolling, the filter and the cursor are the same, so
// they are written once.
type listScreen struct {
	base
	heading string
	cols    []column
	empty   string

	rows    []row
	next    string
	capped  bool
	loaded  bool
	loading bool
	// loadErr is why the first page did not come, so the screen says it in
	// words and whether asking again can help.
	loadErr    error
	refreshing bool
	gen        int
	cursor     int
	top        int
	// remark is the last page's (pageMsg), which the list's pane may draw.
	remark string

	// filter narrows the rows loaded to those holding it, as the bar's text
	// is typed over the list.
	filter string

	// params is what fetch needs to ask for this list: a scope, a filter. It
	// is state, so changing it is a message and a test can read it.
	params any
	// fetch makes the command that asks for the page after token ("" for the
	// first).
	fetch func(c *ctx, l listScreen, token string) tea.Cmd
	// open is what enter does on a row; nil when enter does nothing.
	open func(c *ctx, l listScreen, r row) tea.Cmd
	// note gives a line shown under the table about the selected row.
	note func(r row) string
	// crumbText is the list's name in the path of the header; empty takes it
	// from the heading.
	crumbText string
	// cmd is the command of the command line that lists the same rows, for
	// the hint line.
	cmd string
	// cmdOf, when set, makes the command from the list's state instead.
	cmdOf func(l listScreen) string
	// openWhat says in two words what enter opens, for the key hints; empty
	// says "open".
	openWhat string
	// paneRows is how many lines under the table the screen keeps for pane,
	// when the terminal is tall enough, and pane draws them: what the selected
	// row holds, or a summary of the rows loaded.
	paneRows int
	pane     func(c *ctx, l listScreen, sel *row) []string
	// live makes the list fetch its first page again on a timer.
	live bool
	// watch, when set, is the tenant whose event stream the list follows: each
	// event makes the list fetch its first page again, so rows appear as
	// things happen, with the timer as the fallback. The stream is a call the
	// screen does not wait for; leaving the screen stops it.
	watch string
	// watchTypes, when set, are the only event types the list follows: a
	// list that reads many pages again on each event asks only for the
	// events that change what it shows.
	watchTypes []v1.EventType
	// cursor is where the event stream follows from, and following says a
	// stream is open.
	evCursor  string
	following bool
	// pin says the page on its way is a refresh the list made by itself.
	pin bool
	// seek is a name the list selects when the rows next come: the row a
	// change just made, found by any cell that holds it whole.
	seek string
	// seekOpen opens the row seek finds, as enter would: a jump of the bar to
	// one thing by its name.
	seekOpen bool
	// ticking says the refresh timer is armed: its chain of ticks is one, kept
	// going by each tick, so a list never has two.
	ticking bool
	// gate holds back the reads events cause, so none is lost or doubled.
	gate eventGate
	// updated is when the rows last came from the server.
	updated time.Time
	// topic is the list's help page.
	topic topic
	// purpose, when set, is what the screen says it is for in place of the
	// text of its place: a list a flow opens in the place of a form has no
	// place of its own.
	purpose string
	// noPane keeps a list without a pane of its own from showing the
	// selected row's cells under the table.
	noPane bool
	// mark, when set, gives the sign drawn before a row's first cell: how the
	// row stands in the selection. Empty draws nothing.
	mark func(c *ctx, r row) string
	// onMsg handles a message only this list knows, such as a new audit filter.
	onMsg   func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool)
	actions []action
}

// helpTopic is the list's help page.
func (l listScreen) helpTopic() topic { return l.topic }

// ownPurpose is what the list says it is for when its place does not.
func (l listScreen) ownPurpose() string { return l.purpose }

// isLive says whether the list refreshes itself: on a timer or from events.
func (l listScreen) isLive() bool { return l.live || l.watch != "" }

// refreshedAt is when the rows last came from the server.
func (l listScreen) refreshedAt() time.Time { return l.updated }

// visible is the indexes of the rows the filter lets through.
func (l listScreen) visible() []int {
	idx := make([]int, 0, len(l.rows))
	needle := strings.ToLower(l.filter)
	for i, r := range l.rows {
		if needle == "" || strings.Contains(strings.ToLower(strings.Join(r.cells, " ")), needle) {
			idx = append(idx, i)
		}
	}
	return idx
}

// selected is the row under the cursor, if there is one.
func (l listScreen) selected() (row, bool) {
	vis := l.visible()
	if l.cursor < 0 || l.cursor >= len(vis) {
		return row{}, false
	}
	return l.rows[vis[l.cursor]], true
}

// reserved is how many lines under the table the screen keeps for the note and
// the filter.
func (l listScreen) reserved(c *ctx) int {
	// The last line of every table is its footer: the filter, when there is
	// one, and the row's position.
	n := l.paneRoom(c) + 1
	if l.note != nil {
		var sel *row
		if r, ok := l.selected(); ok {
			sel = &r
		}
		n += len(l.noteLines(c, sel))
	}
	return n
}

// maxNoteRows is the most lines the note about the selected row takes.
const maxNoteRows = 2

// noteLines are the lines of the note about the selected row: wrapped at
// spaces, at most maxNoteRows of them, the last ending in an ellipsis when
// the text is longer, and one empty line when there is no row. A note says
// what to do next, which a cut at the edge would lose.
func (l listScreen) noteLines(c *ctx, sel *row) []string {
	if l.note == nil {
		return nil
	}
	text := ""
	if sel != nil {
		text = l.note(*sel)
	}
	lines := fold(clean(text), c.w)
	if len(lines) == 0 {
		return []string{""}
	}
	if len(lines) > maxNoteRows {
		lines = lines[:maxNoteRows]
		lines[maxNoteRows-1] = trunc(lines[maxNoteRows-1]+" "+ellipsis, c.w)
	}
	return lines
}

// paneRoom is how many lines the pane may take: what it asks for, less what
// leaves the table at least seven rows. A list without a pane of its own shows
// the selected row's cells, all of them and uncut, which uses the room a short
// list leaves under its rows and stays three lines when the table is full.
func (l listScreen) paneRoom(c *ctx) int {
	if l.pane != nil {
		return max(min(l.paneRows, c.bodyHeight()-9), 0)
	}
	sel, ok := l.selected()
	if l.noPane || !ok {
		return 0
	}
	lines := paneCardRows(c, rowPairs(l, sel))
	spare := c.bodyHeight() - 1 - len(l.visible()) - 3
	return max(min(lines, max(spare, 3), c.bodyHeight()-9), 0)
}

// rowPane is the pane of a list that has none of its own: each cell of the
// selected row beside its column's name, aligned in a small card, so a value
// the table cut is read whole.
func rowPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	return paneCard(c, l.paneRoom(c), paneTitle(sel), rowPairs(l, *sel))
}

// rowPairs are the cells of a row, each labeled with its column's name in the
// words of a sentence.
func rowPairs(l listScreen, sel row) []pair {
	var ps []pair
	for i, col := range l.cols {
		if i < len(sel.cells) {
			ps = append(ps, pair{columnLabel(col.name), sel.cells[i]})
		}
	}
	return ps
}

// paneTitle names a row in its pane's border: its first cell, which is what
// the row is called.
func paneTitle(sel *row) string {
	if len(sel.cells) == 0 {
		return "selected"
	}
	return sel.cells[0]
}

// columnLabel writes a column's heading as a label: "LAST USED" as "Last
// used", the short names of the archive's words kept in capitals or written
// out.
func columnLabel(name string) string {
	words := strings.Fields(strings.ToLower(name))
	for i, w := range words {
		switch w {
		case "ae", "sop", "vr", "uid", "id":
			words[i] = strings.ToUpper(w)
		case "db":
			words[i] = "database"
		}
	}
	if len(words) == 0 {
		return ""
	}
	if words[0] != strings.ToUpper(words[0]) {
		words[0] = strings.ToUpper(words[0][:1]) + words[0][1:]
	}
	return strings.Join(words, " ")
}

// footer is the last line of a table: the filter being typed or in force on
// the left, and the position of the selected row on the right ("row 12 of
// 340"; "340+" while the server has more).
func (l listScreen) footer(c *ctx) string {
	n := len(l.visible())
	total := num(int64(n))
	if l.next != "" || l.capped {
		total += "+"
	}
	pos := "row " + num(int64(min(l.cursor+1, max(n, 1)))) + " of " + total
	var left string
	if l.filter != "" {
		left = c.st.faint("filter: " + trunc(clean(l.filter), max(c.w-width(pos)-16, 4)) + " (esc clears)")
	}
	if left == "" || width(left)+2+width(pos) > c.w {
		if left != "" {
			return left
		}
		return strings.Repeat(" ", max(c.w-width(pos), 0)) + c.st.faint(pos)
	}
	return left + strings.Repeat(" ", c.w-width(left)-width(pos)) + c.st.faint(pos)
}

// crumb is the list's name in the path.
func (l listScreen) crumb() string { return l.crumbText }

// command is the command that lists the same rows.
func (l listScreen) command(*ctx) string {
	if l.cmdOf != nil {
		return l.cmdOf(l)
	}
	return l.cmd
}

// rowsShown is how many rows fit: the body, less the column headings and the
// reserved lines.
func (l listScreen) rowsShown(c *ctx) int {
	return max(c.bodyHeight()-1-l.reserved(c), 1)
}

// window keeps the cursor on screen: it returns the first row to draw, moving
// the stored one only as far as the cursor needs.
func (l listScreen) window(c *ctx) int {
	rows, n := l.rowsShown(c), len(l.visible())
	top := l.top
	if l.cursor < top {
		top = l.cursor
	}
	if l.cursor >= top+rows {
		top = l.cursor - rows + 1
	}
	return max(min(top, max(n-rows, 0)), 0)
}

// move puts the cursor delta rows away, inside the list, and asks for the next
// page when it comes near the end of what is loaded.
func (l listScreen) move(c *ctx, delta int) (listScreen, tea.Cmd) {
	n := len(l.visible())
	l.cursor = max(min(l.cursor+delta, n-1), 0)
	l.top = l.window(c)
	return l.more(c)
}

// more asks for the next page when the cursor is within pageAhead of the end of
// the loaded rows and the server has more. Only one page is asked for at a
// time.
func (l listScreen) more(c *ctx) (listScreen, tea.Cmd) {
	if l.next == "" || l.loading || l.cursor < len(l.visible())-pageAhead {
		return l, nil
	}
	l.loading = true
	return l, l.fetch(c, l, l.next)
}

// key applies a key press.
func (l listScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	name := k.String()
	switch name {
	case "up":
		return l.move(c, -1)
	case "down":
		return l.move(c, 1)
	case "pgup":
		return l.move(c, -(l.rowsShown(c) - 1))
	case "pgdown":
		return l.move(c, l.rowsShown(c)-1)
	case "home":
		return l.move(c, -len(l.rows))
	case "end":
		return l.move(c, len(l.rows))
	case "tab":
		if acts := l.rowActions(); len(acts) > 0 {
			return l, push(newRowMenu(c, l, acts), nil)
		}
		return l, nil
	case "esc":
		if l.filter != "" {
			l.filter, l.cursor, l.top = "", 0, 0
			return l, nil
		}
		return l, back(false, "")
	case "ctrl+r":
		return l.reload(c)
	case "enter":
		if r, ok := l.selected(); ok && l.open != nil {
			return l, l.open(c, l, r)
		}
		return l, nil
	}
	for _, a := range l.actions {
		if a.key != name || !sharedLetters[name] {
			continue
		}
		var ref any
		if r, ok := l.selected(); ok {
			ref = r.ref
		} else if a.needsRow {
			return l, nil
		}
		return l, a.do(c, l, ref)
	}
	return l, nil
}

// rowActions are the list's actions the menu over its row offers: those that
// need no row always, those that do when a row is selected.
func (l listScreen) rowActions() []action {
	_, has := l.selected()
	var out []action
	for _, a := range l.actions {
		if !a.needsRow || has {
			out = append(out, a)
		}
	}
	return out
}

// placeHelp names the actions of the list that have no letter of their own on
// the screen, for its help page: each is reached by tab, which opens the menu
// of the row's actions.
func (l listScreen) placeHelp() []placeEntry {
	var out []placeEntry
	for _, a := range orderActions(l.actions) {
		if !sharedLetters[a.key] {
			out = append(out, placeEntry{a.key, a.help, "tab", "choose it in the menu"})
		}
	}
	return out
}

// filters says the screen is a list, whose rows the bar narrows as it is
// typed.
func (l listScreen) filters() bool { return true }

// currentFilter is the filter in force, which esc on the bar puts back.
func (l listScreen) currentFilter() string { return l.filter }

// editing is false: the bar takes the text typed over a list.
func (l listScreen) editing() bool { return false }

// keys lists the keys of the list.
func (l listScreen) keys() []keyHelp {
	ks := []keyHelp{{"up/down", "move"}}
	if l.open != nil {
		what := l.openWhat
		if what == "" {
			what = "open"
		}
		ks = append(ks, keyHelp{"enter", what})
	}
	// Over a list the bar's first offer filters the rows as they are typed,
	// so "/" is named for what it does here first.
	ks = append(ks, keyHelp{"/", "filter"})
	for _, a := range l.actions {
		if sharedLetters[a.key] {
			ks = append(ks, keyHelp{a.key, a.help})
		}
	}
	if len(l.actions) > 0 {
		ks = append(ks, keyHelp{"tab", "actions"})
	}
	return append(ks, keyHelp{"esc", "back"})
}

// title is the heading with the count of rows: "100+" while the server has
// more, the exact number once the last page is in.
func (l listScreen) title(*ctx) string {
	count := "loading"
	if l.loaded {
		count = countText(len(l.rows), l.next != "" || l.capped)
	}
	if l.filter != "" {
		count = strconv.Itoa(len(l.visible())) + " of " + count + ", matching \"" + clean(l.filter) + "\""
	}
	return l.heading + "  [" + count + "]"
}

// countText says how many rows there are: "3 rows", or "100+ rows" while more
// remain.
func countText(n int, more bool) string {
	s := strconv.Itoa(n)
	if more {
		s += "+"
	}
	if n == 1 && !more {
		return s + " row"
	}
	return s + " rows"
}
