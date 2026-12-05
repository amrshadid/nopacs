// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file draws a pixel template as text and checks its rectangles as they
// are written. The drawing is a sketch to see where the rectangles sit on the
// frame, never the truth: the regions a trial answers are what the engine
// fills, and the screens that show a drawing say so.

// The bounds a template's rectangles keep (PS3.3 C.7.6.3.1.1 gives Rows and
// Columns as 16-bit values, so a side is at most 65535).
const (
	maxTemplateSide  = 65535
	maxTemplateRects = 64
	outlineMaxWidth  = 60
	outlineMaxHeight = 20
)

// outlineMarks are the symbols a rectangle's number is drawn as: its number
// up to 9, then letters, then three more signs, enough for the 64 a template
// holds.
const outlineMarks = "123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz@#%"

// box is a rectangle of the frame in the image's own pixels from its top
// left corner: x0 and y0 are the first pixel it covers, x1 and y1 the first
// pixel past it.
type box struct{ x0, y0, x1, y1 int }

// boxOf resolves a rectangle measured from the edges it names to pixels from
// the top left corner of a frame of rows by columns, as the engine fills it.
func boxOf(r *v1.PixelRectangle, rows, columns int) box {
	x, y, w, h := int(r.GetX()), int(r.GetY()), int(r.GetWidth()), int(r.GetHeight())
	b := box{x0: x, y0: y, x1: x + w, y1: y + h}
	if r.GetFromRight() {
		b.x0, b.x1 = columns-x-w, columns-x
	}
	if r.GetFromBottom() {
		b.y0, b.y1 = rows-y-h, rows-y
	}
	return b
}

// rectProblem says what is wrong with a rectangle on a frame of rows by
// columns, or "" when it is as the server takes it: a position of at least 0,
// a side of 1 to 65535, and the whole rectangle inside the frame, measured
// from the edge it names. A frame not yet known (rows or columns zero) is not
// checked for fit.
func rectProblem(r *v1.PixelRectangle, rows, columns int) string {
	switch {
	case r.GetX() < 0 || r.GetY() < 0:
		return "a position cannot be negative"
	case r.GetWidth() < 1 || r.GetWidth() > maxTemplateSide:
		return "the width is 1 to 65535"
	case r.GetHeight() < 1 || r.GetHeight() > maxTemplateSide:
		return "the height is 1 to 65535"
	case rows < 1 || columns < 1:
		return ""
	}
	b := boxOf(r, rows, columns)
	switch {
	case b.x0 < 0 || b.x1 > columns:
		return fmt.Sprintf("it reaches past the %d columns of the image", columns)
	case b.y0 < 0 || b.y1 > rows:
		return fmt.Sprintf("it reaches past the %d rows of the image", rows)
	}
	return ""
}

// rectsProblem is the first problem of a template's rectangles, in words that
// name the rectangle, or "" when there are 1 to 64 and each fits.
func rectsProblem(rs []*v1.PixelRectangle, rows, columns int) string {
	if len(rs) == 0 {
		return "a template needs at least one rectangle"
	}
	if len(rs) > maxTemplateRects {
		return "a template holds at most 64 rectangles"
	}
	for i, r := range rs {
		if p := rectProblem(r, rows, columns); p != "" {
			return fmt.Sprintf("rectangle %d: %s", i+1, p)
		}
	}
	return ""
}

// outlineSize is how many cells the outline of a frame takes: at most 60 by
// 20, in the proportions of the frame with a cell about twice as tall as it
// is wide, as a terminal draws one.
func outlineSize(rows, columns int) (w, h int) {
	if rows < 1 || columns < 1 {
		return 0, 0
	}
	w = min(columns, outlineMaxWidth)
	h = max(1, (rows*w+columns)/(2*columns))
	if h > outlineMaxHeight {
		h = outlineMaxHeight
		w = min(columns, max(1, (columns*h*2+rows/2)/rows))
	}
	return min(w, outlineMaxWidth), h
}

