// SPDX-License-Identifier: Apache-2.0

package tui

import "strings"

// letterRows is how many lines high the banner's letters are.
const letterRows = 6

// bannerMinWidth is the narrowest terminal the big letters are drawn on: below
// it the name is the plain word.
const bannerMinWidth = 60

// bannerWord is the name the banner draws. The block letters are capitals,
// the shapes a terminal reader knows best; the card under them gives the
// name as it is written.
const bannerWord = "NOPACS"

// bannerFont draws the letters of the name in block characters, six lines
// high, each letter with the shadow on its right and bottom edges. The shapes
// read without color, because they are only characters.
var bannerFont = map[rune][letterRows]string{
	'N': {"███╗   ██╗", "████╗  ██║", "██╔██╗ ██║", "██║╚██╗██║", "██║ ╚████║", "╚═╝  ╚═══╝"},
	'O': {" ██████╗ ", "██╔═══██╗", "██║   ██║", "██║   ██║", "╚██████╔╝", " ╚═════╝ "},
	'P': {"██████╗ ", "██╔══██╗", "██████╔╝", "██╔═══╝ ", "██║     ", "╚═╝     "},
	'A': {" █████╗ ", "██╔══██╗", "███████║", "██╔══██║", "██║  ██║", "╚═╝  ╚═╝"},
	'C': {" ██████╗", "██╔════╝", "██║     ", "██║     ", "╚██████╗", " ╚═════╝"},
	'S': {"███████╗", "██╔════╝", "███████╗", "╚════██║", "███████║", "╚══════╝"},
}

// bannerLines draws a word in the big block letters, each line padded to the
// same width, or nothing when the terminal is narrower than bannerMinWidth or
// the word has a letter the font does not draw; the caller then shows the word
// as it is. The letters touch: each one's shadow is the gap to the next.
func bannerLines(c *ctx, word string) []string {
	if c.w < bannerMinWidth {
		return nil
	}
	rows := make([]string, letterRows)
	for _, r := range word {
		glyph, ok := bannerFont[r]
		if !ok {
			return nil
		}
		for j := range letterRows {
			rows[j] += glyph[j] + " "
		}
	}
	for j := range rows {
		rows[j] = "  " + c.st.bold(strings.TrimRight(rows[j], " "))
	}
	return rows
}

// card draws a small bordered box, outer cells wide, with a title in its top
// edge and a line for each text. The borders are characters, so it reads
// without color.
func card(c *ctx, outer int, title string, texts []string) []string {
	inner := outer - 2
	if inner < 10 {
		return append([]string{title}, texts...)
	}
	shown := trunc(title, inner-4)
	fill := strings.Repeat("─", max(inner-width(shown)-3, 0))
	lines := []string{"┌─ " + c.st.bold(shown) + " " + fill + "┐"}
	for _, t := range texts {
		lines = append(lines, "│"+fit(" "+t, inner)+"│")
	}
	return append(lines, "└"+strings.Repeat("─", inner)+"┘")
}
