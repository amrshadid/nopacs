// SPDX-License-Identifier: Apache-2.0

package brand

// markWidth is the mark's width in terminal cells.
const markWidth = 26

// The rows of the mark are the site's logo sampled on a grid of terminal cells
// by the test in raster_test.go, which fails when they differ from the logo's
// path. Above the middle the letters are solid; below it only their outline
// and a sparse 45 degree hatch inside it are drawn, as the logo does.
var (
	above = []string{
		"  ▐████▖    █████████▙▄",
		"  ▐█████▖   ████▀▀▀▀▜███",
		"  ▐██████▖  ████    ▗███▌",
		"  ▐███████▖ ███████████▛",
		"  ▐████████▖████▀▀▀▀▀▀▘",
	}
	below = []string{
		"  ▐╱ ╱▌▚ ╱ ▝ ╱ ▐",
		"  ▐ ╱ ▌ ▚ ╱ ╱ ╱▐",
		"  ▐╱ ╱▌  ▚ ╱ ╱ ▐",
		"  ▐ ╱ ▌   ▚ ╱ ╱▐",
		"  ▐▄▄▄▌    ▚▄▄▄▟",
	}
	// section is the dash-dot line across the middle: a long dash, a gap, a
	// dot, a gap, as in the logo's stroke pattern.
	section = "━━━━ · ━━━━ · ━━━━ · ━━━━"
)
