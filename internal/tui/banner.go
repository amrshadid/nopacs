// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/brand"
)

// bannerMinWidth is the narrowest terminal the mark is drawn on: below it the
// name is the plain word, which the card's title gives.
const bannerMinWidth = 60

// bannerIndent is the margin the mark keeps from the screen's left edge.
const bannerIndent = "  "

// bannerLines draws the mark of the name (internal/brand) with the name beside
// it, or nothing when the terminal is narrower than bannerMinWidth; the caller
// then shows the plain word. The mark's shapes read without color: solid above
// the middle, hatch below, a dash-dot line between. The line is red when
// emphasis is on. The card under the mark says what the product is, so only
// the name stands beside it.
func bannerLines(c *ctx) []string {
	if c.w < bannerMinWidth {
		return nil
	}
	rows := brand.Lines(brand.Paint{Section: c.st.bad, Name: c.st.bold}, brand.Name)
	for i := range rows {
		rows[i] = bannerIndent + rows[i]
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