// templateOutline draws the frame of rows by columns with each rectangle
// filled by its number, a cell that two rectangles share marked with *. A
// rectangle that fits in less than a cell still fills the cell it touches, so
// none vanishes. The lines hold the frame only; outlineBoxes lists the pixel
// boxes under it. A frame of unknown size is not drawn.
func templateOutline(rs []*v1.PixelRectangle, rows, columns int) []string {
	w, h := outlineSize(rows, columns)
	if w == 0 {
		return []string{"the image's size is not known yet, so no outline is drawn"}
	}
	cells := make([][]rune, h)
	for y := range cells {
		cells[y] = []rune(strings.Repeat("·", w))
	}
	for i, r := range rs {
		if rectProblem(r, rows, columns) != "" {
			continue
		}
		b := boxOf(r, rows, columns)
		mark := []rune(outlineMarks)[min(i, len(outlineMarks)-1)]
		for cy := b.y0 * h / rows; cy <= (b.y1*h-1)/rows && cy < h; cy++ {
			for cx := b.x0 * w / columns; cx <= (b.x1*w-1)/columns && cx < w; cx++ {
				if cells[cy][cx] == '·' {
					cells[cy][cx] = mark
				} else {
					cells[cy][cx] = '*'
				}
			}
		}
	}
	lines := []string{"┌" + strings.Repeat("─", w) + "┐"}
	for _, row := range cells {
		lines = append(lines, "│"+string(row)+"│")
	}
	lines = append(lines, "└"+strings.Repeat("─", w)+"┘")
	return lines
}

// outlineBoxes lists each rectangle as the pixels it covers from the image's
// top left corner, after the edges it is measured from are resolved, with the
// symbol the outline draws it as. A rectangle that does not fit says so in
// place of its box.
func outlineBoxes(rs []*v1.PixelRectangle, rows, columns int) []string {
	out := make([]string, 0, len(rs))
	for i, r := range rs {
		mark := string([]rune(outlineMarks)[min(i, len(outlineMarks)-1)])
		if p := rectProblem(r, rows, columns); p != "" {
			out = append(out, mark+"  "+p)
			continue
		}
		b := boxOf(r, rows, columns)
		out = append(out, fmt.Sprintf("%s  columns %d to %d, rows %d to %d  (%d by %d pixels; %s)", mark, b.x0, b.x1-1, b.y0, b.y1-1,
			b.x1-b.x0, b.y1-b.y0, cornerWords(r)))
	}
	return out
}

// cornerWords says which edges a rectangle's position is measured from.
func cornerWords(r *v1.PixelRectangle) string {
	h, v := "left", "top"
	if r.GetFromRight() {
		h = "right"
	}
	if r.GetFromBottom() {
		v = "bottom"
	}
	return "measured from the " + v + " " + h
}

// outlineLegend is the note every drawing carries under it.
func outlineLegend(rows, columns int) []string {
	w, h := outlineSize(rows, columns)
	if w == 0 {
		return nil
	}
	return []string{
		fmt.Sprintf("a sketch: each cell is about %d by %d pixels, * is where two rectangles meet; the preview's regions are what is filled", max(columns/w, 1), max(rows/h, 1)),
	}
}

// sameBoxes says whether two sets of rectangles cover the same pixels of a
// frame, each resolved from its own edges and compared as sets: the outline
// of a template against the regions a trial filled.
func sameBoxes(a, b []*v1.PixelRectangle, rows, columns int) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[box]int{}
	for _, r := range a {
		seen[boxOf(r, rows, columns)]++
	}
	for _, r := range b {
		k := boxOf(r, rows, columns)
		if seen[k] == 0 {
			return false
		}
		seen[k]--
	}
	return true
}

// bandRect is a band across the whole width of a frame, n pixels high, at the
// top or the bottom: the rectangle most burned-in text sits in.
func bandRect(columns, n int, bottom bool) *v1.PixelRectangle {
	return &v1.PixelRectangle{X: 0, Y: 0, Width: int32(columns), Height: int32(n), FromBottom: bottom} //nolint:gosec // G115: checked against the frame by the caller.
}
