// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// planCount is one line of a plan's numbers: what is counted, how many, and
// the unit after the number ("files", "studies"); empty for none.
type planCount struct {
	label string
	n     int64
	unit  string
}

// planView is what a change will do before it is made: the numbers the
// server's preview (or this program, from the catalog) answered, the bytes
// it moves, notes (what is excluded, what matched nothing, what is held back
// and until when, warnings), a few sample rows, and the preview's token
// when the change is confirmed with one. One renderer draws every plan, so a
// download, a retention rule and a send read alike.
type planView struct {
	heading  string
	counts   []planCount
	bytes    int64
	hasBytes bool
	notes    []string
	// sample is a few rows the change touches, the first its header.
	sample [][]string
	token  string
	// computedHere says no server preview answered: the program counted
	// this from the catalog itself, which may be behind what the server will
	// find when the change runs.
	computedHere bool
}

// planLines draws a plan within w cells: the heading, each count on its own
// line with the numbers starting in one column after the labels (with
// thousands separators), the bytes in a binary unit with the exact count
// beside it, the notes wrapped under a dash, the sample as a table whose
// columns all start at the left, and where the numbers came from.
func planLines(st styler, v planView, w int) []string {
	w = max(w, 20)
	var lines []string
	if v.heading != "" {
		lines = append(lines, st.bold(trunc(clean(v.heading), w)))
	}
	labelW := 0
	for _, c := range v.counts {
		labelW = max(labelW, width(clean(c.label)))
	}
	if v.hasBytes {
		labelW = max(labelW, width("Size"))
	}
	labelW = min(labelW, w/2)
	for _, c := range v.counts {
		val := num(c.n)
		if c.unit != "" {
			val += " " + unitFor(c.n, clean(c.unit))
		}
		lines = append(lines, trunc(padRight(trunc(clean(c.label), labelW), labelW)+"  "+val, w))
	}
	if v.hasBytes {
		val := output.Human(v.bytes)
		if v.bytes >= 1024 {
			val += " (" + num(v.bytes) + " bytes)"
		}
		lines = append(lines, trunc(padRight("Size", labelW)+"  "+val, w))
	}
	if len(v.notes) > 0 {
		lines = append(lines, "")
		for _, n := range v.notes {
			lines = append(lines, hangLines("- ", clean(n), w)...)
		}
	}
	if len(v.sample) > 0 {
		lines = append(lines, "")
		lines = append(lines, sampleTable(st, v.sample, w)...)
	}
	if v.token != "" {
		lines = append(lines, "", st.faint(trunc("preview "+clean(v.token)+": the change is made only as previewed", w)))
	}
	if v.computedHere {
		lines = append(lines, "", st.faint(trunc("counted by this program from the catalog; the server counts again when it runs", w)))
	}
	return lines
}

// sampleTable draws rows as columns that each start at the left, the first
// row the header in bold, every column cut to share w fairly.
func sampleTable(st styler, rows [][]string, w int) []string {
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	widths := make([]int, cols)
	for _, r := range rows {
		for i, cell := range r {
			widths[i] = max(widths[i], width(clean(cell)))
		}
	}
	// Shrink the widest column first until the row fits, gaps of two cells
	// between columns.
	for sumWidths(widths)+2*(cols-1) > w {
		wi := 0
		for i := range widths {
			if widths[i] > widths[wi] {
				wi = i
			}
		}
		if widths[wi] <= 3 {
			break
		}
		widths[wi]--
	}
	out := make([]string, 0, len(rows))
	for ri, r := range rows {
		cells := make([]string, cols)
		for i := range cols {
			cell := ""
			if i < len(r) {
				cell = clean(r[i])
			}
			cells[i] = fit(cell, widths[i])
		}
		line := trunc(strings.TrimRight(strings.Join(cells, "  "), " "), w)
		if ri == 0 {
			line = st.bold(line)
		}
		out = append(out, line)
	}
	return out
}

// sumWidths is the sum of widths.
func sumWidths(widths []int) int {
	n := 0
	for _, x := range widths {
		n += x
	}
	return n
}

// unitFor is a plural unit ("files", "studies") for the number n, in the
// singular when n is one, so a count never reads "1 files".
func unitFor(n int64, unit string) string {
	if n != 1 {
		return unit
	}
	switch {
	case strings.HasSuffix(unit, "ies"):
		return strings.TrimSuffix(unit, "ies") + "y"
	case strings.HasSuffix(unit, "s"):
		return strings.TrimSuffix(unit, "s")
	}
	return unit
}
