// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// timeCell says a cell holds a time as the program writes one: the date first,
// as 2026-12-06, then the time and its offset or a few words. Such a cell is
// never cut: half a time says nothing, so its column is as wide as its widest
// cell, whatever the column's maximum.
func timeCell(s string) bool {
	if len(s) < 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) == 10 || s[10] == ' ' || s[10] == 'T'
}

// layout works out the width of each column for a width in cells. Each column
// takes the width of its widest cell up to its maximum, a column of times its
// widest cell whole. When they do not fit, the columns after the first are cut
// first, the one with the most to give first, down to its minimum; when they
// still do not fit the last columns are left out, one at a time, and the rest
// take their widths again; only a first column left alone is cut. The first
// column is the row's name, so it keeps its width longest. Room that is left
// over goes to the columns that were cut, the first before the others. It
// returns the widths of the columns that are shown.
func layout(cols []column, rows []row, avail int) []int {
	natural := make([]int, len(cols))
	least := make([]int, len(cols))
	full := make([]int, len(cols))
	for i, col := range cols {
		widest, times := width(col.name), false
		for _, r := range rows {
			if i < len(r.cells) {
				widest = max(widest, width(r.cells[i]))
				times = times || timeCell(r.cells[i])
			}
		}
		full[i] = widest
		natural[i] = widest
		if col.max > 0 && !times {
			natural[i] = min(widest, col.max)
		}
		natural[i] = max(natural[i], col.min)
		least[i] = col.min
		if times {
			least[i] = natural[i]
		}
		least[i] = min(least[i], natural[i])
	}
	for shown := len(cols); shown > 0; shown-- {
		w := slices.Clone(natural[:shown])
		sum := func() int {
			total := 2 * (shown - 1)
			for _, x := range w {
				total += x
			}
			return total
		}
		for sum() > avail {
			best := -1
			for i := 1; i < shown; i++ {
				if w[i]-least[i] > 0 && (best < 0 || w[i]-least[i] > w[best]-least[best]) {
					best = i
				}
			}
			if best < 0 {
				break
			}
			w[best] -= min(sum()-avail, w[best]-least[best])
		}
		if sum() > avail && shown > 1 {
			continue
		}
		if sum() > avail {
			// Only the first column is left: it is cut, never below its minimum.
			w[0] = max(w[0]-(sum()-avail), min(least[0], avail))
		}
		for i := range w {
			if spare := avail - sum(); spare > 0 && w[i] < full[i] {
				w[i] += min(spare, full[i]-w[i])
			}
		}
		return w
	}
	return nil
}

// view draws the list: the column headings, the rows in the window with the
// selected one marked, the note about it, and the filter.
func (l listScreen) view(c *ctx) []string {
	body := c.bodyHeight()
	if !l.loaded {
		if l.loading {
			return []string{c.st.faint("loading")}
		}
		return loadFailure(c, l.loadErr)
	}
	vis := l.visible()
	if len(vis) == 0 {
		msg := l.empty
		if l.filter != "" {
			msg = "no loaded row matches the filter"
			if l.next != "" {
				msg += "; the server has more, which the filter has not seen: move down to load them"
			}
		}
		// The message wraps at spaces rather than being cut: it says what to
		// do next, which a cut would lose.
		var lines []string
		for _, m := range fold(msg, c.w) {
			lines = append(lines, c.st.faint(m))
		}
		tail := l.tail(c, nil, body-len(lines))
		for len(lines) < body-len(tail) {
			lines = append(lines, "")
		}
		return append(lines, tail...)
	}
	widths := layout(l.cols, l.measured(c), c.w-2)
	lines := make([]string, 0, body)
	head := make([]string, len(widths))
	for i, w := range widths {
		head[i] = fitCell(l.cols[i].name, w)
	}
	lines = append(lines, c.st.bold("  "+strings.Join(head, "  ")))
	rows := l.rowsShown(c)
	top := l.window(c)
	for i := top; i < min(top+rows, len(vis)); i++ {
		r := l.rows[vis[i]]
		cells := make([]string, len(widths))
		for j, w := range widths {
			cells[j] = fitCell(r.cells[j], w)
			if toned(l.cols[j].name) && i != l.cursor {
				cells[j] = c.st.state(cells[j])
			}
		}
		if l.mark != nil && len(cells) > 0 {
			if m := l.mark(c, r); m != "" {
				cells[0] = fitCell(m+" "+r.cells[0], widths[0])
			}
		}
		line := "  " + strings.Join(cells, "  ")
		if i == l.cursor {
			line = c.st.reverse(fit("> "+line[2:], c.w))
		}
		lines = append(lines, line)
	}
	sel, _ := l.selected()
	under, _ := l.tailParts(c, &sel, body-len(lines))
	last := []string{l.footer(c)}
	if len(under) > 0 && len(lines)+1+len(under)+len(last) <= body {
		// What the row holds sits right under the rows, set off by a blank line,
		// and the filter stays on the last line.
		lines = append(lines, "")
	} else {
		for len(lines) < 1+rows {
			lines = append(lines, "")
		}
	}
	lines = append(lines, under...)
	for len(lines) < body-len(last) {
		lines = append(lines, "")
	}
	return append(lines, last...)
}

