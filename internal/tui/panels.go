// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
)

// This file draws the program's dashboards: bordered panels of aligned rows,
// set two side by side when the terminal is wide enough and one under the
// other when it is not. Every panel is characters only, so it reads without
// color, and every bar carries its number beside it.

// twoColumnWidth is the narrowest terminal on which panels stand two side by
// side: each then has at least 38 cells, enough for a name, a bar and its
// percentage on one line. Below it they stand one under the other.
const twoColumnWidth = 78

// panelGap is the space between two panels side by side.
const panelGap = 2

// panelSpec is one panel of a dashboard: its title, and its lines for an inner
// width, so the same panel can be drawn half the screen wide or whole.
type panelSpec struct {
	title string
	lines func(inner int) []string
	// wide makes the panel take the whole width even when panels stand two
	// side by side: it holds values that do not break, such as UIDs and
	// checksums, which half the screen would cut.
	wide bool
	// need is the inner width the panel's longest unbreakable value asks
	// for; where half the screen is narrower the panel takes the whole width
	// rather than cut it.
	need int
}

// fitsHalf says whether a panel can stand beside another in a half of inner
// cells: it is not wide and its longest value fits.
func (p panelSpec) fitsHalf(inner int) bool { return !p.wide && p.need <= inner }

// labeledLines draws pairs as aligned rows within w cells: each label padded to
// the widest, two spaces, then its value, wrapped under itself when it is
// longer than the room left. The value of a state label gets its dot and its
// color; the word is always there. A list of rows or bars belongs under the
// rows, in its panel's own lines, not in a value.
func labeledLines(c *ctx, ps []pair, w int) []string {
	labelW := 0
	for _, p := range ps {
		labelW = max(labelW, width(clean(p.label)))
	}
	// Two spaces part a label from its value.
	const sep = 2
	valueW := max(w-labelW-sep, 10)
	// Labels so long that their values would have only a sliver of the width
	// (a storage named in a label, an element's path) stand each on its own
	// line, the value under it, rather than squeezing every value thin.
	stacked := labelW > 0 && w-labelW-sep < min(20, w*2/3)
	var out []string
	for _, p := range ps {
		label := clean(p.label)
		value := clean(p.value)
		toned := tonedLabel(label)
		if toned {
			value = withDot(value)
		}
		long := longestWord(value) > valueW && longestWord(value) <= w-sep
		if stacked || long {
			// A word too long for the room beside the label (a UID, a
			// checksum), or a label too long to leave room, puts the value on
			// the lines under the label, where it fits whole.
			if label != "" {
				out = append(out, c.st.bold(trunc(label, w)))
			}
			for _, v := range fold(value, max(w-sep, 1)) {
				out = append(out, strings.TrimRight(strings.Repeat(" ", sep)+v, " "))
			}
			continue
		}
		wrapped := fold(value, valueW)
		for i, v := range wrapped {
			head := strings.Repeat(" ", labelW+sep)
			if i == 0 {
				head = c.st.bold(label) + strings.Repeat(" ", labelW+sep-width(label))
				if toned {
					v = c.st.state(v)
				}
			}
			if label == "" && labelW == 0 {
				// Rows with no label at all are plain lines; a row without a
				// label among labeled ones continues the list above it, under
				// its values.
				head = ""
			}
			out = append(out, strings.TrimRight(head+v, " "))
		}
	}
	return out
}

// longestWord is how many cells the longest run of text without a space
// takes.
func longestWord(s string) int {
	n := 0
	for _, f := range strings.Fields(s) {
		n = max(n, width(f))
	}
	return n
}

// fold breaks text into lines of at most n cells: each line of it that fits is
// kept as it is, its spacing and its bars' alignment with it, and only a line
// too long is wrapped at spaces. It gives at least one line.
func fold(text string, n int) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if width(line) <= n {
			out = append(out, line)
			continue
		}
		out = append(out, wrap(line, n)...)
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// panelLines draws one panel outer cells wide: its title in the top edge and
// its lines inside, each wrapped to the inner width with a cell of margin on
// both sides, and padded with empty lines to rows when rows is larger.
func panelLines(c *ctx, outer int, p panelSpec, rows int) []string {
	body := panelBody(p, outer)
	for len(body) < rows {
		body = append(body, "")
	}
	return card(c, outer, p.title, body)
}

// panelBody is a panel's lines at an outer width, a line too long for it
// wrapped under its own indent, so the border never cuts a word.
func panelBody(p panelSpec, outer int) []string {
	inner := max(outer-4, 1)
	var body []string
	for _, l := range p.lines(inner) {
		if width(l) <= inner {
			body = append(body, l)
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " "))
		body = append(body, hangLines(strings.Repeat(" ", indent), l[indent:], inner)...)
	}
	return body
}

// panelHeight is how many lines a panel's body takes at an outer width.
func panelHeight(p panelSpec, outer int) int { return len(panelBody(p, outer)) }

// hangLines puts head before text and wraps text within inner cells, each
// line after the first indented under the first word of text, as a label's
// value or a dot's words hang under themselves.
func hangLines(head, text string, inner int) []string {
	hw := width(head)
	parts := fold(text, max(inner-hw, 8))
	out := make([]string, len(parts))
	for i, p := range parts {
		if i == 0 {
			out[i] = head + p
			continue
		}
		out[i] = strings.Repeat(" ", hw) + p
	}
	return out
}

