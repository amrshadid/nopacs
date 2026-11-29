package tui

import (
	"strings"
)

// layout works out the width of each column for a width in cells: each takes
// the width of its widest cell up to its maximum, and when they do not fit, the
// one with the most to give is cut first, down to its minimum; the last columns
// are left out only when every column is at its minimum. It returns the widths
// of the columns that are shown.
func layout(cols []column, rows []row, avail int) []int {
	w := make([]int, len(cols))
	for i, col := range cols {
		w[i] = width(col.name)
		for _, r := range rows {
			if i < len(r.cells) {
				w[i] = max(w[i], width(r.cells[i]))
			}
		}
		if col.max > 0 {
			w[i] = min(w[i], col.max)
		}
		w[i] = max(w[i], col.min)
	}
	shown := len(cols)
	for shown > 0 {
		total := 2 * (shown - 1)
		for _, x := range w[:shown] {
			total += x
		}
		if total <= avail {
			break
		}
		best := -1
		for i := range shown {
			if w[i]-cols[i].min > 0 && (best < 0 || w[i]-cols[i].min > w[best]-cols[best].min) {
				best = i
			}
		}
		if best < 0 {
			shown--
			continue
		}
		w[best] -= min(total-avail, w[best]-cols[best].min)
	}
	return w[:shown]
}

// view draws the list: the column headings, the rows in the window with the
// selected one marked, the note about it, and the filter.
func (l listScreen) view(c *ctx) []string {
	body := c.bodyHeight()
	if !l.loaded {
		if l.loading {
			return []string{c.st.faint("loading")}
		}
		return []string{"could not load the list; ctrl+r tries again"}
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
	widths := layout(l.cols, l.rows, c.w-2)
	lines := make([]string, 0, body)
	head := make([]string, len(widths))
	for i, w := range widths {
		head[i] = fitCell(l.cols[i].name, w, rightAligned(l.cols[i].name))
	}
	lines = append(lines, c.st.bold("  "+strings.Join(head, "  ")))
	rows := l.rowsShown(c)
	top := l.window(c)
	for i := top; i < min(top+rows, len(vis)); i++ {
		r := l.rows[vis[i]]
		cells := make([]string, len(widths))
		for j, w := range widths {
			cells[j] = fitCell(r.cells[j], w, rightAligned(l.cols[j].name))
			if toned(l.cols[j].name) && i != l.cursor {
				cells[j] = c.st.state(cells[j])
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
		text := ""
		if sel != nil {
			text = l.note(*sel)
		}
		out = append(out, c.st.faint(trunc(clean(text), c.w)))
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
	if (l.filtering || l.filter != "") && room > len(out) {
		switch {
		case l.filtering:
			text, _ := l.input.render(c.w - 2)
			bottom = append(bottom, "/ "+text)
		default:
			bottom = append(bottom, c.st.faint(trunc("filter: "+clean(l.filter)+" (esc clears)", c.w)))
		}
	}
	return top, bottom
}

// cursorAt puts the terminal's cursor in the filter while it is being typed.
func (l listScreen) cursorAt(c *ctx) (int, int, bool) {
	if !l.filtering {
		return 0, 0, false
	}
	_, col := l.input.render(c.w - 2)
	return 2 + col, c.bodyHeight() - 1, true
}
