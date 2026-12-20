// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/brand"
)

// bannerMinWidth is the narrowest terminal the big letters are drawn on: below
// it the name is the plain word, which the card's title gives.
const bannerMinWidth = 60

// bannerIndent is the margin the letters keep from the screen's left edge.
const bannerIndent = "  "

// bannerLines draws the name in the big block letters (internal/brand), or
// nothing when the terminal is narrower than bannerMinWidth; the caller then
// shows the plain word. The card under the letters gives the name as it is
// written and says what the product is.
func bannerLines(c *ctx) []string {
	if c.w < bannerMinWidth {
		return nil
	}
	rows := brand.Lines(c.st.brand)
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
