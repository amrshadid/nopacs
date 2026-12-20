// SPDX-License-Identifier: Apache-2.0

package brand_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/brand"
)

// TestLettersHaveOneWidth guards the layout callers rely on: six lines, every
// one exactly Width cells, so the letters line up and a caller can tell
// whether they fit its terminal.
func TestLettersHaveOneWidth(t *testing.T) {
	lines := brand.Lines(nil)
	if len(lines) != brand.Rows {
		t.Fatalf("%d lines, want %d", len(lines), brand.Rows)
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n != brand.Width() {
			t.Errorf("line %d is %d cells, want %d: %q", i, n, brand.Width(), l)
		}
	}
	if !strings.HasPrefix(lines[0], "███╗   ██╗") {
		t.Errorf("the letters do not start with the N: %q", lines[0])
	}
}

// TestLettersReadWithoutColor guards a terminal without color: unpainted
// lines carry no escape sequence, and painting wraps each line whole.
func TestLettersReadWithoutColor(t *testing.T) {
	for _, l := range brand.Lines(nil) {
		if strings.Contains(l, "\x1b") {
			t.Errorf("a plain line has an escape sequence: %q", l)
		}
	}
	for _, l := range brand.Lines(brand.ANSI) {
		if !strings.HasPrefix(l, "\x1b[1;32m") || !strings.HasSuffix(l, "\x1b[0m") {
			t.Errorf("a painted line is not bold whole: %q", l)
		}
	}
}