// panelGrid lays panels out within w cells: two to a row, of the same height,
// when the terminal is at least twoColumnWidth wide, and one under the other,
// each the whole width, when it is narrower. A wide panel always takes a row
// of its own.
func panelGrid(c *ctx, panels []panelSpec, w int) []string {
	if w < twoColumnWidth {
		var out []string
		for _, p := range panels {
			out = append(out, panelLines(c, w, p, 0)...)
		}
		return out
	}
	left := (w - panelGap) / 2
	right := w - panelGap - left
	var out []string
	for len(panels) > 0 {
		if len(panels) == 1 || !panels[0].fitsHalf(left-4) || !panels[1].fitsHalf(right-4) {
			// A panel left over, or one too wide to share, takes the whole
			// width rather than half of it.
			out = append(out, panelLines(c, w, panels[0], 0)...)
			panels = panels[1:]
			continue
		}
		a, b := panels[0], panels[1]
		rows := max(panelHeight(a, left), panelHeight(b, right))
		out = append(out, sideBySide(panelLines(c, left, a, rows), panelLines(c, right, b, rows), left)...)
		panels = panels[2:]
	}
	return out
}

// sideBySide joins two panels' lines into one block, the left padded to lw
// cells and set off from the right by panelGap.
func sideBySide(left, right []string, lw int) []string {
	return sideBySideGap(left, right, lw, panelGap)
}

// keyColumn is one group of keys of a screen: its heading and each key with
// what it opens.
type keyColumn struct {
	heading string
	keys    []keyHelp
	// mark is one more than the index of the selected key of the group, the
	// one enter does; zero when none of its keys is selected.
	mark int
}

// entryWidth is the cells a key of a group takes: the gutter that holds the
// selection's marker, the key and its words.
func entryWidth(k keyHelp) int {
	if k.key == "" {
		return width(selMarker) + width(k.what)
	}
	return width(selMarker) + width(k.key) + 1 + width(k.what)
}

// keyColumns draws groups of keys as headed columns within w cells, as many to
// a row as fit, each column as wide as its widest entry, the key bold beside
// its word, so a person series down a group for what they came to do.
func keyColumns(c *ctx, groups []keyColumn, w int) []string {
	var cols [][]string
	var widths []int
	for _, g := range groups {
		if len(g.keys) == 0 {
			continue
		}
		cw := width(g.heading)
		for _, k := range g.keys {
			cw = max(cw, entryWidth(k))
		}
		cw = min(cw, w)
		lines := []string{c.st.bold(g.heading), strings.Repeat("─", cw)}
		for j, k := range g.keys {
			lines = append(lines, entryText(c, k, j+1 == g.mark, cw))
		}
		cols = append(cols, lines)
		widths = append(widths, cw)
	}
	var out []string
	for start := 0; start < len(cols); {
		end, used := start, 0
		for end < len(cols) {
			add := widths[end]
			if end > start {
				add += 3
			}
			if end > start && used+add > w {
				break
			}
			used += add
			end++
		}
		block := cols[start]
		bw := widths[start]
		for i := start + 1; i < end; i++ {
			block = sideBySideGap(block, cols[i], bw, 3)
			bw += 3 + widths[i]
		}
		if start > 0 {
			out = append(out, "")
		}
		out = append(out, block...)
		start = end
	}
	return out
}

// keyRows draws groups of keys one group to a line within w cells: the bold
// heading, then each key bold beside its word, wrapped between keys and never
// inside one, under the first key.
func keyRows(c *ctx, groups []keyColumn, w int) []string {
	headW := 0
	for _, g := range groups {
		if len(g.keys) > 0 {
			headW = max(headW, width(g.heading))
		}
	}
	var out []string
	for _, g := range groups {
		if len(g.keys) == 0 {
			continue
		}
		head := c.st.bold(padRight(g.heading, headW)) + "  "
		cur, curW := head, headW+2
		for i, k := range g.keys {
			ew := entryWidth(k)
			entry := entryText(c, k, i+1 == g.mark, max(w-headW-2, ew))
			if i > 0 && curW+1+ew > w {
				out = append(out, cur)
				cur, curW = strings.Repeat(" ", headW+2), headW+2
			} else if i > 0 {
				cur, curW = cur+" ", curW+1
			}
			cur, curW = cur+entry, curW+ew
		}
		out = append(out, cur)
	}
	return out
}

// sideBySideGap joins two blocks of lines into one, the left padded to lw
// cells and set off from the right by gap cells.
func sideBySideGap(left, right []string, lw, gap int) []string {
	n := max(len(left), len(right))
	out := make([]string, 0, n)
	for i := range n {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out = append(out, strings.TrimRight(padRight(l, lw)+strings.Repeat(" ", gap)+r, " "))
	}
	return out
}

// paneCard draws what a list says about its selected row: aligned rows of
// labels and values in a small bordered card titled after the row, as wide as
// its widest line, when room holds it whole; with less room the rows alone,
// without the border, so nothing the card would say is lost to its edges.
func paneCard(c *ctx, room int, title string, ps []pair) []string {
	rows := labeledLines(c, ps, max(c.w-4, 10))
	if len(rows)+2 > room {
		if len(rows) < room {
			// The row's name still heads its lines when one more fits.
			return append([]string{c.st.bold(trunc(clean(title), c.w))}, rows...)
		}
		return rows
	}
	inner := width(title) + 4
	for _, r := range rows {
		inner = max(inner, width(r)+2)
	}
	return card(c, min(inner+2, c.w), title, rows)
}

// paneCardRows is how many lines paneCard takes for pairs when it has the room
// for its border.
func paneCardRows(c *ctx, ps []pair) int {
	return len(labeledLines(c, ps, max(c.w-4, 10))) + 2
}
