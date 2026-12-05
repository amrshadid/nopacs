// SPDX-License-Identifier: Apache-2.0

// Package brand draws NoPACs's mark in characters: an N and a P sharing one
// stem, solid above the middle, hatched below it, with a dash-dot line across
// the middle like the section line of a technical drawing. It is the terminal
// form of the mark on the documentation site, kept in one place so the
// interactive program and the server draw the same shapes.
//
// The shapes carry the mark by themselves: solid blocks above, light hatch
// below, a dashed line between. Color is only an addition, passed in by the
// caller, so a terminal without color, or NO_COLOR, loses nothing.
package brand

import (
	"strings"
	"unicode/utf8"
)

// Name is the product's name as it is written.
const Name = "NoPACs"

// Tagline says in words what the product is.
const Tagline = "medical imaging archive"

// Paint says how the parts of the mark are given emphasis. A nil function
// leaves its part as plain characters.
type Paint struct {
	// Section paints the dash-dot line across the middle, red in the logo.
	Section func(string) string
	// Name paints the name written beside the mark.
	Name func(string) string
}

// ANSI paints with escape sequences: the section line in red and the name in
// bold. It is for a program that has no styling library of its own and has
// already decided that a terminal with color is the reader.
var ANSI = Paint{
	Section: func(s string) string { return "\x1b[31m" + s + "\x1b[0m" },
	Name:    func(s string) string { return "\x1b[1m" + s + "\x1b[0m" },
}

// Width is how many terminal cells wide the mark is, not counting anything
// written beside it.
func Width() int { return markWidth }

// Height is how many lines the mark takes.
func Height() int { return len(above) + 1 + len(below) }

// Lines draws the mark, one string per line, every line the same width in
// cells before painting. The text of side, if any, is written to the right of
// the mark starting on its second line, so the name sits beside the top of
// the letters; lines of side past the mark's height are dropped. The first
// line of side is the name and is painted with Paint.Name.
func Lines(p Paint, side ...string) []string {
	rows := make([]string, 0, Height())
	rows = append(rows, above...)
	rows = append(rows, "")
	rows = append(rows, below...)
	mid := len(above)
	out := make([]string, len(rows))
	for i, r := range rows {
		body := r + strings.Repeat(" ", Width()-utf8.RuneCountInString(r))
		if i == mid {
			body = paint(p.Section, section)
		}
		if i >= 1 && i-1 < len(side) {
			text := side[i-1]
			if i == 1 {
				text = paint(p.Name, text)
			}
			body += "   " + text
		}
		out[i] = strings.TrimRight(body, " ")
	}
	return out
}

// paint applies f to s, or returns s when f is nil.
func paint(f func(string) string, s string) string {
	if f == nil {
		return s
	}
	return f(s)
}
