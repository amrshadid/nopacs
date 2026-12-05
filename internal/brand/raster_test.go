// SPDX-License-Identifier: Apache-2.0

package brand

import (
	"flag"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// printRows makes TestRowsAreTheLogoRasterized print the rows it generated as
// Go source, to paste into rows.go when the logo's path or the grid changes.
var printRows = flag.Bool("print", false, "print the generated rows")

// The grid the logo is sampled on. A terminal cell is about twice as tall as
// it is wide and holds 2x2 quadrant pixels, so a pixel is half as wide as it
// is tall: dy is twice dx. The section line (y = 16 in the logo's 32 by 32
// box) falls on the border between the rows above and the rows below.
const (
	gridCols   = 26
	gridX0     = 1.5  // the logo's section line begins here
	gridX1     = 30.5 // and ends here
	gridMidY   = 16.0
	rowsAbove  = 5
	rowsBelow  = 5
	logoPath   = "../../website/public/logo.svg"
	curveSteps = 24
)

// quadrant holds the character for each set of filled quarters of a cell:
// bit 1 upper left, 2 upper right, 4 lower left, 8 lower right.
var quadrant = []rune(" ▘▝▀▖▌▞▛▗▚▐▜▄▙▟█")

// point is a position in the logo's coordinates.
type point struct{ x, y float64 }

// glyphPath reads the logo's letter path, the even-odd path with id "g".
func glyphPath(t *testing.T) string {
	t.Helper()
	svg, err := os.ReadFile(logoPath)
	if err != nil {
		t.Fatalf("the logo is not at %s: %v", logoPath, err)
	}
	m := regexp.MustCompile(`<path id="g"[^>]* d="([^"]+)"`).FindSubmatch(svg)
	if m == nil {
		t.Fatalf("no path with id g in %s", logoPath)
	}
	return string(m[1])
}

// polygons flattens an absolute SVG path (M, H, V, L, C, Z) into closed
// polygons, one per subpath.
func polygons(t *testing.T, d string) [][]point {
	t.Helper()
	tokens := regexp.MustCompile(`[MHVLCZ]|-?[0-9]*\.?[0-9]+`).FindAllString(d, -1)
	var polys [][]point
	var cur []point
	var cmd string
	var args []float64
	flush := func() {
		if len(cur) > 0 {
			polys = append(polys, cur)
			cur = nil
		}
	}
	apply := func() {
		last := point{}
		if len(cur) > 0 {
			last = cur[len(cur)-1]
		}
		switch cmd {
		case "M":
			flush()
			cur = []point{{args[0], args[1]}}
		case "H":
			cur = append(cur, point{args[0], last.y})
		case "V":
			cur = append(cur, point{last.x, args[0]})
		case "L":
			cur = append(cur, point{args[0], args[1]})
		case "C":
			p0, p1, p2, p3 := last, point{args[0], args[1]}, point{args[2], args[3]}, point{args[4], args[5]}
			for i := 1; i <= curveSteps; i++ {
				u := float64(i) / curveSteps
				v := 1 - u
				a, b, c, e := v*v*v, 3*u*v*v, 3*u*u*v, u*u*u
				cur = append(cur, point{a*p0.x + b*p1.x + c*p2.x + e*p3.x, a*p0.y + b*p1.y + c*p2.y + e*p3.y})
			}
		}
		args = args[:0]
	}
	need := map[string]int{"M": 2, "H": 1, "V": 1, "L": 2, "C": 6}
	for _, tok := range tokens {
		switch tok {
		case "M", "H", "V", "L", "C":
			cmd = tok
		case "Z":
			flush()
			cmd = ""
		default:
			v, err := strconv.ParseFloat(tok, 64)
			if err != nil {
				t.Fatalf("path number %q: %v", tok, err)
			}
			args = append(args, v)
			if len(args) == need[cmd] {
				apply()
			}
		}
	}
	flush()
	return polys
}

// inside reports whether p is inside the polygons by the even-odd rule, the
// rule the logo's path is filled with.
func inside(polys [][]point, p point) bool {
	in := false
	for _, poly := range polys {
		for i, a := range poly {
			b := poly[(i+1)%len(poly)]
			if (a.y > p.y) != (b.y > p.y) && p.x < (b.x-a.x)*(p.y-a.y)/(b.y-a.y)+a.x {
				in = !in
			}
		}
	}
	return in
}

// rasterize samples the logo's path at the center of every quadrant pixel
// and returns the rows above the section line, drawn solid, and the rows
// below it, drawn as the letters' outline with a sparse 45 degree hatch
// inside, as the logo draws them.
func rasterize(t *testing.T) (above, below []string) {
	polys := polygons(t, glyphPath(t))
	dx := (gridX1 - gridX0) / float64(gridCols*2)
	dy := 2 * dx
	y0 := gridMidY - float64(rowsAbove*2)*dy
	pw, ph := gridCols*2, (rowsAbove+rowsBelow)*2
	fill := func(px, py int) bool {
		if px < 0 || py < 0 || px >= pw || py >= ph {
			return false
		}
		return inside(polys, point{gridX0 + (float64(px)+0.5)*dx, y0 + (float64(py)+0.5)*dy})
	}
	// edge marks a filled pixel that has an empty pixel beside it.
	edge := func(px, py int) bool {
		return fill(px, py) && (!fill(px-1, py) || !fill(px+1, py) || !fill(px, py-1) || !fill(px, py+1))
	}
	for r := 0; r < rowsAbove+rowsBelow; r++ {
		var row strings.Builder
		for c := 0; c < gridCols; c++ {
			mask, interior := 0, false
			for i, off := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
				px, py := c*2+off[0], r*2+off[1]
				switch {
				case r < rowsAbove && fill(px, py):
					mask |= 1 << i
				case r >= rowsAbove && edge(px, py):
					mask |= 1 << i
				case r >= rowsAbove && fill(px, py):
					interior = true
				}
			}
			switch {
			case mask != 0:
				row.WriteRune(quadrant[mask])
			case interior && (r+c)%2 == 0:
				row.WriteRune('╱')
			default:
				row.WriteRune(' ')
			}
		}
		line := strings.TrimRight(row.String(), " ")
		if r < rowsAbove {
			above = append(above, line)
		} else {
			below = append(below, line)
		}
	}
	return above, below
}

// TestRowsAreTheLogoRasterized guards the mark against drifting from the
// site's logo: the rows kept in rows.go must be what sampling the logo's own
// path gives, so a change to the logo's letters shows here and nowhere else.
func TestRowsAreTheLogoRasterized(t *testing.T) {
	a, b := rasterize(t)
	if *printRows {
		t.Logf("above:\n%s\nbelow:\n%s", strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
	if strings.Join(a, "\n") != strings.Join(above, "\n") || strings.Join(b, "\n") != strings.Join(below, "\n") {
		t.Errorf("rows.go differs from the logo; run go test -run TestRowsAreTheLogoRasterized -v ./internal/brand -args -print\ngenerated above:\n%s\ngenerated below:\n%s",
			strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
}
