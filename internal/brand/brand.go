// SPDX-License-Identifier: Apache-2.0

// Package brand draws nopacs's name in big block letters for a terminal, kept
// in one place so the interactive program and the server draw the same
// shapes. The letters carry the name by themselves, as characters; emphasis
// is only an addition passed in by the caller, so a terminal without color,
// or NO_COLOR, loses nothing.
package brand

import "strings"

// Name is the product's name as it is written.
const Name = "nopacs"

// Tagline says in words what the product is.
const Tagline = "medical imaging archive"

// Rows is how many lines high the block letters are.
const Rows = 6

// word is the name the letters spell. The block letters are capitals, the
// shapes a terminal reader knows best; the text under them gives the name as
// it is written.
const word = "NOPACS"

// font draws the letters of the name in block characters, six lines high,
// each letter with its shadow on the right and bottom edges.
var font = map[rune][Rows]string{
	'N': {"███╗   ██╗", "████╗  ██║", "██╔██╗ ██║", "██║╚██╗██║", "██║ ╚████║", "╚═╝  ╚═══╝"},
	'O': {" ██████╗ ", "██╔═══██╗", "██║   ██║", "██║   ██║", "╚██████╔╝", " ╚═════╝ "},
	'P': {"██████╗ ", "██╔══██╗", "██████╔╝", "██╔═══╝ ", "██║     ", "╚═╝     "},
	'A': {" █████╗ ", "██╔══██╗", "███████║", "██╔══██║", "██║  ██║", "╚═╝  ╚═╝"},
	'C': {" ██████╗", "██╔════╝", "██║     ", "██║     ", "╚██████╗", " ╚═════╝"},
	'S': {"███████╗", "██╔════╝", "███████╗", "╚════██║", "███████║", "╚══════╝"},
}

// ANSI is bold and green, the color of the logo, by escape sequence, for a program that has no styling library
// of its own and has already decided that a terminal with color is the reader.
func ANSI(s string) string { return "\x1b[1;32m" + s + "\x1b[0m" }

// Width is how many terminal cells wide the letters are.
func Width() int {
	n := 0
	for _, r := range word {
		n += len([]rune(font[r][0])) + 1
	}
	return n - 1
}

// Lines draws the name in the block letters, one string per line, each
// painted with paint (nil leaves the characters plain). The letters touch:
// each one's shadow is the gap to the next. Every line is Width cells before
// painting, so a caller can lay the letters out by that width.
func Lines(paint func(string) string) []string {
	rows := make([]string, Rows)
	for _, r := range word {
		for j := range Rows {
			rows[j] += font[r][j] + " "
		}
	}
	for j := range rows {
		rows[j] = strings.TrimSuffix(rows[j], " ")
		if paint != nil {
			rows[j] = paint(rows[j])
		}
	}
	return rows
}
