// SPDX-License-Identifier: Apache-2.0

package brand_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/brand"
)

// TestMarkReadsWithoutColor guards the shape of the mark when nothing is
// painted: solid blocks above the middle, a dash-dot line in the middle, and
// only the outline and a hatch below, so a terminal without color still shows the logo.
func TestMarkReadsWithoutColor(t *testing.T) {
	lines := brand.Lines(brand.Paint{})
	if len(lines) != brand.Height() {
		t.Fatalf("%d lines, want %d", len(lines), brand.Height())
	}
	mid := 5
	for i, l := range lines {
		if strings.Contains(l, "\x1b") {
			t.Errorf("line %d has an escape sequence with no paint: %q", i, l)
		}
		switch {
		case i < mid:
			if !strings.Contains(l, "█") || strings.Contains(l, "╱") {
				t.Errorf("line %d above the middle must be solid blocks only: %q", i, l)
			}
		case i == mid:
			if !strings.Contains(l, "━") || !strings.Contains(l, "·") || strings.ContainsAny(l, "█╱") {
				t.Errorf("the middle line must be the dash-dot line only: %q", l)
			}
		default:
			if !strings.ContainsAny(l, "▐▌▄▚▟") || strings.Contains(l, "█") {
				t.Errorf("line %d below the middle must be outline, with no solid block: %q", i, l)
			}
		}
	}
}

// TestMarkPaintsOnlyTheSectionLineAndTheName guards the color: the section
// line and the name are painted, the letters are not, and painting adds
// nothing to the text a reader sees.
func TestMarkPaintsOnlyTheSectionLineAndTheName(t *testing.T) {
	plain := brand.Lines(brand.Paint{}, brand.Name, brand.Tagline)
	painted := brand.Lines(brand.ANSI, brand.Name, brand.Tagline)
	for i := range plain {
		has := strings.Contains(painted[i], "\x1b")
		want := i == 1 || i == 5
		if has != want {
			t.Errorf("line %d painted %v, want %v: %q", i, has, want, painted[i])
		}
	}
	if !strings.Contains(painted[5], "\x1b[31m") {
		t.Errorf("the section line is not red: %q", painted[5])
	}
	if !strings.Contains(plain[1], brand.Name) || !strings.Contains(plain[2], brand.Tagline) {
		t.Errorf("the name and the tagline are not beside the mark:\n%s", strings.Join(plain, "\n"))
	}
}

// TestMarkLinesFitTheirWidth guards the layout: no line of the bare mark is
// wider than Width, so a caller can place it by that number.
func TestMarkLinesFitTheirWidth(t *testing.T) {
	for i, l := range brand.Lines(brand.Paint{}) {
		if n := utf8.RuneCountInString(l); n > brand.Width() {
			t.Errorf("line %d is %d cells, over Width %d", i, n, brand.Width())
		}
	}
}