// tail draws the lines under the table: the note about the selected row and the
// filter being typed or in force.
func (l listScreen) tail(c *ctx, sel *row, room int) []string {
	top, bottom := l.tailParts(c, sel, room)
	return append(top, bottom...)
}

// tailParts is tail in two parts: the note and the pane about the selected row,
// and the filter, which belongs on the last line of the body.
func (l listScreen) tailParts(c *ctx, sel *row, room int) (top, bottom []string) {
	var out []string
	if l.note != nil && room > len(out) {
		for _, line := range l.noteLines(c, sel) {
			out = append(out, c.st.faint(line))
		}
	}
	if room := l.paneRoom(c); room > 0 {
		paneFn := l.pane
		if paneFn == nil {
			paneFn = rowPane
		}
		lines := paneFn(c, l, sel)
		for i := range room {
			text := ""
			if i < len(lines) {
				text = lines[i]
			}
			out = append(out, text)
		}
	}
	top = out
	if l.filter != "" && room > len(out) {
		bottom = append(bottom, c.st.faint(trunc("filter: "+clean(l.filter)+" (esc clears)", c.w)))
	}
	return top, bottom
}

// loadFailure says why a list did not load, in the server's own words, and
// whether asking again can help: a refusal or a bad request is answered the
// same every time, while a server that did not answer may be reached on the
// next try. Text from the server is cleaned and folded, never cut.
func loadFailure(c *ctx, err error) []string {
	if err == nil {
		return []string{"could not load the list; ctrl+r tries again"}
	}
	var lines []string
	for _, m := range fold("could not load the list: "+refusalLine(err), c.w) {
		lines = append(lines, c.st.bad(m))
	}
	hint := "ctrl+r asks again; the server did not answer, so a later try may work"
	if !retryCanHelp(err) {
		hint = "asking again gives the same answer (ctrl+r will not fix this); esc goes back"
	}
	for _, m := range fold(hint, c.w) {
		lines = append(lines, c.st.faint(m))
	}
	return lines
}

// retryCanHelp says whether the same request may succeed later: not after a
// refusal, a request the server found wrong, a thing that is not there or a
// state that must change first.
func retryCanHelp(err error) bool {
	switch fault.KindOf(err) {
	case fault.Denied, fault.Unauthenticated, fault.Invalid, fault.NotFound, fault.Conflict, fault.Precondition, fault.OutOfRange, fault.DataLoss:
		return false
	}
	return true
}

// measured are the rows as they are drawn, for the widths of the columns: a
// row marked for the selection has its sign before its first cell, and the
// column takes the room for it, so a name is never cut by its own mark.
func (l listScreen) measured(c *ctx) []row {
	if l.mark == nil {
		return l.rows
	}
	out := make([]row, len(l.rows))
	for i, r := range l.rows {
		out[i] = r
		if m := l.mark(c, r); m != "" && len(r.cells) > 0 {
			out[i].cells = append([]string{m + " " + r.cells[0]}, r.cells[1:]...)
		}
	}
	return out
}
